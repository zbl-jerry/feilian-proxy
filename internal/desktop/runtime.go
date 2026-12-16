package desktop

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	containerName = "feilian-proxy"
	ownerLabel    = "app.feilian-proxy.owner"
	networkName   = "feilian-proxy-bridge"
	tokenFile     = "feilian-proxy.token"
)

type runtimeManager struct {
	mu        sync.Mutex
	resources string
	run       func(context.Context, io.Reader, ...string) (string, error)
}

func newRuntime(resources string) *runtimeManager {
	return &runtimeManager{resources: resources, run: dockerCommand}
}

func dockerCommand(ctx context.Context, in io.Reader, args ...string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	var path string
	for _, p := range []string{"/usr/local/bin/docker", "/opt/homebrew/bin/docker", filepath.Join(home, ".orbstack/bin/docker")} {
		if info, e := os.Stat(p); e == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
			path = p
			break
		}
	}
	if path == "" {
		return "", errors.New("未找到 OrbStack Docker CLI")
	}
	host := "unix://" + filepath.Join(home, ".orbstack/run/docker.sock")
	cmd := exec.CommandContext(ctx, path, append([]string{"--host", host}, args...)...)
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/local/bin:/opt/homebrew/bin:/usr/bin:/bin", "LANG=C"}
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

// Read only the injected file from the already verified container ID.
// Never extract the archive to disk or expose Docker output in errors.
func (m *runtimeManager) readToken(ctx context.Context, id string) (string, error) {
	archive, err := m.run(ctx, nil, "cp", id+":/run/"+tokenFile, "-")
	if err != nil {
		return "", errors.New("无法从受管容器读取管理令牌")
	}
	tr := tar.NewReader(strings.NewReader(archive))
	h, err := tr.Next()
	if err != nil || h.Typeflag != tar.TypeReg || h.Name != tokenFile || h.Mode&0777 != 0600 || h.Size != 64 {
		return "", errors.New("容器管理令牌文件格式或权限异常")
	}
	var token [64]byte
	if _, err := io.ReadFull(tr, token[:]); err != nil {
		return "", errors.New("容器管理令牌文件不完整")
	}
	if _, err := hex.DecodeString(string(token[:])); err != nil {
		return "", errors.New("管理令牌格式无效")
	}
	return string(token[:]), nil
}

func (m *runtimeManager) inspect(ctx context.Context) (string, Ports, error) {
	state, ports, _, err := m.container(ctx)
	return state, ports, err
}

func (m *runtimeManager) container(ctx context.Context) (string, Ports, string, error) {
	format := `{{.Id}} {{index .Config.Labels "app.feilian-proxy.owner"}} {{.State.Status}} {{json .HostConfig.PortBindings}}`
	out, err := m.run(ctx, nil, "container", "inspect", "--format", format, containerName)
	if err != nil {
		if strings.Contains(err.Error(), "No such container: "+containerName) || strings.Contains(err.Error(), "No such object: "+containerName) {
			return "missing", Ports{}, "", nil
		}
		return "unavailable", Ports{}, "", err
	}
	fields := strings.SplitN(out, " ", 4)
	var bindings map[string][]struct{ HostIp, HostPort string }
	if len(fields) != 4 || len(fields[0]) != 64 || fields[1] != containerName || json.Unmarshal([]byte(fields[3]), &bindings) != nil || len(bindings) != 3 {
		return "conflict", Ports{}, "", errors.New("同名容器不受本应用管理")
	}
	var ports Ports
	for key, dest := range map[string]*int{"1080/tcp": &ports.SOCKS, "8080/tcp": &ports.HTTP, "9090/tcp": &ports.Admin} {
		b := bindings[key]
		if len(b) != 1 || b[0].HostIp != "127.0.0.1" {
			return "conflict", Ports{}, "", errors.New("容器端口映射不安全")
		}
		*dest, err = strconv.Atoi(b[0].HostPort)
		if err != nil || *dest < 1 || *dest > 65535 {
			return "conflict", Ports{}, "", errors.New("容器端口无效")
		}
	}
	state := "stopped"
	if fields[2] == "running" || fields[2] == "restarting" {
		state = fields[2]
	} else if fields[2] != "exited" && fields[2] != "created" {
		return "unavailable", ports, "", fmt.Errorf("容器暂不可管理 (%s)", fields[2])
	}
	return state, ports, fields[0], nil
}

func (m *runtimeManager) ensure(ctx context.Context, kind, name string) error {
	label, err := m.run(ctx, nil, kind, "inspect", "--format", `{{index .Labels "app.feilian-proxy.owner"}}`, name)
	if err == nil {
		if label != containerName {
			return fmt.Errorf("资源 %s 已被其他应用占用", name)
		}
		return nil
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "not found") && !strings.Contains(msg, "no such "+kind) {
		return err
	}
	_, err = m.run(ctx, nil, kind, "create", "--label", ownerLabel+"="+containerName, name)
	return err
}

// Optional prefetch also refreshes a tag that is already present locally.
func (m *runtimeManager) pull(ctx context.Context, ref string) error {
	_, err := m.run(ctx, nil, "pull", "--platform", "linux/arm64", "--quiet", "--", ref)
	return err
}

func (m *runtimeManager) build(ctx context.Context, deb string) (string, error) {
	if !strings.EqualFold(filepath.Ext(deb), ".deb") {
		return "", errors.New("请选择飞连 Linux arm64 .deb 文件")
	}
	f, err := os.CreateTemp("", "feilian-*.tar")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	tw := tar.NewWriter(f)
	for _, name := range []string{"Dockerfile", "feilian-agent", "Corplink-headless-LICENSE", "feilian.deb"} {
		path := filepath.Join(m.resources, name)
		if name == "feilian.deb" {
			path = deb
		}
		if err := addFile(tw, name, path); err != nil {
			return "", err
		}
	}
	if err := tw.Close(); err != nil {
		return "", err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	image, err := m.run(ctx, f, "build", "--platform", "linux/arm64", "--quiet", "-")
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(image, "sha256:") || len(image) != 71 {
		return "", errors.New("无法确定构建的镜像 ID")
	}
	return image, nil
}

func addFile(tw *tar.Writer, name, path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("需要普通文件: %s", name)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := tw.WriteHeader(&tar.Header{Name: name, Size: info.Size(), Mode: 0644}); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

// LocalImage distinguishes a saved Docker reference from a .deb path.
type LocalImage string

func (m *runtimeManager) change(ctx context.Context, action string, source installSource, token string, p Ports) (retErr error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, actual, old, err := m.container(ctx)
	if err != nil {
		return err
	}
	if old != "" && actual != p {
		return errors.New("容器端口与本地配置不匹配，已取消操作")
	}
	if state == "restarting" && action != "stop" {
		return errors.New("容器正在重启，请先停止容器")
	}
	switch action {
	case "start", "stop", "restart":
		if old == "" {
			return errors.New("请先安装容器")
		}
		_, err = m.run(ctx, nil, action, old)
		return err
	case "install":
		if old != "" {
			return errors.New("已存在容器，请使用升级")
		}
	case "upgrade":
		if old == "" {
			return errors.New("请先安装容器")
		}
	default:
		return errors.New("未知容器操作")
	}
	if token == "" || !validPorts(p) {
		return errors.New("请检查令牌和端口设置")
	}
	image := source.image
	pullPolicy := "missing"
	if image == "" {
		pullPolicy = "never" // The build below returns a local image ID.
		image, err = m.build(ctx, source.deb)
		if err != nil {
			return err
		}
	}
	if err = m.ensure(ctx, "network", networkName); err != nil {
		return err
	}
	for _, name := range []string{"feilian-proxy-state", "feilian-proxy-data"} {
		if err = m.ensure(ctx, "volume", name); err != nil {
			return err
		}
	}

	// Only IDs obtained from the owner check or our own create are mutated.
	var current string
	var stopped, renamed bool
	defer func() {
		if retErr == nil {
			return
		}
		rollback, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		recoverStep := func(args ...string) {
			_, e := m.run(rollback, nil, args...)
			retErr = errors.Join(retErr, e)
		}
		if current != "" {
			recoverStep("rm", "-f", current)
		}
		if renamed {
			recoverStep("rename", old, containerName)
		}
		if stopped {
			recoverStep("start", old)
		}
	}()
	if old != "" {
		if state == "running" {
			if _, err = m.run(ctx, nil, "stop", old); err != nil {
				return err
			}
			stopped = true
		}
		if _, err = m.run(ctx, nil, "rename", old, containerName+"-previous-"+old[:12]); err != nil {
			return err
		}
		renamed = true
	}
	id, err := m.run(ctx, nil, "create", "--pull", pullPolicy, "--platform", "linux/arm64", "--name", containerName, "--hostname", "feilian-proxy-box", "--label", ownerLabel+"="+containerName,
		"--restart", "unless-stopped", "--network", networkName, "--device", "/dev/net/tun", "--cap-add", "NET_ADMIN",
		"-v", "feilian-proxy-state:/var/lib/feilian-proxy", "-v", "feilian-proxy-data:/opt/apps/com.volcengine.feilian/files/data",
		"-p", fmt.Sprintf("127.0.0.1:%d:1080", p.SOCKS), "-p", fmt.Sprintf("127.0.0.1:%d:8080", p.HTTP), "-p", fmt.Sprintf("127.0.0.1:%d:9090", p.Admin), "--", image)
	if err != nil {
		return err
	}
	if len(id) != 64 {
		return errors.New("无法确定新容器 ID")
	}
	current = id
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err = tw.WriteHeader(&tar.Header{Name: tokenFile, Mode: 0600, Size: int64(len(token))}); err != nil {
		return err
	}
	if _, err = io.WriteString(tw, token); err != nil {
		return err
	}
	if err = tw.Close(); err != nil {
		return err
	}
	if _, err = m.run(ctx, &buf, "cp", "-", id+":/run/"); err != nil {
		return err
	}
	if _, err = m.run(ctx, nil, "start", id); err != nil {
		return err
	}
	// A supplied image is used as-is. Do not probe its binaries or require a
	// specific readiness command. The desktop polls the API after startup.
	if source.image != "" {
		return nil
	}
	wait, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	for {
		if _, err = m.run(wait, nil, "exec", id, "/usr/local/bin/feilian-agent", "-ready"); err == nil {
			return nil
		}
		select {
		case <-wait.Done():
			return errors.New("Agent 启动检查失败")
		case <-time.After(500 * time.Millisecond):
		}
	}
}
