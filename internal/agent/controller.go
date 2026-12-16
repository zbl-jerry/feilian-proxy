package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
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
	Config     api.Config
	Desired    bool
	Recovering bool
}

type Controller struct {
	root                                context.Context
	provider                            Provider
	file                                string
	restart                             chan struct{}
	op                                  sync.Mutex // Serialize service mutations and the background recovery loop.
	mu                                  sync.Mutex // Snapshot reads must not wait for the service.
	stopping                            int        // Block forwarding before waiting for an in-flight refresh.
	refreshCancel                       context.CancelFunc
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
		state: api.Status{Version: api.Version, Login: "unknown", Service: "starting", Health: "unknown", VPN: api.VPN{Status: "unknown"}, Config: prefs.Config, DesiredConnected: prefs.Desired, Recovering: prefs.Recovering && prefs.Desired}}, nil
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
	return c.persist(cfg, desired, false)
}

func (c *Controller) persist(cfg api.Config, desired, recovering bool) error {
	if !validConfig(cfg) {
		return errors.New("检查间隔须为 5–3600 秒，探测地址须为不含凭据或查询串的 HTTPS URL，或留空")
	}
	data, err := json.Marshal(preferences{Config: cfg, Desired: desired, Recovering: recovering})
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
		s.Recovering = recovering
		if !desired {
			s.Health = "unknown"
			s.LatencyMS = 0
		}
	})
	return nil
}

func (c *Controller) notifyLocked(msg string) {
	if msg != "" {
		log.Print(msg)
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
	s := c.Snapshot()
	if s.Login == "logged_in" || s.Login == "starting" || s.Login == "waiting" {
		return errors.New("已登录或正在登录")
	}
	// The daemon does not expose a reliable organization identifier. Clear
	// previous targets before it can change the active organization, even
	// if the subsequent scan is cancelled or the agent exits mid-login.
	if err := c.clearSession(s); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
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
			var detail interface{ LoginMessage() string }
			switch {
			case errors.Is(ctx.Err(), context.Canceled):
				msg = "已取消登录"
			case errors.As(err, &detail):
				msg = detail.LoginMessage()
			case errors.Is(err, context.DeadlineExceeded):
				msg = "扫码登录超时，请重试"
			default:
				msg = "登录失败，请检查公司代码与服务状态"
			}
		}
		c.state.Message = msg
		c.notifyLocked("[agent] " + msg)
	}()
	return nil
}

func (c *Controller) Action(ctx context.Context, action string, payload any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	stopping := action == "disconnect" || action == "logout"
	if stopping {
		c.mu.Lock()
		c.stopping++
		if c.refreshCancel != nil {
			c.refreshCancel()
		}
		c.mu.Unlock()
		c.flows.closeAll()
		defer func() { c.mu.Lock(); c.stopping--; c.mu.Unlock() }()
	}
	c.op.Lock()
	defer c.op.Unlock()
	if err := ctx.Err(); err != nil && !stopping {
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
		target := s.Config.Node
		if cfg.Node != (api.Node{}) && (cfg.Node.ID != target.ID || cfg.Node.Mode != target.Mode || cfg.Node.Name != target.Name) {
			return errors.New("设置不能修改节点，请使用连接节点操作")
		}
		cfg.Node = target
		if err := c.persist(cfg, s.DesiredConnected, s.Recovering); err != nil {
			return err
		}
		c.nextCheck = time.Time{}
		c.failures = 0
		return nil
	case "restart":
		select {
		case c.restart <- struct{}{}:
		default:
		}
		return nil
	case "disconnect", "logout":
		return c.stop(ctx, s, action == "logout")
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
		if s.VPN.Status == "unknown" {
			v, err := c.provider.Status(ctx)
			if err != nil {
				return err
			}
			s.VPN = v
		}
		if s.VPN.Status == "disconnected" {
			if err := c.save(cfg, true); err != nil {
				return err
			}
		} else if err := c.prepareSwitch(ctx, cfg.Node); err != nil {
			c.update("[service] 切换连接失败", func(s *api.Status) {
				s.Message = "切换失败，未能确认旧连接已断开，请重试"
			})
			return err
		}
		c.reset()
		return c.connect(ctx, cfg.Node)
	}
	return errors.New("不支持的操作")
}

func resetTarget(cfg api.Config) api.Config {
	cfg.Node = api.Node{ID: -1, Name: "AUTO", Mode: "split"}
	cfg.CheckURL = ""
	return cfg
}

func (c *Controller) clearSession(s api.Status) error {
	c.reset()
	c.flows.closeAll()
	// Even an apparently clean snapshot can follow a failed logout write.
	return c.save(resetTarget(s.Config), false)
}

func (c *Controller) stop(ctx context.Context, s api.Status, logout bool) error {
	c.reset()
	cfg := s.Config
	if logout {
		cfg = resetTarget(cfg)
	}
	// Pause even when the state volume is full or read-only.
	c.update("", func(st *api.Status) {
		st.DesiredConnected, st.Recovering = false, false
		st.Health, st.LatencyMS = "unknown", 0
		st.Config = cfg
	})
	c.flows.closeAll()
	var saveErr error
	if err := c.save(cfg, false); err != nil {
		saveErr = errors.New("代理已暂停，但无法保存停止设置，重启后可能自动连接")
	}
	var opErr error
	if s.VPN.Status != "disconnected" {
		opErr = c.disconnectAndWait(ctx)
	}
	msg := ""
	if opErr != nil {
		msg = "代理已暂停，飞连服务未确认断开，请重试"
	} else if logout {
		opErr = c.provider.Logout(ctx)
		if opErr != nil {
			msg = "已停止连接，退出登录失败，请重试"
		}
	}
	if saveErr != nil {
		if msg != "" {
			msg += "。"
		}
		msg += saveErr.Error()
	}
	event := "[agent] 已停止连接"
	if msg != "" {
		event = "[agent] " + msg
	}
	c.update(event, func(st *api.Status) {
		st.Message = msg
		if logout && opErr == nil {
			st.Login = "logged_out"
		}
	})
	return errors.Join(saveErr, opErr)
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

// Automatic recovery retains the selected target and connection intent.
// Persist the pause across a restart until the old tunnel is confirmed down.
func (c *Controller) recoverTunnel(ctx context.Context, cfg api.Config, disconnected bool) {
	if ctx.Err() != nil {
		return
	}
	c.update("", func(s *api.Status) { s.Recovering = true; s.Health = "unhealthy" })
	c.flows.closeAll()
	if err := c.persist(cfg, true, true); err != nil {
		c.retry("无法保存恢复状态，代理已暂停，稍后重试")
		return
	}
	if !disconnected {
		if err := c.disconnectAndWait(ctx); err != nil {
			c.retry("未确认旧连接断开，代理已暂停，稍后重试")
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	if err := c.save(cfg, true); err != nil {
		c.retry("无法保存恢复状态，代理已暂停，稍后重试")
		return
	}
	_ = c.connect(ctx, cfg.Node)
}

func (c *Controller) connect(ctx context.Context, node api.Node) error {
	if err := ctx.Err(); err != nil {
		return err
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
	c.mu.Lock()
	if c.stopping != 0 {
		c.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	c.refreshCancel = cancel
	c.mu.Unlock()
	defer func() {
		cancel()
		c.mu.Lock()
		c.refreshCancel = nil
		c.mu.Unlock()
	}()
	s := c.Snapshot()
	if s.Login == "starting" || s.Login == "waiting" {
		return
	}
	v, err := c.provider.Status(ctx)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		needsLogin := errors.Is(err, api.ErrLoginRequired)
		msg := ""
		if needsLogin && (s.Service != "running" || s.Login != "logged_out") {
			msg = "[service] 飞连服务已就绪，请扫码登录"
		} else if !needsLogin && s.Service == "running" {
			msg = "[service] 等待飞连服务响应"
		}
		c.update(msg, func(s *api.Status) {
			s.VPN = api.VPN{Status: "unknown"}
			s.Health = "unknown"
			if needsLogin {
				// Keep the last login result visible across background polls.
				if s.Login != "logged_out" || s.Message == "" {
					s.Message = "请扫码登录"
				}
				s.Login = "logged_out"
				s.Service = "running"
			} else {
				s.Login = "unknown"
				s.Service = "starting"
				s.Message = "等待飞连服务响应"
			}
		})
		c.flows.closeAll()
		if needsLogin && (s.DesiredConnected || s.Config != resetTarget(s.Config)) {
			if err := c.clearSession(s); err != nil {
				c.update("", func(st *api.Status) {
					st.DesiredConnected = false
					st.Recovering = false
					st.Message = "登录已失效，无法保存重置后的连接设置"
				})
			}
		}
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
		if !st.Recovering && (s.Login != "logged_in" || msg != "") && (st.DesiredConnected || v.Status == "disconnected") {
			st.Message = ""
		}
		if v.Status != "connected" {
			st.Health = "unknown"
		}
	})
	if s.Recovering {
		if s.DesiredConnected && s.Config.Watchdog && !now.Before(c.nextTry) {
			c.recoverTunnel(ctx, s.Config, v.Status == "disconnected")
		}
		return
	}
	if v.Status != "connected" {
		c.flows.closeAll()
		if !c.connectingUntil.IsZero() && !now.Before(c.connectingUntil) {
			c.retry("等待 VPN 连接超时")
			return
		}
		if s.DesiredConnected && s.Config.Watchdog && now.After(c.nextTry) && c.connectingUntil.IsZero() {
			switch v.Status {
			case "disconnected":
				_ = c.connect(ctx, s.Config.Node)
			case "connecting", "reasserting", "disconnecting":
				if c.retries == 0 {
					c.connectingUntil = now.Add(30 * time.Second)
				} else {
					c.recoverTunnel(ctx, s.Config, false)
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
	if ctx.Err() != nil {
		return
	}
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
		c.recoverTunnel(ctx, s.Config, false)
	}
}
