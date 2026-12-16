package desktop

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"feilian-proxy/internal/api"
)

func tokenArchive(t *testing.T, token string, mode int64) string {
	t.Helper()
	var data strings.Builder
	tw := tar.NewWriter(&data)
	if err := tw.WriteHeader(&tar.Header{Name: "feilian-proxy.token", Size: int64(len(token)), Mode: mode}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, token); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return data.String()
}

func simulatedBackend(t *testing.T) *Backend {
	m := newRuntime(t.TempDir())
	m.run = func(context.Context, io.Reader, ...string) (string, error) {
		return "", errors.New("No such container: feilian-proxy")
	}
	return &Backend{manager: m, config: filepath.Join(t.TempDir(), "settings", "ports.json")}
}
func TestBackendSettings(t *testing.T) {
	b := simulatedBackend(t)
	if snap, err := b.Snapshot(t.Context()); err != nil || snap.Ports != (Ports{1080, 8080, 9090}) || snap.Container != "missing" {
		t.Fatal(snap, err)
	}
	for _, p := range []Ports{{1, 1, 3}, {0, 2, 3}, {65536, 2, 3}} {
		if b.Do(t.Context(), "ports", p) == nil {
			t.Fatal(p)
		}
	}
	if err := b.Do(t.Context(), "ports", testPorts); err != nil {
		t.Fatal(err)
	}
	if p, err := b.settings(); err != nil || p.Ports != testPorts {
		t.Fatal(p, err)
	}
	b.manager.run = func(_ context.Context, _ io.Reader, args ...string) (string, error) {
		if args[0] != "container" {
			t.Fatal("read token despite port conflict")
		}
		return oldID + " feilian-proxy running " + strings.ReplaceAll(portData, "9091", "12345"), nil
	}
	if s, err := b.Snapshot(t.Context()); err == nil || s.Container != "conflict" || b.client != nil {
		t.Fatal(s, err)
	}
	if b.Do(t.Context(), "ports", testPorts) == nil {
		t.Fatal("changed ports after install")
	}
}

func TestClashDomain(t *testing.T) {
	if config, err := Clash(testPorts, " example.test "); err != nil || !strings.Contains(config, "DOMAIN-SUFFIX,example.test,Feilian") {
		t.Fatal(config, err)
	}
	if config, err := Clash(testPorts, " "); err != nil || !strings.Contains(config, "prepend-proxies") || strings.Contains(config, "prepend-rules") {
		t.Fatal(config, err)
	}
	for _, input := range []string{"x\n- MATCH,DIRECT", "*.example.test", "https://example.test", "a..b", "-a.test", "a-.test", strings.Repeat("a", 64)} {
		if config, err := Clash(testPorts, input); err == nil || config != "" {
			t.Fatal(input, config, err)
		}
	}
}

func TestContainerTokenLifetime(t *testing.T) {
	b := simulatedBackend(t)
	if err := b.saveSettings(settings{Ports: testPorts}); err != nil {
		t.Fatal(err)
	}
	id := oldID
	reads := 0
	b.manager.run = func(_ context.Context, in io.Reader, args ...string) (string, error) {
		if args[0] == "container" {
			return id + " feilian-proxy running " + portData, nil
		}
		if in != nil || !slices.Equal(args, []string{"cp", id + ":/run/feilian-proxy.token", "-"}) {
			t.Fatal("expected read from verified container ID")
		}
		reads++
		return tokenArchive(t, strings.Repeat("ab", 32), 0600), nil
	}
	for _, next := range []string{oldID, oldID, createdID} {
		id = next
		if _, c, err := b.inspect(t.Context()); err != nil || c == nil {
			t.Fatal("failed to open managed container", err)
		}
	}
	if reads != 2 {
		t.Fatalf("token reads = %d, expected once per container", reads)
	}
	entries, err := os.ReadDir(filepath.Dir(b.config))
	if err != nil || len(entries) != 1 {
		t.Fatal("unexpected host files")
	}
	if data, err := os.ReadFile(b.config); err != nil || strings.Contains(string(data), strings.Repeat("ab", 32)) {
		t.Fatal("unexpected token in local settings")
	}
}

func TestBackendAgent(t *testing.T) {
	b := simulatedBackend(t)
	token := strings.Repeat("ab", 32)
	archive := tokenArchive(t, token, 0600)
	var loggedIn atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("missing credentials")
			w.WriteHeader(401)
			return
		}
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1") {
		case "GET /status":
			if loggedIn.Load() {
				fmt.Fprint(w, `{"login":"logged_in"}`)
			} else {
				fmt.Fprint(w, `{"login":"waiting"}`)
			}
		case "GET /nodes":
			fmt.Fprint(w, `[{"id":5,"name":"mock"}]`)
		case "GET /login/qr.png":
			fmt.Fprint(w, "mock QR")
		case "GET /logs":
			fmt.Fprint(w, `["ok"]`)
		case "GET /diagnostics":
			fmt.Fprint(w, `["test"]`)
		case "GET /events":
			fmt.Fprint(w, "data: changed\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "POST /login/start":
			raw, _ := io.ReadAll(r.Body)
			if string(raw) != `{"company":"abc"}` {
				t.Error(string(raw))
			}
		case "POST /login/cancel", "POST /logout", "POST /vpn/disconnect", "POST /vpn/reconnect", "POST /vpn/connect", "PUT /config":
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	if err := b.saveSettings(settings{Ports: Ports{1081, 8081, port}}); err != nil {
		t.Fatal(err)
	}
	b.manager.run = func(_ context.Context, _ io.Reader, args ...string) (string, error) {
		if args[0] == "cp" {
			return archive, nil
		}
		return oldID + " feilian-proxy running " + strings.ReplaceAll(portData, "9091", strconv.Itoa(port)), nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for action, arg := range map[string]any{"login": " abc ", "cancel": nil, "logout": nil, "connect": api.Node{}, "disconnect": nil, "reconnect": nil, "config": api.Config{}, "diagnostics": nil} {
		if err := b.Do(ctx, action, arg); err != nil {
			t.Fatal(action, err)
		}
	}
	s, err := b.Snapshot(ctx)
	if err != nil || string(s.QR) != "mock QR" || len(s.Diagnostics) != 1 || len(s.Logs) != 1 {
		t.Fatal(s, err)
	}
	loggedIn.Store(true)
	s, err = b.Snapshot(ctx)
	if err != nil || len(s.Nodes) != 1 || s.Nodes[0].ID != 5 || len(s.QR) != 0 {
		t.Fatal(s, err)
	}
	changed, done := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); b.Watch(ctx, func() { close(changed) }) }()
	select {
	case <-changed:
		cancel()
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("watch blocked")
	}
}

func TestLocalImageSettings(t *testing.T) {
	b := simulatedBackend(t)
	ctx := t.Context()
	if s, err := b.Snapshot(ctx); err != nil || s.Image != DefaultImage || s.Image == "" {
		t.Fatal("expected default image on first launch", s.Image, err)
	}
	if err := os.MkdirAll(filepath.Dir(b.config), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.config, []byte(`{"SOCKS":1081,"HTTP":8081,"Admin":9091}`), 0600); err != nil {
		t.Fatal(err)
	}
	if s, err := b.Snapshot(ctx); err != nil || s.Image != DefaultImage || s.Ports != testPorts {
		t.Fatal("legacy settings did not inherit default image", s.Image, s.Ports, err)
	}
	const ref = "registry.example:5000/team/proxy:arm64"
	b.manager.run = func(context.Context, io.Reader, ...string) (string, error) {
		t.Fatal("saving an image must not access Docker")
		return "", nil
	}
	if err := b.Do(ctx, "image", "  "+ref+" "); err != nil {
		t.Fatal(err)
	}
	reopened := simulatedBackend(t)
	reopened.config = b.config
	snap, err := reopened.Snapshot(ctx)
	if err != nil || snap.Image != ref || snap.Ports != testPorts {
		t.Fatal(snap, err)
	}
	ports := Ports{11080, 18080, 19090}
	if err := reopened.Do(ctx, "ports", ports); err != nil {
		t.Fatal(err)
	}
	if s, err := reopened.Snapshot(ctx); err != nil || s.Image != ref || s.Ports != ports {
		t.Fatal(s, err)
	}
	if err := b.Do(ctx, "image", ""); err != nil {
		t.Fatal(err)
	}
	if s, err := reopened.Snapshot(ctx); err != nil || s.Image != "" || s.Ports != ports {
		t.Fatal(s, err)
	}
	if err := reopened.Do(ctx, "install", LocalImage(ref)); err == nil {
		t.Fatal("stale image selection accepted")
	}
}

func TestExplicitImagePull(t *testing.T) {
	ctx := t.Context()
	b := simulatedBackend(t)
	const ref = "docker.io/example/feilian-proxy:3.3.24"
	var calls int
	var pullErr error
	b.manager.run = func(_ context.Context, in io.Reader, args ...string) (string, error) {
		calls++
		want := []string{"pull", "--platform", "linux/arm64", "--quiet", "--", ref}
		if in != nil || !slices.Equal(args, want) {
			t.Fatalf("unexpected Docker call: %q", args)
		}
		return "", pullErr
	}
	if err := b.Do(ctx, "pull", ""); err == nil {
		t.Fatal("accepted empty image")
	}
	if err := b.Do(ctx, "image", ref); err != nil {
		t.Fatal(err)
	}
	if err := b.Do(ctx, "pull", "example/other:latest"); err == nil || calls != 0 {
		t.Fatal("accessed Docker without a matching saved image")
	}
	if err := b.Do(ctx, "pull", ref); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	pullErr = errors.New("pull access denied")
	if err := b.Do(ctx, "pull", ref); !errors.Is(err, pullErr) || calls != 2 {
		t.Fatal(err, calls)
	}
	if cfg, err := b.settings(); err != nil || cfg.Image != ref {
		t.Fatal("pull failure changed saved image", cfg, err)
	}
}

func TestConfiguredImageDeployment(t *testing.T) {
	const hub = "docker.io/example/feilian-proxy:3.3.24"
	for _, tc := range []struct{ op, ref string }{
		{"install", hub}, {"upgrade", hub}, {"install", "sha256:" + createdID},
	} {
		t.Run(tc.op+"/"+tc.ref, func(t *testing.T) {
			ctx := t.Context()
			b := simulatedBackend(t)
			op, ref := tc.op, tc.ref
			if err := b.saveSettings(settings{Ports: testPorts, Image: ref}); err != nil {
				t.Fatal(err)
			}
			var calls []string
			b.manager.run = func(_ context.Context, _ io.Reader, args ...string) (string, error) {
				calls = append(calls, args[0])
				switch args[0] {
				case "container":
					if op == "install" {
						return "", errors.New("No such container: feilian-proxy")
					}
					return oldID + " feilian-proxy running " + portData, nil
				case "network", "volume":
					return containerName, nil
				case "create":
					cmd := strings.Join(args, " ")
					if args[len(args)-1] != ref || args[len(args)-2] != "--" || !strings.Contains(cmd, "--pull missing") || !strings.Contains(cmd, "--platform linux/arm64") {
						t.Fatalf("bad create: %q", args)
					}
					return createdID, nil
				case "cp", "start", "stop", "rename":
				default:
					t.Fatalf("unexpected command %v", args)
				}
				return "", nil
			}
			if err := b.Do(ctx, op, LocalImage(ref)); err != nil {
				t.Fatal(err)
			}
			if !strings.HasSuffix(strings.Join(calls, ","), "create,cp,start") {
				t.Fatal(calls)
			}
		})
	}
}

func TestUpgradeRestoresContainerOnPullFailure(t *testing.T) {
	m := newRuntime("")
	denied := errors.New("docker create: pull access denied")
	var changes []string
	m.run = func(_ context.Context, _ io.Reader, args ...string) (string, error) {
		switch args[0] {
		case "container":
			return oldID + " feilian-proxy running " + portData, nil
		case "network", "volume":
			return containerName, nil
		case "create":
			changes = append(changes, "create")
			return "", denied
		case "rename", "stop", "start":
			changes = append(changes, strings.Join(args, " "))
		default:
			t.Fatalf("unexpected Docker call: %q", args)
		}
		return "", nil
	}
	err := m.change(t.Context(), "upgrade", installSource{image: "docker.io/example/proxy:private"}, "test", testPorts)
	want := []string{"stop " + oldID, "rename " + oldID + " feilian-proxy-previous-" + oldID[:12], "create", "rename " + oldID + " feilian-proxy", "start " + oldID}
	if !errors.Is(err, denied) || !slices.Equal(changes, want) {
		t.Fatalf("err=%v changes=%q", err, changes)
	}
}
