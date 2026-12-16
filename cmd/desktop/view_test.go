//go:build darwin

package main

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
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
	view := ui.NewTester(a.view, 900, 660)
	if !view.HasText("累计 ↑ 1.0 MiB  ↓ 3.0 MiB") || !view.HasText("隧道接口可用，未配置内网探测") {
		t.Fatal(view.Texts())
	}
	d.Status.Config.CheckURL = "https://example.test"
	a.update(d)
	view.Frame()
	if !view.HasText("正常 · 15 ms") {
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
	view := ui.NewTester(a.view, 900, 660)
	if err := view.Click("复制 Clash 配置"); err != nil {
		t.Fatal(err)
	}
	if a.notice.Peek() != "请只填写域名后缀，例如 example.com，不要包含通配符、协议或路径" {
		t.Fatal(a.notice.Peek())
	}
}

func TestOverviewStateConsistency(t *testing.T) {
	a := newApp(t.Context())
	// Disconnected logged-in state should not show "断开 VPN" or "转发中"
	d := desktop.Snapshot{
		Container: "running",
		Ports:     desktop.Ports{SOCKS: 1080, HTTP: 8080, Admin: 9090},
		Status: api.Status{
			Login: "logged_in",
			VPN:   api.VPN{Status: "disconnected"},
		},
	}
	a.update(d)
	view := ui.NewTester(a.view, 900, 660)
	if view.HasText("断开 VPN") || view.HasText("转发中") || !view.HasText("未转发") {
		t.Fatalf("unexpected disconnected overview: %q", view.Texts())
	}

	// Connected and healthy should show "转发中" and "断开 VPN"
	d.Status.DesiredConnected = true
	d.Status.Health = "healthy"
	d.Status.VPN = api.VPN{Status: "connected", Node: "北京办公网", Mode: "split"}
	a.update(d)
	view.Frame()
	if !view.HasText("转发中") || !view.HasText("断开 VPN") || !view.HasText("北京办公网 · 智能分流") {
		t.Fatalf("unexpected connected overview: %q", view.Texts())
	}

	// Paused (connected in daemon, DesiredConnected=false) should show "代理已暂停" and "已暂停" without "断开 VPN"
	d.Status.DesiredConnected = false
	a.update(d)
	view.Frame()
	if !view.HasText("代理已暂停") || !view.HasText("已暂停") || view.HasText("断开 VPN") {
		t.Fatalf("unexpected paused overview: %q", view.Texts())
	}
}

func TestSoftwareUpdateViewAndQuitGuard(t *testing.T) {
	a := newApp(t.Context())
	a.page.Set("关于与更新")
	a.updateInfo.Set(updateState{
		Status:         "available",
		CurrentVersion: "0.1.2",
		CanSelfInstall: true,
		Message:        "发现新版本 v0.2.0",
		Release: &desktop.ReleaseInfo{
			Version:   "0.2.0",
			Name:      "v0.2.0 全新界面与自更新",
			Notes:     "- 全面重构界面\n- 支持软件自更新",
			AssetName: "Feilian-Proxy-arm64.dmg",
			AssetSize: 12 << 20,
		},
	})
	view := ui.NewTester(a.view, 900, 660)
	for _, want := range []string{"新版本", "下载并安装 v0.2.0", "v0.2.0 全新界面与自更新", "安全更新机制"} {
		if !view.HasText(want) {
			t.Fatalf("missing %q in update view: %q", want, view.Texts())
		}
	}

	// Quit guard must block during active update download
	a.updateInfo.Set(updateState{Status: "downloading", Progress: 0.4})
	ev := &mygo.QuitEvent{}
	a.beforeQuit(ev)
	if !ev.DefaultPrevented() {
		t.Fatal("expected quit to be prevented during update download")
	}
}

func TestRenderPreview(t *testing.T) {
	outDir := os.Getenv("RENDER_PREVIEW_DIR")
	if outDir == "" {
		t.Skip("set RENDER_PREVIEW_DIR to export UI preview screenshots")
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		t.Fatal(err)
	}
	save := func(name string, a *application) {
		t.Helper()
		img := ui.Render(a.view, 900, 660, 2)
		f, err := os.Create(filepath.Join(outDir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}

	nodes := []api.Node{
		{ID: -1, Name: "AUTO", Mode: "split", Delay: 14},
		{ID: 101, Name: "北京办公网", Mode: "split", Delay: 18},
		{ID: 102, Name: "上海研发中心", Mode: "split", Delay: 36},
		{ID: 201, Name: "北京全局出口", Mode: "full", Delay: 22},
	}
	connected := desktop.Snapshot{
		DockerEndpoint: "unix:///Users/jerry/.orbstack/run/docker.sock",
		Container:      "running",
		Image:          desktop.DefaultImage,
		Ports:          desktop.Ports{SOCKS: 1080, HTTP: 8080, Admin: 9090},
		Nodes:          nodes,
		Diagnostics:    []string{"[OK] 容器运行正常 (Agent v0.1.2)", "[OK] 隧道接口 utun0 已就绪", "[OK] SOCKS5 127.0.0.1:1080 监听正常"},
		Logs:           []string{"18:10:02 [agent] 服务已就绪", "18:10:05 [vpn] 已连接至 北京办公网（智能分流）", "18:11:05 [health] 隧道检测正常，延时 18 ms"},
		Status: api.Status{
			DesiredConnected: true, Login: "logged_in", Health: "healthy", Service: "running", Version: api.Version,
			VPN:         api.VPN{Status: "connected", Node: "北京办公网", Mode: "split", UpSpeed: "2.4 KB/s", DownSpeed: "58.2 KB/s"},
			Config:      api.Config{Node: nodes[0], Watchdog: true, Interval: 60},
			LatencyMS:   18,
			Connections: 4,
			BytesOut:    12 << 20,
			BytesIn:     86 << 20,
		},
	}

	for _, tc := range []struct {
		file string
		page string
		snap desktop.Snapshot
		upd  *updateState
	}{
		{"01-overview-connected", "概览", connected, nil},
		{"02-overview-setup", "概览", desktop.Snapshot{Container: "missing", Image: desktop.DefaultImage, Ports: desktop.Ports{SOCKS: 1080, HTTP: 8080, Admin: 9090}}, nil},
		{"03-nodes", "登录与节点", connected, nil},
		{"04-settings", "代理设置", connected, nil},
		{"05-container", "容器管理", connected, nil},
		{"06-update", "关于与更新", connected, &updateState{
			Status: "available", CurrentVersion: "0.1.2", CanSelfInstall: true,
			Message: "发现新版本 v0.2.0",
			Release: &desktop.ReleaseInfo{
				Version: "0.2.0", Name: "v0.2.0 全新桌面界面与软件自更新",
				Notes:     "- 全面重构界面视觉与信息架构\n- 统一连接与代理转发状态，消除歧义\n- 新增 GitHub Releases 校验自更新能力",
				AssetName: "Feilian-Proxy-arm64.dmg", AssetSize: 12 << 20,
			},
		}},
	} {
		a := newApp(t.Context())
		a.page.Set(tc.page)
		a.domain.Set("intranet.example.com")
		a.update(tc.snap)
		if tc.upd != nil {
			a.updateInfo.Set(*tc.upd)
		}
		save(tc.file, a)
	}
}
