//go:build linux

package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"feilian-proxy/internal/agent"
	"feilian-proxy/internal/agent/proxy"
	"feilian-proxy/internal/api"
	"feilian-proxy/internal/corplink"
)

const dir = "/opt/apps/com.volcengine.feilian/files"

func main() {
	ready := flag.Bool("ready", false, "check agent and local service readiness")
	flag.Parse()
	if err := run(*ready); err != nil {
		log.Fatal(err)
	}
}

func run(ready bool) error {
	token, err := os.ReadFile("/run/feilian-proxy.token")
	if err != nil || len(token) != 64 {
		return errors.New("管理令牌未配置")
	}
	if ready {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var status api.Status
		if err := api.NewClient(9090, string(token)).Call(ctx, "GET", "/health", nil, &status); err != nil {
			return err
		}
		if status.Service != "running" {
			return errors.New("飞连服务尚未就绪")
		}
		return nil
	}
	p, err := corplink.New(dir, "3.3.24", "10013")
	if err != nil {
		return err
	}
	defer p.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	controller, err := agent.New(ctx, p, "/var/lib/feilian-proxy/config.json")
	if err != nil {
		return err
	}
	socks, err := net.Listen("tcp4", ":1080")
	if err != nil {
		return err
	}
	defer socks.Close()
	web, err := net.Listen("tcp4", ":8080")
	if err != nil {
		return err
	}
	defer web.Close()
	admin, err := net.Listen("tcp4", ":9090")
	if err != nil {
		return err
	}
	defer admin.Close()
	log.Printf("[agent] 管理与代理服务已启动，版本 %s", api.Version)
	srv := http.Server{Handler: agent.Handler(controller, string(token)), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10}
	done := make(chan struct{})
	go func() { defer close(done); controller.Supervise(ctx, filepath.Join(dir, "corplink-service")) }()
	go controller.Run(ctx)
	errs := make(chan error, 2)
	go func() { errs <- proxy.Serve(ctx, socks, web, controller.Dial) }()
	go func() { errs <- srv.Serve(admin) }()
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	cancel()
	srv.Close()
	<-done
	return err
}
