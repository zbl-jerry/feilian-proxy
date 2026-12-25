package agent

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"feilian-proxy/internal/api"
)

func TestDisconnectSurvivesSaveFailure(t *testing.T) {
	for _, action := range []string{"disconnect", "logout"} {
		t.Run(action, func(t *testing.T) {
			p := &simulatedVPN{vpn: api.VPN{Status: "connected"}}
			c := testController(t, p)
			if err := c.save(c.Snapshot().Config, true); err != nil {
				t.Fatal(err)
			}
			conn, peer := net.Pipe()
			defer peer.Close()
			if _, err := c.dialFlow(func(string) (net.Conn, error) { return conn, nil }); err != nil {
				t.Fatal(err)
			}
			c.file = filepath.Join(t.TempDir(), "missing", "config.json")
			err := c.Action(t.Context(), action, nil)
			if err == nil || !strings.Contains(err.Error(), "重启") {
				t.Fatal("missing persistence warning", err)
			}
			if s := c.Snapshot(); s.DesiredConnected || s.Connections != 0 || p.disconnects != 1 || s.VPN.Status != "disconnected" {
				t.Fatal(s, p.disconnects)
			}
			assertPeerClosed(t, peer)
			if action == "logout" && c.Snapshot().Login != "logged_out" {
				t.Fatal("logout was skipped")
			}
		})
	}
}

func TestConfigCannotSwitchNode(t *testing.T) {
	p := &simulatedVPN{vpn: api.VPN{Status: "connected", Node: "A", Mode: "split"}}
	c := testController(t, p)
	cfg := c.Snapshot().Config
	cfg.Node = api.Node{ID: 1, Name: "A", Mode: "split"}
	if err := c.save(cfg, true); err != nil {
		t.Fatal(err)
	}
	stale := cfg
	stale.Node = api.Node{ID: 2, Name: "B", Mode: "split"}
	if err := c.Action(t.Context(), "config", stale); err == nil {
		t.Fatal("accepted node change through settings")
	}
	stale.Node = api.Node{}
	stale.Interval = 80
	if err := c.Action(t.Context(), "config", stale); err != nil {
		t.Fatal(err)
	}
	reloaded, err := New(t.Context(), p, c.file)
	if err != nil {
		t.Fatal(err)
	}
	for _, ctl := range []*Controller{c, reloaded} {
		if s := ctl.Snapshot(); s.Config.Node != cfg.Node || s.Config.Interval != 80 || !s.DesiredConnected {
			t.Fatal(s)
		}
	}
}

func TestLoginResetsPreviousScope(t *testing.T) {
	p := &simulatedVPN{scan: make(chan struct{})}
	c := testController(t, p)
	cfg := c.Snapshot().Config
	cfg.Node = api.Node{ID: 42, Name: "Previous", Mode: "full"}
	cfg.CheckURL = "https://previous.invalid/"
	cfg.Interval = 90
	if err := c.save(cfg, true); err != nil {
		t.Fatal(err)
	}
	if err := c.Action(t.Context(), "login", "demo"); err != nil {
		t.Fatal(err)
	}
	close(p.scan)
	<-c.loginDone
	c.refresh(t.Context())
	disk, err := New(t.Context(), p, c.file)
	if err != nil {
		t.Fatal(err)
	}
	for _, ctl := range []*Controller{c, disk} {
		st := ctl.Snapshot()
		if st.DesiredConnected || p.connects != 0 || st.Config.Node.ID != -1 || st.Config.CheckURL != "" || st.Config.Interval != 90 {
			t.Fatal("old scope survived login", st)
		}
	}
}

func TestConnectImmediatelyAfterLogin(t *testing.T) {
	p := &simulatedVPN{scan: make(chan struct{})}
	c := testController(t, p)
	if err := c.Action(t.Context(), "login", "demo"); err != nil {
		t.Fatal(err)
	}
	close(p.scan)
	<-c.loginDone
	c.provider = stubbornVPN{p}
	if err := c.Action(t.Context(), "connect", c.Snapshot().Config.Node); err != nil || p.connects != 1 {
		t.Fatal("unexpected disconnect before first connect", err)
	}
}

func TestWatchdogRetriesWithoutForwarding(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &simulatedVPN{vpn: api.VPN{Status: "connected", Node: "A", Mode: "split"}}
		c := testController(t, p)
		c.provider = stubbornVPN{p}
		if err := c.save(c.Snapshot().Config, true); err != nil {
			t.Fatal(err)
		}
		c.check = func(context.Context, string) error { return errUnavailable }
		c.refresh(t.Context())
		time.Sleep(61 * time.Second)
		c.refresh(t.Context())
		if !c.Snapshot().DesiredConnected || c.retries != 1 {
			t.Fatal("recovery lost intent or backoff")
		}
		c.refresh(t.Context())
		if c.retries != 1 {
			t.Fatal("backoff ignored")
		}
		reopened, err := New(t.Context(), c.provider, c.file)
		if err != nil {
			t.Fatal(err)
		}
		reopened.refresh(t.Context())
		for _, ctl := range []*Controller{c, reopened} {
			if !ctl.Snapshot().DesiredConnected {
				t.Fatal("lost recovery intent")
			}
			if _, err := ctl.dialFlow(func(string) (net.Conn, error) { t.Fatal("allowed forwarding during failed recovery"); return nil, nil }); !errors.Is(err, errUnavailable) {
				t.Fatal(err)
			}
		}
		time.Sleep(6 * time.Second)
		c.provider = p
		c.refresh(t.Context())
		if p.disconnects != 1 || p.connects != 1 {
			t.Fatal("recovery did not retry", p)
		}
		p.vpn.Status = "connected"
		c.check = func(context.Context, string) error { return nil }
		c.refresh(t.Context())
		if c.Snapshot().Health != "healthy" {
			t.Fatal("did not recover")
		}
	})
}

func TestStopInterruptsSlowProbe(t *testing.T) {
	p := &simulatedVPN{vpn: api.VPN{Status: "connected"}}
	c := testController(t, p)
	if err := c.save(c.Snapshot().Config, true); err != nil {
		t.Fatal(err)
	}
	started, done := make(chan struct{}), make(chan struct{})
	c.check = func(ctx context.Context, _ string) error { close(started); <-ctx.Done(); return ctx.Err() }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { defer close(done); c.refresh(ctx) }()
	<-started
	stopped := make(chan error, 1)
	go func() { stopped <- c.Action(t.Context(), "disconnect", nil) }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		cancel()
		<-done
		<-stopped
		t.Fatal("probe blocked disconnect")
	}
	<-done
	if c.Snapshot().DesiredConnected || p.disconnects != 1 || p.connects != 0 {
		t.Fatal("stale probe resumed connection")
	}
}

func TestLoginOverwritesFailedLogoutOnDisk(t *testing.T) {
	p := &simulatedVPN{vpn: api.VPN{Status: "connected"}, scan: make(chan struct{})}
	c := testController(t, p)
	old := c.Snapshot().Config
	old.Node = api.Node{ID: 8, Name: "Previous", Mode: "full"}
	old.CheckURL = "https://previous.invalid/"
	if err := c.save(old, true); err != nil {
		t.Fatal(err)
	}
	file := c.file
	c.file = filepath.Join(t.TempDir(), "missing", "cfg.json")
	if err := c.Action(t.Context(), "logout", nil); err == nil {
		t.Fatal("expected save failure")
	}
	c.file = file
	if err := c.Action(t.Context(), "login", "demo"); err != nil {
		t.Fatal(err)
	}
	close(p.scan)
	<-c.loginDone
	reloaded, err := New(t.Context(), p, file)
	if err != nil {
		t.Fatal(err)
	}
	if s := reloaded.Snapshot(); s.DesiredConnected || s.Config.CheckURL != "" || s.Config.Node.ID != -1 {
		t.Fatal("stale disk target reactivated")
	}
}
