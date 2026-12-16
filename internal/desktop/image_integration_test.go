//go:build darwin && integration

package desktop

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exercise the real install/upgrade path with private test names and an
// isolated network. Do not reuse any desktop resources.
func TestLocalImageDocker(t *testing.T) {
	ref := os.Getenv("FEILIAN_TEST_IMAGE")
	if ref == "" {
		t.Skip("set FEILIAN_TEST_IMAGE to a trusted pre-built image")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	cli, err := localDocker(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b := simulatedBackend(t)
	prefix := "feilian-it-" + strings.ToLower(rand.Text()[:10])
	var ids []string
	var resources [][]string
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		for _, id := range ids {
			if _, err := cli.run(cleanup, nil, "rm", "-f", id); err != nil {
				t.Error(err)
			}
		}
		for _, cmd := range resources {
			if _, err := cli.run(cleanup, nil, cmd...); err != nil {
				t.Error(err)
			}
		}
	})
	b.manager.run = func(ctx context.Context, in io.Reader, args ...string) (string, error) {
		switch args[0] {
		case "build", "image", "pull", "images", "exec":
			t.Fatalf("unexpected command %s", args[0])
		case "create":
			if args[len(args)-1] != ref {
				t.Fatal("configured reference missing")
			}
		}
		for i, v := range args {
			if args[0] == "create" && i == len(args)-1 {
				continue
			}
			if v == containerName || strings.HasPrefix(v, containerName+"-") {
				args[i] = prefix + strings.TrimPrefix(v, containerName)
			}
		}
		out, err := cli.run(ctx, in, args...)
		if err != nil && args[0] == "container" {
			err = fmt.Errorf("%s", strings.ReplaceAll(err.Error(), prefix, containerName))
		}
		if err == nil {
			switch args[0] {
			case "create":
				ids = append(ids, out)
			case "network", "volume":
				if args[1] == "create" {
					resources = append(resources, []string{args[0], "rm", args[len(args)-1]})
				}
			case "rm":
				for i, id := range ids {
					if id == args[len(args)-1] {
						ids = append(ids[:i], ids[i+1:]...)
						break
					}
				}
			}
		}
		return out, err
	}
	var sockets []net.Listener
	var p Ports
	for _, port := range []*int{&p.HTTP, &p.SOCKS, &p.Admin} {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		sockets = append(sockets, ln)
		*port = ln.Addr().(*net.TCPAddr).Port
	}
	for _, ln := range sockets {
		ln.Close()
	}
	if err := b.Do(ctx, "ports", p); err != nil {
		t.Fatal(err)
	}
	if err := b.Do(ctx, "image", ref); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"install", "upgrade"} {
		if err := b.Do(ctx, action, LocalImage(ref)); err != nil {
			t.Fatal(action, err)
		}
		var snap Snapshot
		var err error
		for deadline := time.Now().Add(25 * time.Second); time.Now().Before(deadline); {
			snap, err = b.Snapshot(ctx)
			if err == nil && snap.Status.Service == "running" {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if err != nil || snap.Container != "running" || snap.Status.Service != "running" || snap.Image != ref {
			t.Fatalf("%s container=%s service=%s err=%v", action, snap.Container, snap.Status.Service, err)
		}
		reopened := &Backend{manager: b.manager, config: b.config}
		if fresh, err := reopened.Snapshot(ctx); err != nil || fresh.Status.Service != "running" {
			t.Fatalf("%s: could not reopen the running container: %v", action, err)
		}
		for _, port := range []int{p.HTTP, p.SOCKS} {
			conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			conn.Close()
		}
		t.Logf("%s: %s, agent %s, service %s, login %s, desktop reopened, both proxy listeners reachable", action, snap.Container, snap.Status.Version, snap.Status.Service, snap.Status.Login)
	}
	// Force a create error without requesting a real image from a registry.
	ref = "invalid image reference"
	if err := b.Do(ctx, "image", ref); err != nil {
		t.Fatal(err)
	}
	if err := b.Do(ctx, "upgrade", LocalImage(ref)); err == nil || !strings.Contains(err.Error(), "docker create") {
		t.Fatalf("expected create error from Docker, got %v", err)
	}
	state, _, id, err := b.manager.container(ctx)
	if err != nil || state != "running" || len(ids) != 2 || id != ids[1] {
		t.Fatalf("rollback state=%s, err=%v", state, err)
	}
	t.Log("create failure: restored the previous running test container")
}

// Exercise the fallback routes with the same trusted local daemon. A private
// config keeps the user's CLI contexts and current engine untouched.
func TestLocalDockerDiscovery(t *testing.T) {
	if os.Getenv("FEILIAN_TEST_IMAGE") == "" {
		t.Skip("set FEILIAN_TEST_IMAGE to run local Docker integration tests")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	current, err := localDocker(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	path := strings.TrimPrefix(current.endpoint, "unix://")
	standard, err := selectDocker(ctx, os.Getenv("HOME"), []string{filepath.Join(t.TempDir(), "missing.sock"), path})
	if err != nil || !standard.explicit || standard.endpoint != current.endpoint {
		t.Fatalf("local socket selection failed: %v", err)
	}
	cmd := exec.CommandContext(ctx, current.path, "context", "create", "feilian-local-test", "--docker", "host="+current.endpoint)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_CONTEXT", "feilian-local-test")
	viaCLI, err := selectDocker(ctx, os.Getenv("HOME"), nil)
	if err != nil || viaCLI.explicit || viaCLI.endpoint != current.endpoint {
		t.Fatalf("Docker CLI context fallback failed: %v", err)
	}
}
