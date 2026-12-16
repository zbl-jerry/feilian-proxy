package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type dockerCLI struct {
	path, endpoint string
	env            []string
	explicit       bool
}

func localDocker(ctx context.Context) (dockerCLI, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return dockerCLI{}, err
	}
	return selectDocker(ctx, home, []string{
		filepath.Join(home, ".orbstack/run/docker.sock"),
		"/var/run/docker.sock",
		filepath.Join(home, ".docker/run/docker.sock"),
	})
}

// Finder launches have a minimal PATH. Include common CLI and credential helper
// locations, but never search the working directory for an executable.
func dockerBinary(home string) (dockerCLI, error) {
	var dirs []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.IsAbs(dir) {
			dirs = append(dirs, dir)
		}
	}
	dirs = append(dirs, "/usr/local/bin", "/opt/homebrew/bin", filepath.Join(home, ".docker/bin"),
		filepath.Join(home, ".orbstack/bin"), "/Applications/Docker.app/Contents/Resources/bin", "/usr/bin", "/bin")
	for _, dir := range dirs {
		path := filepath.Join(dir, "docker")
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
			env := []string{"HOME=" + home, "PATH=" + strings.Join(dirs, ":"), "LANG=C"}
			if config := os.Getenv("DOCKER_CONFIG"); config != "" {
				env = append(env, "DOCKER_CONFIG="+config)
			}
			return dockerCLI{path: path, env: env}, nil
		}
	}
	return dockerCLI{}, errors.New("未找到 Docker CLI，请安装 Docker 命令行工具")
}

// Docker runtimes can replace the shared socket symlink while a command
// sequence is in flight. Resolve it before the first probe.
func pinSocket(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

func selectDocker(ctx context.Context, home string, sockets []string) (dockerCLI, error) {
	cli, err := dockerBinary(home)
	if err != nil {
		return dockerCLI{}, err
	}
	tried := make(map[string]bool)
	for _, socket := range sockets {
		if ctx.Err() != nil {
			return dockerCLI{}, ctx.Err()
		}
		socket = pinSocket(socket)
		if info, err := os.Stat(socket); err != nil || info.Mode()&os.ModeSocket == 0 || tried[socket] {
			continue
		}
		tried[socket] = true
		candidate := cli
		candidate.endpoint, candidate.explicit = "unix://"+socket, true
		if candidate.available(ctx) {
			return candidate, nil
		}
	}

	// Resolve only the current CLI context. Pin its local endpoint even if the
	// user switches contexts between container inspection and a later command.
	if ctx.Err() != nil {
		return dockerCLI{}, ctx.Err()
	}
	cli.endpoint = os.Getenv("DOCKER_HOST")
	if name := os.Getenv("DOCKER_CONTEXT"); name != "" || cli.endpoint == "" {
		lookup := cli
		if name != "" {
			lookup.env = append(lookup.env, "DOCKER_CONTEXT="+name)
		}
		check, cancel := context.WithTimeout(ctx, time.Second)
		cli.endpoint, err = lookup.run(check, nil, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
		cancel()
		if ctx.Err() != nil {
			return dockerCLI{}, ctx.Err()
		}
		if err != nil || cli.endpoint == "" {
			return dockerCLI{}, errors.New("无法读取 Docker 当前上下文，请检查 Docker CLI 配置")
		}
	}
	if !strings.HasPrefix(cli.endpoint, "unix:///") {
		return dockerCLI{}, errors.New("请将 Docker CLI 切换到本机 Unix 套接字，代理端口仅绑定本机")
	}
	cli.endpoint = "unix://" + pinSocket(strings.TrimPrefix(cli.endpoint, "unix://"))
	cli.env = append(cli.env, "DOCKER_HOST="+cli.endpoint)
	if cli.available(ctx) {
		return cli, nil
	}
	if ctx.Err() != nil {
		return dockerCLI{}, ctx.Err()
	}
	return dockerCLI{}, errors.New("无法连接本机 Docker 引擎，请启动 Docker 后刷新")
}

// A stale socket can exist after shutdown. Probe the daemon, never the images
// or containers. Only the probe can fall back, never retry a real operation.
func (cli dockerCLI) available(ctx context.Context) bool {
	check, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	version, err := cli.run(check, nil, "version", "--format", "{{.Server.Version}}")
	return err == nil && version != ""
}

func (cli dockerCLI) run(ctx context.Context, in io.Reader, args ...string) (string, error) {
	argv := args
	if cli.explicit {
		argv = append([]string{"--host", cli.endpoint}, args...)
	}
	cmd := exec.CommandContext(ctx, cli.path, argv...)
	cmd.Env = cli.env
	cmd.Stdin = in
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if e, ok := err.(*exec.ExitError); ok {
		return "", fmt.Errorf("docker %s: %s", args[0], strings.TrimSpace(string(e.Stderr)))
	}
	if len(args) == 3 && args[0] == "cp" && args[2] == "-" {
		return string(out), err // Binary tar stream, not CLI text.
	}
	return strings.TrimSpace(string(out)), err
}
