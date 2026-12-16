package agent

import (
	"context"
	"os/exec"
	"syscall"
	"time"

	"feilian-proxy/internal/api"
)

// The vendor can print secrets on either stream. Only expose lifecycle events.
func (c *Controller) Supervise(ctx context.Context, executable string) {
	for attempt := 0; ctx.Err() == nil; attempt++ {
		start := time.Now()
		cmd := exec.Command(executable)
		if cmd.Start() == nil {
			done := make(chan struct{})
			go func() { _ = cmd.Wait(); close(done) }()
			select {
			case <-done:
			case <-ctx.Done():
			case <-c.restart:
				attempt = 0
			}
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				<-done
			}
		}
		if ctx.Err() != nil {
			return
		}
		c.update("[service] 服务已退出，等待重启", func(s *api.Status) {
			s.Restarts++
			s.Service = "stopped"
			s.Health = "unknown"
			s.VPN.Status = "disconnected"
		})
		c.flows.closeAll()
		if time.Since(start) > time.Minute {
			attempt = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-c.restart:
		case <-time.After(time.Second << min(attempt, 5)):
		}
	}
}
