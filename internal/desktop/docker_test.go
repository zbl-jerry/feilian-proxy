package desktop

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Use a fake Docker CLI so no user contexts or other engines are involved.
func fakeDocker(t *testing.T) (string, []string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "fp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	dir = real
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir)
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_CONFIG", filepath.Join(dir, "config"))
	const script = `#!/bin/sh
set -eu
[ "$DOCKER_CONFIG" = "$HOME/config" ] || exit 9
if [ "$1" = context ]; then
    [ "$2" = inspect ] || exit 8
    echo "context ${DOCKER_CONTEXT:-default}" >> "$HOME/log"
    /bin/cat "$HOME/endpoint"
    exit
fi
if [ "$1" = --host ]; then
    [ -z "${DOCKER_CONTEXT:-}" ] && [ -z "${DOCKER_HOST:-}" ] || exit 7
    target=$2
    shift 2
else
    target="cli:${DOCKER_HOST:-missing}"
fi
echo "$target $1" >> "$HOME/log"
if [ "$1" = version ]; then
    [ ! -f "$HOME/hang" ] || [ "$target" != "unix://$HOME/orb" ] || exec /bin/sleep 10
    /usr/bin/grep -qxF "$target" "$HOME/ready" || exit 1
    echo "29"
elif [ "$1" = cp ]; then
    printf '  binary\000data\n'
elif [ "$1" = create ]; then
    echo "create failed" >&2
    exit 1
fi
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, name := range []string{"orb", "standard", "desktop"} {
		p := filepath.Join(dir, name)
		ln, err := net.Listen("unix", p)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		paths = append(paths, p)
	}
	return dir, paths
}

func TestDockerPriority(t *testing.T) {
	for _, tc := range []struct{ name, ready, endpoint, log string }{
		{"preferred", "orb\nstandard\ndesktop", "", "orb version\norb container\n"},
		{"stale preferred", "standard\ndesktop", "", "orb version\nstandard version\nstandard container\n"},
		{"desktop", "desktop", "", "orb version\nstandard version\ndesktop version\ndesktop container\n"},
		{"cli", "cli:unix:///local/custom.sock", "unix:///local/custom.sock", "orb version\nstandard version\ndesktop version\ncontext chosen\ncli:unix:///local/custom.sock version\ncli:unix:///local/custom.sock container\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, paths := fakeDocker(t)
			t.Setenv("DOCKER_CONTEXT", "chosen")
			t.Setenv("DOCKER_HOST", "ssh://ignored")
			replacer := strings.NewReplacer("orb", "unix://"+paths[0], "standard", "unix://"+paths[1], "desktop", "unix://"+paths[2])
			writeDockerFixture(t, dir, "ready", replacer.Replace(tc.ready))
			writeDockerFixture(t, dir, "endpoint", tc.endpoint)
			cli, err := selectDocker(t.Context(), dir, paths)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := cli.run(t.Context(), nil, "container", "inspect", containerName); err != nil {
				t.Fatal(err)
			}
			log, _ := os.ReadFile(filepath.Join(dir, "log"))
			if string(log) != replacer.Replace(tc.log) {
				t.Fatalf("unexpected calls: %s", log)
			}
		})
	}
}

func writeDockerFixture(t *testing.T, dir, file, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDockerCLIPinnedAndLocal(t *testing.T) {
	dir, _ := fakeDocker(t)
	t.Setenv("DOCKER_HOST", "unix:///local/one")
	writeDockerFixture(t, dir, "ready", "cli:unix:///local/one")
	cli, err := selectDocker(t.Context(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOCKER_HOST", "ssh://remote")
	if _, err = cli.run(t.Context(), nil, "create"); err == nil || !strings.Contains(err.Error(), "create failed") {
		t.Fatalf("create: %v", err)
	}
	if out, err := cli.run(t.Context(), nil, "cp", "id:/run/file", "-"); err != nil || out != "  binary\x00data\n" {
		t.Fatalf("archive %q %v", out, err)
	}
	if _, err = selectDocker(t.Context(), dir, nil); err == nil {
		t.Fatal("remote Docker host accepted")
	}
	t.Setenv("DOCKER_HOST", "")
	writeDockerFixture(t, dir, "endpoint", "tcp://remote:2376")
	if _, err = selectDocker(t.Context(), dir, nil); err == nil {
		t.Fatal("remote Docker context accepted")
	}
	log, _ := os.ReadFile(filepath.Join(dir, "log"))
	if string(log) != "cli:unix:///local/one version\ncli:unix:///local/one create\ncli:unix:///local/one cp\ncontext default\n" {
		t.Fatalf("unexpected retry or switched engine: %s", log)
	}
}

func TestDockerProbeTimeoutAndCancellation(t *testing.T) {
	dir, paths := fakeDocker(t)
	writeDockerFixture(t, dir, "hang", "")
	writeDockerFixture(t, dir, "ready", "unix://"+paths[1])
	_, err := selectDocker(t.Context(), dir, paths)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := selectDocker(ctx, dir, paths); err != context.Canceled {
		t.Fatalf("cancelled selection: %v", err)
	}
}

func TestDockerSocketSwitch(t *testing.T) {
	dir, paths := fakeDocker(t)
	link := filepath.Join(dir, "default.sock")
	if err := os.Symlink(paths[0], link); err != nil {
		t.Fatal(err)
	}
	first, err := filepath.EvalSymlinks(link)
	if err != nil {
		t.Fatal(err)
	}
	writeDockerFixture(t, dir, "ready", "unix://"+first+"\nunix://"+link)
	cli, err := selectDocker(t.Context(), dir, []string{link})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(paths[1], link); err != nil {
		t.Fatal(err)
	}
	if _, err := cli.run(t.Context(), nil, "start", "id"); err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(filepath.Join(dir, "log"))
	if !strings.HasSuffix(string(log), "unix://"+first+" start\n") {
		t.Fatal("operation followed a redirected socket")
	}
}

func TestDesktopResetsClientOnEngineChange(t *testing.T) {
	b := simulatedBackend(t)
	if err := b.saveSettings(settings{Ports: testPorts}); err != nil {
		t.Fatal(err)
	}
	b.manager.run = func(_ context.Context, _ io.Reader, args ...string) (string, error) {
		if args[0] == "cp" {
			return tokenArchive(t, strings.Repeat("a", 64), 0600), nil
		}
		return oldID + " feilian-proxy running " + portData, nil
	}
	b.manager.endpoint = "unix:///local/1"
	_, previous, err := b.inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b.diagnostics = []string{"previous"}
	b.manager.endpoint = "unix:///local/2"
	s, next, err := b.inspect(t.Context())
	if err != nil || previous == next || len(s.Diagnostics) != 0 || s.DockerEndpoint != b.manager.endpoint {
		t.Fatalf("cache reused for a different engine: %v", err)
	}
}
