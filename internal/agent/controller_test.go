package agent

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"feilian-proxy/internal/api"
)

type simulatedVPN struct {
	scan                  chan struct{}
	vpn                   api.VPN
	connects, disconnects int
}

func (p *simulatedVPN) Status(context.Context) (api.VPN, error) {
	if p.vpn.Status == "" {
		return api.VPN{}, api.ErrLoginRequired
	}
	return p.vpn, nil
}
func (p *simulatedVPN) Nodes(context.Context) ([]api.Node, error) {
	return []api.Node{{Name: "Office", ID: 42, Mode: "split"}}, nil
}
func (p *simulatedVPN) Login(ctx context.Context, company string, qr func([]byte)) error {
	if company != "demo" {
		return errors.New("bad company")
	}
	qr([]byte("mock QR"))
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.scan:
		p.vpn.Status = "disconnected"
		return nil
	}
}
func (p *simulatedVPN) Connect(_ context.Context, node api.Node) error {
	p.connects++
	p.vpn = api.VPN{Status: "connecting", Node: node.Name, Mode: node.Mode}
	return nil
}
func (p *simulatedVPN) Disconnect(context.Context) error {
	p.disconnects++
	p.vpn = api.VPN{Status: "disconnected"}
	return nil
}
func (p *simulatedVPN) Logout(context.Context) error { p.vpn = api.VPN{}; return nil }

func testController(t *testing.T, p *simulatedVPN) *Controller {
	t.Helper()
	c, err := New(t.Context(), p, filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	c.check = func(context.Context, string) error { return nil }
	c.refresh(t.Context())
	return c
}

type failedLogin struct {
	*simulatedVPN
	err error
}

func (p failedLogin) Login(context.Context, string, func([]byte)) error { return p.err }

type loginFailure struct{}

func (loginFailure) Error() string { return "private RPC details" }
func (loginFailure) LoginMessage() string {
	return "获取扫码凭证失败，飞连服务返回错误码 403"
}

func TestLoginFailureVisibleAndRedacted(t *testing.T) {
	previous := log.Writer()
	t.Cleanup(func() { log.SetOutput(previous) })
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errors.New("private RPC details"), "登录失败，请检查公司代码与服务状态"},
		{loginFailure{}, "获取扫码凭证失败，飞连服务返回错误码 403"},
		{context.DeadlineExceeded, "扫码登录超时，请重试"},
	} {
		var output strings.Builder
		log.SetOutput(&output)
		p := &simulatedVPN{}
		c := testController(t, p)
		c.provider = failedLogin{p, tc.err}
		if err := c.Action(t.Context(), "login", "private-company"); err != nil {
			t.Fatal(err)
		}
		<-c.loginDone
		c.refresh(t.Context())
		if s := c.Snapshot(); s.Login != "logged_out" || s.Message != tc.want {
			t.Fatalf("lost login error after refresh: %q", s.Message)
		}
		for _, logs := range []string{output.String(), strings.Join(c.Logs(), "\n")} {
			if !strings.Contains(logs, tc.want) || strings.Contains(logs, "private") || strings.Count(logs, "飞连服务已就绪") != 1 {
				t.Fatal("unexpected login logs")
			}
		}
	}
}

func TestControllerSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	p := &simulatedVPN{scan: make(chan struct{})}
	c := testController(t, p)
	srv := httptest.NewServer(Handler(c, testHTTPToken))
	defer srv.Close()
	defer cancel()
	client := api.NewClient(srv.Listener.Addr().(*net.TCPAddr).Port, testHTTPToken)
	call := func(method, path string, in, out any) {
		t.Helper()
		if err := client.Call(ctx, method, path, in, out); err != nil {
			t.Fatal(path, err)
		}
	}
	waitLogin := func(want string) {
		t.Helper()
		for {
			changed := c.Changed()
			var s api.Status
			call("GET", "/status", nil, &s)
			if s.Login == want {
				return
			}
			select {
			case <-changed:
			case <-ctx.Done():
				t.Fatal("waiting for login", want)
			}
		}
	}
	denied := func() {
		t.Helper()
		if conn, err := c.Dial(ctx, "tcp", "127.0.0.1:0"); conn != nil || !errors.Is(err, errUnavailable) {
			t.Fatalf("unexpected dial: %v %v", conn, err)
		}
	}
	denied()
	if err := client.Call(ctx, "POST", "/vpn/reconnect", nil, nil); err == nil {
		t.Fatal("reconnected while logged out")
	}
	events := make(chan struct{}, 8)
	go client.Watch(ctx, func() {
		select {
		case events <- struct{}{}:
		case <-ctx.Done():
		}
	})
	waitEvent := func() {
		select {
		case <-events:
		case <-ctx.Done():
			t.Fatal("no SSE event")
		}
	}
	waitEvent()
	login := map[string]string{"company": "demo"}
	call("POST", "/login/start", login, nil)
	waitLogin("waiting")
	waitEvent()
	var png []byte
	call("GET", "/login/qr.png", nil, &png)
	if string(png) != "mock QR" {
		t.Fatal("missing QR")
	}
	call("POST", "/login/cancel", nil, nil)
	waitLogin("logged_out")
	if err := client.Call(ctx, "GET", "/login/qr.png", nil, &png); err == nil {
		t.Fatal("stale QR")
	}
	call("POST", "/login/start", login, nil)
	waitLogin("waiting")
	close(p.scan)
	waitLogin("logged_in")
	var nodes []api.Node
	call("GET", "/nodes", nil, &nodes)
	call("POST", "/vpn/connect", nodes[0], nil)
	denied()
	p.vpn.Status = "connected"
	c.refresh(ctx)
	if s := c.Snapshot(); !s.DesiredConnected || s.Health != "healthy" || s.Config.Node.ID != 42 {
		t.Fatal(s)
	}
	call("POST", "/vpn/disconnect", nil, nil)
	denied()
	restarted, err := New(ctx, p, c.file)
	if err != nil {
		t.Fatal(err)
	}
	restarted.refresh(ctx)
	if s := restarted.Snapshot(); s.DesiredConnected || s.Config.Node != nodes[0] || p.connects != 1 {
		t.Fatal(s, p.connects)
	}
	call("POST", "/logout", nil, nil)
	waitLogin("logged_out")
}

func TestControllerRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		p := &simulatedVPN{vpn: api.VPN{Status: "disconnected"}}
		c := testController(t, p)
		cfg := c.Snapshot().Config
		cfg.CheckURL = "https://user:secret@example.invalid"
		if c.Action(ctx, "config", cfg) == nil {
			t.Fatal("accepted credentials")
		}
		cfg.CheckURL = "https://test.invalid/"
		if err := c.Action(ctx, "config", cfg); err != nil {
			t.Fatal(err)
		}
		if err := c.Action(ctx, "connect", cfg.Node); err != nil {
			t.Fatal(err)
		}
		time.Sleep(31 * time.Second)
		c.refresh(ctx)
		if c.retries != 1 || c.nextTry.Before(time.Now()) {
			t.Fatal("expected retry after connection timeout")
		}
		p.vpn.Status = "disconnected"
		c.refresh(ctx)
		if p.connects != 1 {
			t.Fatal("backoff ignored")
		}
		time.Sleep(6 * time.Second)
		c.refresh(ctx)
		if p.connects != 2 {
			t.Fatal("no retry")
		}
		p.vpn.Status = "connected"
		c.refresh(ctx)
		if c.Snapshot().Health != "healthy" || c.retries != 0 {
			t.Fatal("no recovery")
		}
		p.vpn.Status = "disconnected"
		c.refresh(ctx)
		if p.connects != 3 {
			t.Fatal("no reconnect after outage")
		}
		p.vpn.Status = "connected"
		c.check = func(_ context.Context, target string) error {
			if target != cfg.CheckURL {
				t.Fatal(target)
			}
			return errUnavailable
		}
		c.refresh(ctx)
		if c.Snapshot().Health != "unhealthy" || p.connects != 3 {
			t.Fatal("first failed probe")
		}
		time.Sleep(61 * time.Second)
		c.refresh(ctx)
		if p.connects != 4 || p.disconnects != 1 {
			t.Fatal("stale tunnel was not replaced")
		}
		cfg.Watchdog = false
		if err := c.Action(ctx, "config", cfg); err != nil {
			t.Fatal(err)
		}
		p.vpn.Status = "disconnected"
		for range 3 {
			time.Sleep(time.Minute)
			c.refresh(ctx)
		}
		if p.connects != 4 {
			t.Fatal("reconnected with watchdog disabled")
		}
	})
}

func TestConcurrentSnapshots(t *testing.T) {
	c := testController(t, &simulatedVPN{vpn: api.VPN{Status: "disconnected"}})
	var group sync.WaitGroup
	for range 4 {
		group.Go(func() {
			for range 100 {
				c.Snapshot()
				c.Logs()
				c.QR()
				c.Changed()
			}
		})
	}
	for i := range 50 {
		cfg := c.Snapshot().Config
		cfg.Interval = 5 + i
		if err := c.Action(t.Context(), "config", cfg); err != nil {
			t.Fatal(err)
		}
		c.refresh(t.Context())
	}
	group.Wait()
}

func TestControllerClosesFlowsOnSessionLoss(t *testing.T) {
	p := &simulatedVPN{vpn: api.VPN{Status: "disconnected"}}
	c := testController(t, p)
	if err := c.Action(t.Context(), "connect", c.Snapshot().Config.Node); err != nil {
		t.Fatal(err)
	}
	p.vpn.Status = "connected"
	c.refresh(t.Context())
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	client.SetDeadline(time.Now().Add(time.Second))
	f := &flow{Conn: client, set: &c.flows}
	c.flows.active = map[*flow]struct{}{f: {}}
	if c.Snapshot().Connections != 1 {
		t.Fatal("missing active connection")
	}
	p.vpn.Status = ""
	c.refresh(t.Context())
	if s := c.Snapshot(); s.Login != "logged_out" || s.Connections != 0 {
		t.Fatal(s)
	}
	if _, err := client.Write(nil); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
}

func TestStuckConnecting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &simulatedVPN{vpn: api.VPN{Status: "disconnected"}}
		c := testController(t, p)
		if err := c.Action(t.Context(), "connect", api.Node{ID: 42, Name: "Office", Mode: "split"}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(31 * time.Second)
		c.refresh(t.Context())
		time.Sleep(6 * time.Second)
		c.refresh(t.Context())
		if p.disconnects != 1 || p.connects != 2 {
			t.Fatalf("reconnect not attempted: %+v", p)
		}
	})
}

func TestExpiredQueuedAction(t *testing.T) {
	p := &simulatedVPN{vpn: api.VPN{Status: "disconnected"}}
	c := testController(t, p)
	c.op.Lock()
	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { result <- c.Action(ctx, "connect", api.Node{ID: 42, Name: "Office", Mode: "split"}) }()
	cancel()
	c.op.Unlock()
	if !errors.Is(<-result, context.Canceled) || c.Snapshot().DesiredConnected || p.connects != 0 {
		t.Fatal("expired command changed connection intent")
	}
	again, err := New(t.Context(), p, c.file)
	if err != nil || again.Snapshot().DesiredConnected {
		t.Fatal("expired intent persisted")
	}
}

func TestUnknownActiveNode(t *testing.T) {
	p := &simulatedVPN{vpn: api.VPN{Status: "connected"}}
	c := testController(t, p)
	if c.Snapshot().VPN.Node != "" {
		t.Fatal("an unconfirmed node was displayed")
	}
}

type stubbornVPN struct{ *simulatedVPN }

func (stubbornVPN) Disconnect(context.Context) error { return errors.New("failed") }
func TestDisconnectRejected(t *testing.T) {
	p := &simulatedVPN{vpn: api.VPN{Status: "connected"}}
	c := testController(t, p)
	c.provider = stubbornVPN{p}
	if err := c.save(c.Snapshot().Config, true); err != nil {
		t.Fatal(err)
	}
	c.refresh(t.Context())
	if c.Snapshot().Health != "healthy" {
		t.Fatal("expected healthy state initially")
	}
	if c.Action(t.Context(), "disconnect", nil) == nil {
		t.Fatal("failed disconnect silently accepted")
	}
	c.refresh(t.Context())
	s := c.Snapshot()
	if s.Health != "unknown" || s.DesiredConnected || s.VPN.Status != "connected" || s.LatencyMS != 0 {
		t.Fatalf("incorrect paused state: %+v", s)
	}
}

func TestRejectedSwitchCannotResumeOldNode(t *testing.T) {
	p := &simulatedVPN{vpn: api.VPN{Status: "connected", Node: "A", Mode: "split"}}
	c := testController(t, p)
	c.provider = stubbornVPN{p}
	if err := c.save(c.Snapshot().Config, true); err != nil {
		t.Fatal(err)
	}
	err := c.Action(t.Context(), "connect", api.Node{Name: "B", ID: 2, Mode: "split"})
	if err == nil {
		t.Fatal("switch unexpectedly succeeded")
	}
	c.refresh(t.Context())
	s := c.Snapshot()
	if s.DesiredConnected || s.VPN.Node != "A" || s.Message == "" || s.Health == "healthy" {
		t.Fatalf("switch resumed old node: %+v", s)
	}
	again, err := New(t.Context(), c.provider, c.file)
	if err != nil || again.Snapshot().DesiredConnected {
		t.Fatal("failed switch was persisted as active")
	}
}

type unavailableVPN struct{ stubbornVPN }

func (unavailableVPN) Status(context.Context) (api.VPN, error) {
	return api.VPN{}, errors.New("unavailable")
}
func TestDisconnectAfterStatusError(t *testing.T) {
	c := testController(t, &simulatedVPN{})
	c.provider = unavailableVPN{}
	c.refresh(t.Context())
	if c.Snapshot().VPN.Status == "disconnected" || c.Action(t.Context(), "disconnect", nil) == nil {
		t.Fatal("unknown vendor status must not be interpreted as disconnected")
	}
}

type delayedVPN struct{ *simulatedVPN }

func (p delayedVPN) Disconnect(context.Context) error { p.disconnects++; return nil }

func TestDisconnectAcknowledgedBeforeTunnelIsDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &simulatedVPN{vpn: api.VPN{Status: "connected", Node: "A", Mode: "split"}}
		c := testController(t, p)
		c.provider = delayedVPN{p}
		if err := c.save(c.Snapshot().Config, true); err != nil {
			t.Fatal(err)
		}
		if c.Action(t.Context(), "disconnect", nil) == nil {
			t.Fatal("reported disconnected before confirmation")
		}
		if c.Action(t.Context(), "connect", api.Node{Name: "B", ID: 2, Mode: "split"}) == nil {
			t.Fatal("switched despite pending disconnect")
		}
		c.refresh(t.Context())
		if c.Snapshot().DesiredConnected || p.connects != 0 {
			t.Fatal("old node resumed")
		}
	})
}
