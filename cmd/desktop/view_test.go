//go:build darwin

package main

import (
	"context"
	"testing"
	"time"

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
	d := desktop.Snapshot{Container: "running", Status: api.Status{Login: "waiting"}, QR: trayIcon}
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
	if err := view.Click("重新连接"); err != nil {
		t.Fatal(err)
	}
	if a.notice.Peek() != "演示模式，不会执行实际操作" {
		t.Fatal(a.notice.Peek())
	}
}

func TestNodePageTracksActiveTunnel(t *testing.T) {
	a := newApp(t.Context())
	a.page.Set("登录与节点")
	auto := api.Node{ID: -1, Name: "AUTO", Mode: "split", Delay: 15}
	manual := api.Node{ID: 2, Name: "备用节点", Mode: "split"}
	d := desktop.Snapshot{
		Container: "running", Nodes: []api.Node{auto, manual},
		Status: api.Status{Login: "logged_in", Config: api.Config{Node: auto}, VPN: api.VPN{Status: "disconnected"}},
	}
	a.update(d)
	view := ui.NewTester(a.view, 765, 550)
	show := func(want, absent string) {
		t.Helper()
		a.update(d)
		view.Frame()
		if !view.HasText(want) || view.HasText(absent) {
			t.Fatalf("want %q without %q, got %q", want, absent, view.Texts())
		}
	}
	show("连接节点", "断开 VPN")
	d.Status.DesiredConnected = true
	d.Status.VPN = api.VPN{Status: "connecting", Node: "AUTO", Mode: "split"}
	show("正在连接…", "连接节点")
	d.Status.VPN = api.VPN{Status: "connected", Node: "实际节点", Mode: "split"}
	d.Nodes[0].Delay++
	show("当前节点 · 实际节点", "连接节点")
	show("断开 VPN", "切换节点")
	if !view.HasText("已连接 · 智能分流") || a.node.Peek() != nodeKey(auto) {
		t.Fatal(view.Texts())
	}
	a.node.Set(nodeKey(manual))
	show("切换节点", "连接节点")
	if !view.HasText("当前节点 · 实际节点") {
		t.Fatal("changing the selection changed the reported endpoint")
	}
	d.Status.Config.Node = manual
	d.Status.VPN.Node = manual.Name
	show("当前节点 · 备用节点", "切换节点")
	d.Status.VPN.Node = ""
	d.Nodes = nil
	show("当前节点未确认", "当前节点 · 备用节点")
	if err := view.Click("断开 VPN"); err != nil {
		t.Fatal(err)
	}
	if a.notice.Peek() != "演示模式，不会执行实际操作" {
		t.Fatal("disconnect control unreachable")
	}
	d.Status.VPN = api.VPN{Status: "disconnected"}
	d.Status.DesiredConnected = false
	d.Nodes = []api.Node{manual}
	show("连接节点", "断开 VPN")
}

func TestConnectWaitsForFreshStatus(t *testing.T) {
	a := newApp(t.Context())
	a.busy.Set(true)
	a.notice.Set("正在连接…")
	now := time.Now()
	a.vpnRefreshAfter = now
	d := desktop.Snapshot{Container: "running", Status: api.Status{Login: "logged_in", VPN: api.VPN{Status: "disconnected"}}}
	a.applySnapshot(now.Add(-time.Second), d, nil)
	if !a.busy.Peek() || a.notice.Peek() == "" || a.snapshot.Peek().Status.VPN.Status == "disconnected" {
		t.Fatal("stale poll re-enabled the connect button")
	}
	d.Status.VPN.Status = "connecting"
	a.applySnapshot(now.Add(time.Second), d, nil)
	if a.busy.Peek() || a.notice.Peek() != "" || headline(a.snapshot.Peek()) != "连接中" {
		t.Fatal("new status did not replace the pending command")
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

func TestSessionChangeClearsSelection(t *testing.T) {
	a := newApp(t.Context())
	d := desktop.Snapshot{Container: "running", Status: api.Status{Login: "logged_in", DesiredConnected: true, VPN: api.VPN{Status: "connected"}, Recovering: true}}
	d.Status.Config.Node = api.Node{ID: 2, Name: "old", Mode: "full"}
	d.Status.Config.Watchdog = true
	a.update(d)
	if a.mode.Peek() != "full" || headline(&d) != "恢复中" {
		t.Fatal("wrong recovery state")
	}
	d.Status.Config.Watchdog = false
	if headline(&d) != "代理已暂停" {
		t.Fatal("reported a working proxy during pause")
	}
	d.Status.Login = "waiting"
	a.update(d)
	if a.node.Peek() != "" || a.mode.Peek() != "split" {
		t.Fatal("selection carried over to new login")
	}
	d.Status.Login = "logged_in"
	d.Status.Config.Node = api.Node{ID: -1, Name: "AUTO", Mode: "split"}
	a.update(d)
	if a.node.Peek() != nodeKey(d.Status.Config.Node) {
		t.Fatal("did not restore fresh session selection")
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

func TestRestartingContainerControls(t *testing.T) {
	a := newApp(t.Context())
	a.page.Set("容器管理")
	d := desktop.Snapshot{Container: "restarting", Image: desktop.DefaultImage}
	a.update(d)
	view := ui.NewTester(a.view, 820, 635)
	if !view.HasText("容器正在重启") || !view.HasText("停止容器") || view.HasText("使用镜像重建") || view.HasText("升级安装包") {
		t.Fatal(view.Texts())
	}
	d.Container = "stopped"
	a.update(d)
	view.Frame()
	if !view.HasText("使用镜像重建") || !view.HasText("升级安装包") {
		t.Fatal(view.Texts())
	}
}

func TestDuplicateNodeSelection(t *testing.T) {
	a := newApp(t.Context())
	a.page.Set("登录与节点")
	auto := api.Node{ID: -1, Name: "AUTO", Mode: "split", Delay: 10}
	manual := api.Node{ID: 2, Name: "AUTO", Mode: "split", Delay: 22}
	full := manual
	full.Mode = "full"
	d := desktop.Snapshot{Container: "running", Nodes: []api.Node{auto, manual, full}, Status: api.Status{Login: "logged_in", DesiredConnected: true, VPN: api.VPN{Status: "connected", Node: "实际节点"}, Config: api.Config{Node: manual}}}
	a.update(d)
	view := ui.NewTester(a.view, 820, 635)
	for _, nodes := range [][]api.Node{{manual, auto, full}, {auto, manual, full}} {
		d.Nodes = nodes
		a.update(d)
		view.Frame()
		if !view.HasText("AUTO（ID 2）") || !view.HasText("延时 22 ms") || view.HasText("切换节点") {
			t.Fatal(view.Texts())
		}
	}
	a.mode.Set("full")
	view.Frame()
	if !view.HasText("请选择节点") || view.HasText("切换节点") {
		t.Fatal(view.Texts())
	}
	a.mode.Set("split")
	d.Nodes = []api.Node{auto, full}
	a.update(d)
	view.Frame()
	if !view.HasText("请选择节点") || view.HasText("切换节点") {
		t.Fatal(view.Texts())
	}
	a.node.Set(nodeKey(auto))
	view.Frame()
	if !view.HasText("延时 10 ms") || !view.HasText("切换节点") {
		t.Fatal(view.Texts())
	}
}

func TestInvalidClashDomainNotice(t *testing.T) {
	a := newApp(t.Context())
	a.page.Set("代理设置")
	a.domain.Set("*.example.com")
	view := ui.NewTester(a.view, 820, 635)
	if err := view.Click("复制 Clash 配置"); err != nil {
		t.Fatal(err)
	}
	if a.notice.Peek() != "请只填写域名后缀，例如 example.com，不要包含通配符、协议或路径" {
		t.Fatal(a.notice.Peek())
	}
}
