package desktop

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var testPorts = Ports{SOCKS: 1081, HTTP: 8081, Admin: 9091}
var oldID = strings.Repeat("a", 64)
var createdID = strings.Repeat("b", 64)

const portData = `{"1080/tcp":[{"HostIp":"127.0.0.1","HostPort":"1081"}],"8080/tcp":[{"HostIp":"127.0.0.1","HostPort":"8081"}],"9090/tcp":[{"HostIp":"127.0.0.1","HostPort":"9091"}]}`

func TestRejectInvalidContainerToken(t *testing.T) {
	m := newRuntime("")
	private := strings.Repeat("cd", 32)
	for _, tc := range []struct {
		archive string
		err     error
	}{
		{private, nil},
		{tokenArchive(t, private, 0644), nil},
		{tokenArchive(t, private[:63], 0600), nil},
		{tokenArchive(t, strings.Repeat("x", 64), 0600), nil},
		{tokenArchive(t, private, 0600)[:520], nil},
		{"", errors.New(private)},
	} {
		m.run = func(context.Context, io.Reader, ...string) (string, error) { return tc.archive, tc.err }
		if got, err := m.readToken(t.Context(), oldID); got != "" || err == nil || strings.Contains(err.Error(), private) {
			t.Fatal("accepted invalid archive or disclosed token")
		}
	}
}

func TestRuntimeOwnerAndState(t *testing.T) {
	for _, tc := range []struct {
		output, state string
		err           error
	}{
		{"", "missing", errors.New("No such container: feilian-proxy")},
		{"", "unavailable", errors.New("connection failed")},
		{oldID + " other running " + portData, "conflict", nil},
		{oldID + " feilian-proxy running " + strings.ReplaceAll(portData, "127.0.0.1", "0.0.0.0"), "conflict", nil},
		{oldID + " feilian-proxy running " + portData, "running", nil},
		{oldID + " feilian-proxy exited " + portData, "stopped", nil},
	} {
		m := newRuntime("")
		m.run = func(_ context.Context, _ io.Reader, a ...string) (string, error) {
			if a[0] == "container" && a[1] == "inspect" && a[len(a)-1] == "feilian-proxy" {
				return tc.output, tc.err
			}
			if (tc.state != "running" && tc.state != "stopped") || len(a) != 2 || a[1] != oldID {
				t.Fatalf("unexpected mutation %q", a)
			}
			return "", nil
		}
		state, p, _ := m.inspect(t.Context())
		if state != tc.state {
			t.Errorf("want %s got %s", tc.state, state)
		}
		owned := tc.state == "running" || tc.state == "stopped"
		if owned && p != testPorts {
			t.Errorf("got ports %v", p)
		}
		for _, action := range []string{"start", "stop", "restart"} {
			if err := m.change(t.Context(), action, installSource{}, "", testPorts); (err == nil) != owned {
				t.Errorf("%s %s: %v", action, state, err)
			}
		}
	}
}

func TestRuntimeInstallAndUpgrade(t *testing.T) {
	resources := t.TempDir()
	for _, file := range []string{"Dockerfile", "feilian-agent", "Corplink-headless-LICENSE", "local.deb", "not-for-build"} {
		if err := os.WriteFile(filepath.Join(resources, file), []byte(file), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const token = "test-only-bearer-token"
	for _, tc := range []struct{ action, fail string }{
		{"install", ""}, {"upgrade", ""}, {"upgrade", "cp"}, {"upgrade", "exec"},
	} {
		t.Run(tc.action+tc.fail, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			m := newRuntime(resources)
			var calls []string
			m.run = func(_ context.Context, in io.Reader, args ...string) (string, error) {
				cmd := strings.Join(args, " ")
				calls = append(calls, cmd)
				if strings.Contains(cmd, token) {
					t.Fatal("token in command")
				}
				if args[0] == tc.fail {
					cancel()
					return "", errors.New("failed")
				}
				switch args[0] {
				case "container":
					if tc.action == "install" {
						return "", errors.New("No such container: feilian-proxy")
					}
					return oldID + " feilian-proxy running " + portData, nil
				case "build":
					tr := tar.NewReader(in)
					var files []string
					for {
						h, err := tr.Next()
						if err == io.EOF {
							break
						}
						if err != nil {
							t.Fatal(err)
						}
						files = append(files, h.Name)
					}
					if strings.Join(files, " ") != "Dockerfile feilian-agent Corplink-headless-LICENSE feilian.deb" {
						t.Fatal(files)
					}
					return "sha256:" + createdID, nil
				case "network", "volume":
					if args[1] == "inspect" {
						return "", errors.New("no such " + args[0])
					}
				case "create":
					for _, flag := range []string{"--pull never", "--name feilian-proxy ", "--network feilian-proxy-bridge", "--device /dev/net/tun", "--cap-add NET_ADMIN", "-p 127.0.0.1:1081:1080", "-p 127.0.0.1:8081:8080", "-p 127.0.0.1:9091:9090"} {
						if !strings.Contains(cmd, flag) {
							t.Error("missing", flag)
						}
					}
					return createdID, nil
				case "cp":
					tr := tar.NewReader(in)
					h, err := tr.Next()
					if err != nil || h.Name != "feilian-proxy.token" || h.Mode != 0600 {
						t.Fatal(h, err)
					}
					data, err := io.ReadAll(tr)
					if err != nil || string(data) != token {
						t.Fatal("bad token delivery")
					}
				case "start", "stop", "rename", "exec", "rm":
				default:
					t.Fatal(cmd)
				}
				return "", nil
			}
			err := m.change(ctx, tc.action, installSource{deb: filepath.Join(resources, "local.deb")}, token, testPorts)
			if (err != nil) != (tc.fail != "") {
				t.Fatal(err)
			}
			all := strings.Join(calls, "\n")
			if tc.fail != "" {
				if !strings.HasSuffix(all, "rm -f "+createdID+"\nrename "+oldID+" feilian-proxy\nstart "+oldID) {
					t.Fatal(all)
				}
			} else if !strings.HasSuffix(all, "cp - "+createdID+":/run/\nstart "+createdID+"\nexec "+createdID+" /usr/local/bin/feilian-agent -ready") || strings.Contains(all, "rm -f") {
				t.Fatal(all)
			}
			if tc.action == "upgrade" && !strings.Contains(all, "stop "+oldID+"\nrename "+oldID+" feilian-proxy-previous-") {
				t.Fatal(all)
			}
		})
	}
}

func TestNoClientDuringRestart(t *testing.T) {
	b := simulatedBackend(t)
	if err := b.saveSettings(settings{Ports: testPorts}); err != nil {
		t.Fatal(err)
	}
	state := "restarting"
	b.manager.run = func(_ context.Context, _ io.Reader, args ...string) (string, error) {
		switch {
		case args[0] == "container":
			return oldID + " feilian-proxy " + state + " " + portData, nil
		case strings.Join(args, " ") == "stop "+oldID:
			state = "exited"
		default:
			t.Fatal("unexpected command", args)
		}
		return "", nil
	}
	s, c, err := b.inspect(t.Context())
	if err != nil || c != nil || s.Container != "restarting" {
		t.Fatal(s, c, err)
	}
	for _, action := range []string{"start", "restart", "upgrade", "diagnostics"} {
		if err := b.Do(t.Context(), action, "local.deb"); err == nil {
			t.Fatal(action)
		}
	}
	if err := b.Do(t.Context(), "stop", nil); err != nil {
		t.Fatal(err)
	}
	if s, err := b.Snapshot(t.Context()); err != nil || s.Container != "stopped" {
		t.Fatal(s, err)
	}
}

func TestPortDriftPreventsMutation(t *testing.T) {
	m := newRuntime("")
	m.run = func(_ context.Context, _ io.Reader, args ...string) (string, error) {
		if args[0] != "container" || args[1] != "inspect" {
			t.Fatalf("unexpected mutation: %q", args)
		}
		return oldID + " feilian-proxy running " + portData, nil
	}
	for _, action := range []string{"start", "stop", "restart", "upgrade"} {
		if err := m.change(t.Context(), action, installSource{deb: "local.deb"}, "test", Ports{1080, 8080, 9090}); err == nil || !strings.Contains(err.Error(), "端口") {
			t.Errorf("expected port conflict %s, got %v", action, err)
		}
	}
}
