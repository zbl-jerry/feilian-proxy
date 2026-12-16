package desktop

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"feilian-proxy/internal/api"
	"github.com/egoist/mygo"
)

type secretStore interface {
	Get(string) ([]byte, error)
	Set(string, []byte) error
}

type Backend struct {
	manager     *runtimeManager
	secrets     secretStore
	config      string
	initErr     error
	actions     sync.Mutex
	mu          sync.Mutex
	diagnostics []string
	client      *api.Client
	port        int
}

func New() *Backend {
	exe, e := os.Executable()
	dir, err := os.UserConfigDir()
	return &Backend{
		manager: newRuntime(filepath.Join(filepath.Dir(exe), "..", "Resources")),
		secrets: mygo.Secrets.Service("dev.feilian.proxy"),
		config:  filepath.Join(dir, "Feilian Proxy", "ports.json"),
		initErr: errors.Join(e, err),
	}
}

func validPorts(p Ports) bool {
	return p.SOCKS > 0 && p.SOCKS <= 65535 && p.HTTP > 0 && p.HTTP <= 65535 && p.Admin > 0 && p.Admin <= 65535 && p.SOCKS != p.HTTP && p.HTTP != p.Admin && p.SOCKS != p.Admin
}

func (b *Backend) settings() (settings, error) {
	if b.initErr != nil {
		return settings{}, b.initErr
	}
	raw, err := os.ReadFile(b.config)
	cfg := settings{Image: DefaultImage}
	if errors.Is(err, os.ErrNotExist) {
		cfg.Ports = Ports{SOCKS: 1080, HTTP: 8080, Admin: 9090}
		return cfg, nil
	}
	if err != nil {
		return settings{}, err
	}
	if json.Unmarshal(raw, &cfg) != nil || !validPorts(cfg.Ports) {
		return settings{}, errors.New("本地端口配置无效")
	}
	return cfg, nil
}

func (b *Backend) saveSettings(cfg settings) error {
	if !validPorts(cfg.Ports) {
		return errors.New("请使用三个不同的端口，范围 1–65535")
	}
	dir := filepath.Dir(b.config)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "ports-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(cfg)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), b.config)
}

func (b *Backend) token(create bool) (string, error) {
	const key = "admin-token"
	data, err := b.secrets.Get(key)
	if errors.Is(err, mygo.ErrSecretNotFound) && create {
		var buf [32]byte
		rand.Read(buf[:])
		data = []byte(hex.EncodeToString(buf[:]))
		err = b.secrets.Set(key, data)
	}
	if err != nil {
		return "", fmt.Errorf("钥匙串管理令牌不可用: %w", err)
	}
	if raw, err := hex.DecodeString(string(data)); err != nil || len(raw) != 32 {
		return "", errors.New("管理令牌格式无效")
	}
	return string(data), nil
}

func (b *Backend) inspect(ctx context.Context) (Snapshot, *api.Client, error) {
	cfg, err := b.settings()
	if err != nil {
		return Snapshot{Container: "unavailable"}, nil, err
	}
	state, actual, err := b.manager.inspect(ctx)
	p := cfg.Ports
	s := Snapshot{Container: state, Ports: p, Image: cfg.Image}
	if err != nil {
		return s, nil, err
	}
	if (state == "running" || state == "stopped") && actual != p {
		s.Container = "conflict"
		return s, nil, errors.New("容器端口与本地配置不匹配")
	}
	if state != "running" {
		return s, nil, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	s.Diagnostics = append([]string(nil), b.diagnostics...)
	if b.client == nil || b.port != p.Admin {
		token, err := b.token(false)
		if err != nil {
			return s, nil, err
		}
		b.client = api.NewClient(p.Admin, token)
		b.port = p.Admin
	}
	return s, b.client, nil
}

func (b *Backend) Snapshot(ctx context.Context) (Snapshot, error) {
	s, c, err := b.inspect(ctx)
	if err != nil || c == nil {
		return s, err
	}
	if err = c.Call(ctx, "GET", "/status", nil, &s.Status); err != nil {
		return s, err
	}
	switch s.Status.Login {
	case "logged_in":
		err = c.Call(ctx, "GET", "/nodes", nil, &s.Nodes)
	case "waiting":
		err = c.Call(ctx, "GET", "/login/qr.png", nil, &s.QR)
	}
	return s, errors.Join(err, c.Call(ctx, "GET", "/logs", nil, &s.Logs))
}

func (b *Backend) Do(ctx context.Context, action string, payload any) error {
	b.actions.Lock()
	defer b.actions.Unlock()
	if action == "ports" || action == "image" || action == "pull" {
		cfg, err := b.settings()
		if err != nil {
			return err
		}
		if action == "image" || action == "pull" {
			ref, ok := payload.(string)
			if !ok {
				return errors.New("请输入镜像名称或 ID")
			}
			ref = strings.TrimSpace(ref)
			if action == "pull" {
				if ref == "" || ref != cfg.Image {
					return errors.New("请先保存要拉取的镜像名")
				}
				return b.manager.pull(ctx, ref)
			}
			cfg.Image = ref
			return b.saveSettings(cfg)
		}
		state, _, err := b.manager.inspect(ctx)
		if err != nil {
			return err
		}
		if state != "missing" || b.initErr != nil {
			return errors.New("只能在首次安装前设置端口")
		}
		cfg.Ports, _ = payload.(Ports)
		return b.saveSettings(cfg)
	}
	switch action {
	case "start", "stop", "restart", "install", "upgrade":
		cfg, err := b.settings()
		if err != nil {
			return err
		}
		p := cfg.Ports
		var token string
		var source installSource
		if action == "install" || action == "upgrade" {
			switch input := payload.(type) {
			case string:
				source.deb = input
			case LocalImage:
				source.image = strings.TrimSpace(string(input))
				if source.image == "" || source.image != cfg.Image {
					return errors.New("请先保存要使用的镜像")
				}
			default:
				return errors.New("请选择安装包或 Docker 镜像")
			}
			state, actual, err := b.manager.inspect(ctx)
			if err != nil {
				return err
			}
			if (action == "install" && state != "missing") || (action == "upgrade" && actual != p) {
				return errors.New("容器或端口配置冲突")
			}
			token, err = b.token(action == "install")
			if err != nil {
				return err
			}
		}
		err = b.manager.change(ctx, action, source, token, p)
		b.mu.Lock()
		b.diagnostics, b.client = nil, nil
		b.mu.Unlock()
		return err
	}
	_, c, err := b.inspect(ctx)
	if err != nil {
		return err
	}
	if c == nil {
		return errors.New("容器尚未启动")
	}
	switch action {
	case "diagnostics":
		var lines []string
		if err := c.Call(ctx, "GET", "/diagnostics", nil, &lines); err != nil {
			return err
		}
		b.mu.Lock()
		b.diagnostics = lines
		b.mu.Unlock()
		return nil
	case "login":
		company, _ := payload.(string)
		return c.Call(ctx, "POST", "/login/start", map[string]string{"company": strings.TrimSpace(company)}, nil)
	case "cancel":
		return c.Call(ctx, "POST", "/login/cancel", nil, nil)
	case "logout":
		return c.Call(ctx, "POST", "/logout", nil, nil)
	case "disconnect", "reconnect":
		return c.Call(ctx, "POST", "/vpn/"+action, nil, nil)
	case "connect":
		return c.Call(ctx, "POST", "/vpn/connect", payload, nil)
	case "config":
		return c.Call(ctx, "PUT", "/config", payload, nil)
	default:
		return errors.New("未知操作")
	}
}

// Watch coalesces notifications so a slow UI cannot block the SSE reader.
func (b *Backend) Watch(ctx context.Context, changed func()) {
	updates := make(chan struct{}, 1)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-updates:
				changed()
			}
		}
	}()
	for ctx.Err() == nil {
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, client, err := b.inspect(check)
		cancel()
		if err == nil && client != nil {
			client.Watch(ctx, func() {
				select {
				case updates <- struct{}{}:
				default:
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

var domainPattern = regexp.MustCompile(`^[a-zA-Z0-9-]+(\.[a-zA-Z0-9-]+)*$`)

func Clash(p Ports, domain string) string {
	result := fmt.Sprintf("prepend-proxies:\n  - {name: Feilian, type: socks5, server: 127.0.0.1, port: %d, udp: false}\n", p.SOCKS)
	if domainPattern.MatchString(domain) {
		result += "prepend-rules:\n  - DOMAIN-SUFFIX," + domain + ",Feilian\n"
	}
	return result
}
