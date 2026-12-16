//go:build darwin

package main

import (
	"context"
	"testing"

	"feilian-proxy/internal/api"
	"feilian-proxy/internal/desktop"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestNavigation(t *testing.T) {
	a := newApp(context.Background())
	a.update(desktop.Snapshot{Container: "missing", Ports: desktop.Ports{SOCKS: 1080, HTTP: 8080, Admin: 9090}})
	view := ui.NewTester(a.view, 820, 635)
	for _, step := range []struct{ click, want string }{
		{"检查运行环境", "导入 .deb 并安装"},
		{"代理设置", "保存设置"},
		{"日志与诊断", "运行日志"},
		{"登录与节点", "扫码登录"},
		{"概览", "本地代理"},
	} {
		if err := view.Click(step.click); err != nil {
			t.Fatalf("%v: %q", err, view.Texts())
		}
		if !view.HasText(step.want) {
			t.Fatalf("want %q after %q, got %q", step.want, step.click, view.Texts())
		}
	}
}

func TestStatusChanges(t *testing.T) {
	a := newApp(context.Background())
	a.page.Set("登录与节点")
	d := desktop.Snapshot{Container: "running", Status: api.Status{Login: "waiting"}, QR: trayIcon()}
	a.update(d)
	view := ui.NewTester(a.view, 820, 635)
	if !view.HasText("取消登录") {
		t.Fatal(view.Texts())
	}
	d.Status.Login = "logged_in"
	d.Status.VPN.Status = "connected"
	d.Status.DesiredConnected = true
	d.Status.Health = "unhealthy"
	d.Nodes = []api.Node{{Mode: "split", Name: "测试节点", Delay: 20}}
	d.Status.Config.Node = d.Nodes[0]
	a.update(d)
	view.Frame()
	if !view.HasText("连接异常") || !view.HasText("测试节点") {
		t.Fatal(view.Texts())
	}
	if err := view.Click("连接节点"); err != nil {
		t.Fatal(err)
	}
	if a.notice.Peek() != "演示模式，不会执行实际操作" {
		t.Fatal(a.notice.Peek())
	}
}

func TestLogFilter(t *testing.T) {
	if got := filterLogs([]string{"Service available", "agent stopped", "SERVICE stopped"}, " service "); got != "Service available\nSERVICE stopped" {
		t.Fatal(got)
	}
}

func TestHealthAndTraffic(t *testing.T) {
	a := newApp(context.Background())
	d := desktop.Snapshot{Container: "running", Status: api.Status{DesiredConnected: true, VPN: api.VPN{Status: "connected", Node: "演示节点"}, Login: "logged_in", Health: "healthy", BytesIn: 3 << 20, BytesOut: 1 << 20, LatencyMS: 15}, Ports: desktop.Ports{SOCKS: 1080, HTTP: 8080}}
	a.update(d)
	view := ui.NewTester(a.view, 820, 635)
	if !view.HasText("上行 1.0 MiB      下行 3.0 MiB") || !view.HasText("隧道接口可用，未配置内网地址探测") {
		t.Fatal(view.Texts())
	}
	d.Status.Config.CheckURL = "https://example.test"
	a.update(d)
	view.Frame()
	if !view.HasText("正常  ·  15 ms") {
		t.Fatal(view.Texts())
	}
}

func TestQuitDuringOperation(t *testing.T) {
	a := newApp(t.Context())
	for _, busy := range []bool{true, false} {
		a.busy.Set(busy)
		event := &mygo.QuitEvent{}
		a.beforeQuit(event)
		if event.DefaultPrevented() != busy {
			t.Fatal("quit guard out of sync with pending action")
		}
	}
}

func TestConnectedButPaused(t *testing.T) {
	d := &desktop.Snapshot{Container: "running", Status: api.Status{Login: "logged_in", VPN: api.VPN{Status: "connected"}}}
	if got := headline(d); got != "代理已暂停" {
		t.Fatal(got)
	}
}

func TestImageActions(t *testing.T) {
	a := newApp(t.Context())
	a.page.Set("容器管理")
	d := desktop.Snapshot{Container: "missing", Image: "proxy:local", Ports: desktop.Ports{SOCKS: 1080, HTTP: 8080, Admin: 9090}}
	a.update(d)
	view := ui.NewTester(a.view, 820, 635)
	for _, label := range []string{"Docker 镜像", "保存镜像", "拉取镜像（可选）", "使用镜像安装", "导入 .deb 并安装"} {
		if !view.HasText(label) {
			t.Fatalf("missing %s: %q", label, view.Texts())
		}
	}
	d.Container = "running"
	a.update(d)
	view.Frame()
	if !view.HasText("拉取镜像（可选）") || !view.HasText("使用镜像重建") || view.HasText("使用镜像安装") {
		t.Fatal(view.Texts())
	}
}
