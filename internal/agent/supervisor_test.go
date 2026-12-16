package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSupervisorRestartAndStop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := testController(t, &simulatedVPN{})
	path := filepath.Join(t.TempDir(), "service")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho 'private daemon output'\nexec /bin/sleep 20\n"), 0700); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	next := c.Changed()
	go func() { defer close(done); c.Supervise(ctx, path) }()
	if err := c.Action(ctx, "restart", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-next:
	case <-time.After(6 * time.Second):
		t.Fatal("service did not exit")
	}
	if c.Snapshot().Restarts != 1 {
		t.Fatal("restart not counted")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(6 * time.Second):
		t.Fatal("service did not stop")
	}
}

func TestClosedTunnel(t *testing.T) {
	c := testController(t, &simulatedVPN{})
	if _, err := c.Dial(t.Context(), "tcp", "127.0.0.1:31055"); err != errUnavailable {
		t.Fatal(err)
	}
	if _, err := tunnelDialer.DialContext(t.Context(), "tcp", "127.0.0.1:0"); err == nil {
		t.Fatal("loopback should be denied")
	}
	if err := os.WriteFile(c.file, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(t.Context(), c.provider, c.file); err == nil {
		t.Fatal("read corrupt config")
	}
}
