package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"feilian-proxy/internal/api"
)

type Provider interface {
	Status(context.Context) (api.VPN, error)
	Nodes(context.Context) ([]api.Node, error)
	Login(context.Context, string, func([]byte)) error
	Connect(context.Context, api.Node) error
	Disconnect(context.Context) error
	Logout(context.Context) error
}

type preferences struct {
	Config  api.Config
	Desired bool
}

type Controller struct {
	root                                context.Context
	provider                            Provider
	file                                string
	restart                             chan struct{}
	op                                  sync.Mutex // Serialize service mutations and the background recovery loop.
	mu                                  sync.Mutex // Snapshot reads must not wait for the service.
	state                               api.Status
	logs                                []string
	changed                             chan struct{}
	qr                                  []byte
	loginCancel                         context.CancelFunc
	loginDone                           chan struct{}
	flows                               flowSet
	check                               func(context.Context, string) error
	nextCheck, nextTry, connectingUntil time.Time
	failures, retries                   int
}

func New(ctx context.Context, p Provider, file string) (*Controller, error) {
	prefs := preferences{Config: api.Config{Watchdog: true, Interval: 60, Node: api.Node{ID: -1, Name: "AUTO", Mode: "split"}}}
	data, err := os.ReadFile(file)
	if err == nil {
		if json.Unmarshal(data, &prefs) != nil || !validConfig(prefs.Config) {
			return nil, errors.New("连接配置文件损坏")
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return &Controller{root: ctx, provider: p, file: file, check: probe, restart: make(chan struct{}, 1), changed: make(chan struct{}),
		state: api.Status{Version: api.Version, Login: "unknown", Service: "starting", Health: "unknown", VPN: api.VPN{Status: "unknown"}, Config: prefs.Config, DesiredConnected: prefs.Desired}}, nil
}

func validConfig(c api.Config) bool {
	if c.Interval < 5 || c.Interval > 3600 || (c.Node.Mode != "split" && c.Node.Mode != "full") {
		return false
	}
	if c.CheckURL == "" {
		return true
	}
	u, err := url.Parse(c.CheckURL)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

func (c *Controller) save(cfg api.Config, desired bool) error {
	if !validConfig(cfg) {
		return errors.New("检查间隔须为 5–3600 秒，探测地址须为不含凭据或查询串的 HTTPS URL，或留空")
	}
	data, err := json.Marshal(preferences{cfg, desired})
	if err != nil {
		return err
	}
	if err = os.WriteFile(c.file+".tmp", data, 0600); err == nil {
		err = os.Rename(c.file+".tmp", c.file)
	}
	if err != nil {
		return errors.New("无法保存连接配置")
	}
	c.update("", func(s *api.Status) {
		s.Config = cfg
		s.DesiredConnected = desired
		if !desired {
			s.Health = "unknown"
			s.LatencyMS = 0
		}
	})
	return nil
}

func (c *Controller) notifyLocked(msg string) {
	if msg != "" {
		c.logs = append(c.logs, time.Now().Format(time.RFC3339)+" "+msg)
		if len(c.logs) > 300 {
			c.logs = c.logs[1:]
		}
	}
	close(c.changed)
	c.changed = make(chan struct{})
}
func (c *Controller) update(msg string, f func(*api.Status)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	before := c.state
	f(&c.state)
	if c.state != before || msg != "" {
		c.notifyLocked(msg)
	}
}
func (c *Controller) Snapshot() api.Status {
	c.mu.Lock()
	s := c.state
	c.mu.Unlock()
	s.Connections, s.BytesIn, s.BytesOut = c.flows.stats()
	return s
}
func (c *Controller) Changed() <-chan struct{} { c.mu.Lock(); defer c.mu.Unlock(); return c.changed }
func (c *Controller) Logs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string{}, c.logs...)
}
func (c *Controller) QR() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.qr...)
}
func (c *Controller) Nodes(ctx context.Context) ([]api.Node, error) { return c.provider.Nodes(ctx) }

func (c *Controller) startLogin(company string) error {
	company = strings.TrimSpace(company)
	if company == "" || len(company) > 128 {
		return errors.New("请输入公司代码")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loginCancel != nil || c.state.Login == "logged_in" {
		return errors.New("已登录或正在登录")
	}
	ctx, cancel := context.WithTimeout(c.root, 10*time.Minute)
	done := make(chan struct{})
	c.loginCancel, c.loginDone = cancel, done
	c.state.Login, c.state.Message = "starting", ""
	c.notifyLocked("[agent] 正在获取二维码")
	go func() {
		defer close(done)
		defer cancel()
		err := c.provider.Login(ctx, company, func(png []byte) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if ctx.Err() == nil {
				c.qr = append([]byte(nil), png...)
				c.state.Login = "waiting"
				c.notifyLocked("[agent] 请用飞连 App 扫码")
			}
		})
		c.mu.Lock()
		defer c.mu.Unlock()
		c.loginCancel, c.qr = nil, nil
		c.state.Login = "logged_in"
		msg := "登录成功"
		if err != nil {
			c.state.Login = "logged_out"
			msg = "登录失败或已超时，请检查公司代码与服务状态"
			if errors.Is(ctx.Err(), context.Canceled) {
				msg = "已取消登录"
			}
		}
		c.state.Message = msg
		c.notifyLocked("[agent] " + msg)
	}()
	return nil
}

func (c *Controller) Action(ctx context.Context, action string, payload any) error {
	c.op.Lock()
	defer c.op.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	cancel, done := c.loginCancel, c.loginDone
	c.mu.Unlock()
	if action == "cancel" {
		if cancel != nil {
			cancel()
			select {
			case <-done:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	if cancel != nil {
		return errors.New("请先结束扫码登录")
	}
	s := c.Snapshot()
	switch action {
	case "login":
		return c.startLogin(payload.(string))
	case "config":
		cfg := payload.(api.Config)
		if cfg.Node.Name == "" {
			cfg.Node = s.Config.Node
		}
		c.nextCheck = time.Time{}
		c.failures = 0
		return c.save(cfg, s.DesiredConnected)
	case "restart":
		select {
		case c.restart <- struct{}{}:
		default:
		}
		return nil
	case "disconnect", "logout":
		if err := c.save(s.Config, false); err != nil {
			return err
		}
		c.reset()
		c.flows.closeAll()
		if s.VPN.Status != "disconnected" {
			if err := c.disconnectAndWait(ctx); err != nil {
				c.update("[service] 断开请求失败", func(s *api.Status) {
					s.Message = "代理已暂停，飞连服务未确认断开，请重试"
				})
				return err
			}
		}
		if action == "logout" {
			if err := c.provider.Logout(ctx); err != nil {
				return err
			}
		}
		c.update("[agent] 已停止连接", func(s *api.Status) {
			s.VPN = api.VPN{Status: "disconnected"}
			s.Health = "unknown"
			s.Message = ""
			if action == "logout" {
				s.Login = "logged_out"
			}
		})
		return nil
	case "connect", "reconnect":
		if s.Login != "logged_in" {
			return api.ErrLoginRequired
		}
		cfg := s.Config
		if action == "connect" {
			cfg.Node = payload.(api.Node)
		}
		if !validConfig(cfg) {
			return errors.New("节点模式无效")
		}
		switching := s.VPN.Status != "disconnected"
		if !switching {
			if err := c.save(cfg, true); err != nil {
				return err
			}
		}
		c.reset()
		return c.connect(ctx, cfg.Node, switching)
	}
	return errors.New("不支持的操作")
}

// A switch is fail-closed, including when the process restarts between RPCs.
// Do not persist the new target until the old tunnel is confirmed down.
func (c *Controller) prepareSwitch(ctx context.Context, node api.Node) error {
	cfg := c.Snapshot().Config
	if err := c.save(cfg, false); err != nil {
		return err
	}
	c.flows.closeAll()
	if err := c.disconnectAndWait(ctx); err != nil {
		return err
	}
	cfg.Node = node
	return c.save(cfg, true)
}

// A successful Disconnect RPC only acknowledges the request.
func (c *Controller) disconnectAndWait(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if err := c.provider.Disconnect(ctx); err != nil {
		return err
	}
	for {
		v, err := c.provider.Status(ctx)
		if err != nil {
			return err
		}
		if v.Status == "disconnected" {
			c.update("", func(s *api.Status) { s.VPN = v })
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (c *Controller) reset() {
	c.failures, c.retries = 0, 0
	c.connectingUntil, c.nextCheck, c.nextTry = time.Time{}, time.Time{}, time.Time{}
}

func (c *Controller) retry(msg string) {
	delay := min(5*time.Second<<min(c.retries, 6), 5*time.Minute)
	c.retries++
	c.nextTry = time.Now().Add(delay)
	c.connectingUntil = time.Time{}
	c.update("[agent] "+msg, func(s *api.Status) { s.Message = msg })
}

func (c *Controller) connect(ctx context.Context, node api.Node, disconnect bool) error {
	if disconnect {
		if err := c.prepareSwitch(ctx, node); err != nil {
			c.update("[service] 切换连接失败", func(s *api.Status) {
				s.Message = "切换失败，未能确认旧连接已断开，请重试"
			})
			return err
		}
	}
	c.update("[agent] 正在连接", func(s *api.Status) {
		s.VPN = api.VPN{Status: "connecting", Node: node.Name, Mode: node.Mode}
		s.Message = ""
		s.Health = "unknown"
	})
	c.flows.closeAll()
	if err := c.provider.Connect(ctx, node); err != nil {
		c.update("", func(s *api.Status) { s.VPN.Status = "unknown" })
		c.retry("连接失败，请检查节点和登录状态")
		return err
	}
	c.connectingUntil = time.Now().Add(30 * time.Second)
	c.nextCheck = time.Time{}
	c.failures = 0
	return nil
}

func (c *Controller) Run(ctx context.Context) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		c.refresh(ctx)
		select {
		case <-ctx.Done():
			c.flows.closeAll()
			return
		case <-tick.C:
		}
	}
}

func (c *Controller) refresh(ctx context.Context) {
	if !c.op.TryLock() {
		return
	}
	defer c.op.Unlock()
	s := c.Snapshot()
	if s.Login == "starting" || s.Login == "waiting" {
		return
	}
	v, err := c.provider.Status(ctx)
	if err != nil {
		c.update("", func(s *api.Status) {
			s.VPN = api.VPN{Status: "unknown"}
			s.Health = "unknown"
			if errors.Is(err, api.ErrLoginRequired) {
				s.Login = "logged_out"
				s.Service = "running"
				s.Message = "请扫码登录"
			} else {
				s.Login = "unknown"
				s.Service = "starting"
				s.Message = "等待飞连服务响应"
			}
		})
		c.flows.closeAll()
		return
	}
	now := time.Now()
	if v.Status != "connected" && now.Before(c.connectingUntil) {
		v.Status = "connecting"
	}
	msg := ""
	if v.Status != s.VPN.Status {
		msg = "[service] VPN " + v.Status
	}
	c.update(msg, func(st *api.Status) {
		st.VPN = v
		st.Login = "logged_in"
		st.Service = "running"
		if (s.Login != "logged_in" || msg != "") && (st.DesiredConnected || v.Status == "disconnected") {
			st.Message = ""
		}
		if v.Status != "connected" {
			st.Health = "unknown"
		}
	})
	if v.Status != "connected" {
		c.flows.closeAll()
		if !c.connectingUntil.IsZero() && !now.Before(c.connectingUntil) {
			c.retry("等待 VPN 连接超时")
			return
		}
		if s.DesiredConnected && s.Config.Watchdog && now.After(c.nextTry) && c.connectingUntil.IsZero() {
			switch v.Status {
			case "disconnected":
				_ = c.connect(ctx, s.Config.Node, false)
			case "connecting", "reasserting", "disconnecting":
				if c.retries == 0 {
					c.connectingUntil = now.Add(30 * time.Second)
				} else {
					_ = c.connect(ctx, s.Config.Node, true)
				}
			}
		}
		return
	}
	c.connectingUntil = time.Time{}
	if !s.DesiredConnected || now.Before(c.nextCheck) {
		return
	}
	c.nextCheck = now.Add(time.Duration(s.Config.Interval) * time.Second)
	start := time.Now()
	err = c.check(ctx, s.Config.CheckURL)
	if err == nil {
		c.failures, c.retries = 0, 0
		c.update("", func(s *api.Status) {
			s.Health = "healthy"
			s.LatencyMS = time.Since(start).Milliseconds()
			s.Message = ""
		})
		return
	}
	c.failures++
	msg = fmt.Sprintf("隧道或内网探测失败 %d 次", c.failures)
	c.update("[watchdog] "+msg, func(s *api.Status) { s.Health = "unhealthy"; s.LatencyMS = 0; s.Message = msg })
	if c.failures >= 2 && s.Config.Watchdog && now.After(c.nextTry) {
		_ = c.connect(ctx, s.Config.Node, true)
	}
}
