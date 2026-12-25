package agent

import (
	"io"
	"net"
	"testing"
	"time"
)

func readyForDial() *Controller {
	c := &Controller{}
	c.state.DesiredConnected = true
	c.state.VPN.Status = "connected"
	c.state.Login = "logged_in"
	c.state.Service = "running"
	return c
}

func assertPeerClosed(t *testing.T, peer net.Conn) {
	t.Helper()
	peer.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("expected closed peer, got %v", err)
	}
}

func TestDialFlowInvalidation(t *testing.T) {
	c := readyForDial()
	upstream, peer := net.Pipe()
	defer upstream.Close()
	defer peer.Close()
	conn, err := c.dialFlow(func(string) (net.Conn, error) {
		// The VPN has switched and is ready again by the time dial returns.
		c.flows.closeAll()
		return upstream, nil
	})
	if conn != nil || err != errUnavailable {
		t.Fatalf("stale dial returned %v, %v", conn, err)
	}
	assertPeerClosed(t, peer)
	if n, _, _ := c.flows.stats(); n != 0 {
		t.Fatal("stale dial was registered")
	}
	c.stopping = 1
	if _, err := c.dialFlow(func(string) (net.Conn, error) {
		t.Fatal("attempted dial while paused")
		return nil, nil
	}); err != errUnavailable {
		t.Fatal(err)
	}
}

func TestFlowStopClosesRelay(t *testing.T) {
	for _, late := range []bool{false, true} {
		c := readyForDial()
		upstream, remote := net.Pipe()
		client, user := net.Pipe()
		defer remote.Close()
		defer user.Close()
		conn, err := c.dialFlow(func(string) (net.Conn, error) { return upstream, nil })
		if err != nil {
			t.Fatal(err)
		}
		if late {
			c.flows.closeAll()
		}
		conn.(*flow).AttachClient(client)
		if !late {
			c.flows.closeAll()
		}
		assertPeerClosed(t, remote)
		assertPeerClosed(t, user)
		conn.Close()
	}
}

func TestFlowStatsAcrossSessionStop(t *testing.T) {
	c := readyForDial()
	c.flows.closeAll()
	upstream, remote := net.Pipe()
	defer remote.Close()
	remote.SetDeadline(time.Now().Add(time.Second))
	conn, err := c.dialFlow(func(string) (net.Conn, error) { return upstream, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	go func() {
		io.CopyN(io.Discard, remote, 3)
		io.WriteString(remote, "ok")
	}()
	if _, err := conn.Write([]byte("req")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, make([]byte, 2)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int64{1, 0} {
		if active, in, out := c.flows.stats(); active != want || in != 2 || out != 3 {
			t.Fatalf("active=%d (want %d), in=%d, out=%d", active, want, in, out)
		}
		c.flows.closeAll()
	}
}
