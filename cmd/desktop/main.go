//go:build darwin

package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"log"
	"time"

	"feilian-proxy/internal/api"
	"feilian-proxy/internal/desktop"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type application struct {
	ctx                      context.Context
	backend                  *desktop.Backend
	updater                  *desktop.Updater
	win                      *mygo.Window
	tray                     *mygo.Tray
	refresh                  chan struct{}
	snapshot                 *ui.Signal[*desktop.Snapshot]
	updateInfo               *ui.Signal[updateState]
	notice, problem          *ui.Signal[string]
	company, domain          *ui.Signal[string]
	page, mode, node, filter *ui.Signal[string]
	busy                     *ui.Signal[bool]
	vpnRefreshAfter          time.Time
}

func newApp(ctx context.Context) *application {
	updater := desktop.NewUpdater()
	return &application{
		ctx:     ctx,
		updater: updater,
		refresh: make(chan struct{}, 1),
		snapshot: ui.NewSignal(&desktop.Snapshot{}),
		updateInfo: ui.NewSignal(updateState{
			Status:         "idle",
			CurrentVersion: api.Version,
			CanSelfInstall: updater.CanSelfInstall(),
		}),
		notice: ui.NewSignal(""), problem: ui.NewSignal(""),
		company: ui.NewSignal(""), domain: ui.NewSignal(""),
		page: ui.NewSignal("概览"), mode: ui.NewSignal("split"),
		node: ui.NewSignal(""), filter: ui.NewSignal(""), busy: ui.NewSignal(false),
	}
}

func (a *application) request() {
	select {
	case a.refresh <- struct{}{}:
	default:
	}
}

// Coalesce bursts of SSE notifications and poll in case the agent restarts.
func (a *application) monitor() {
	go a.backend.Watch(a.ctx, a.request)
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	a.request()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-a.refresh:
		case <-tick.C:
		}
		started := time.Now()
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
		snapshot, err := a.backend.Snapshot(ctx)
		cancel()
		if a.ctx.Err() != nil {
			return
		}
		mygo.RunOnMain(func() { a.applySnapshot(started, snapshot, err) })
	}
}

func (a *application) applySnapshot(started time.Time, d desktop.Snapshot, err error) {
	// A snapshot already in flight when the command returned may still show
	// the previous connection. Don't re-enable the old action from that data.
	if !a.vpnRefreshAfter.IsZero() {
		if started.Before(a.vpnRefreshAfter) {
			return
		}
		a.vpnRefreshAfter = time.Time{}
		a.busy.Set(false)
		a.notice.Set("")
	}
	a.update(d)
	if err != nil {
		a.problem.Set(err.Error())
	} else {
		a.problem.Set("")
	}
}

func (a *application) update(d desktop.Snapshot) {
	// A different organization can reuse the same numeric node IDs.
	if d.Status.Login == "logged_out" || d.Status.Login == "starting" || d.Status.Login == "waiting" {
		a.node.Set("")
		a.mode.Set("split")
	} else if d.Status.Login == "logged_in" && a.node.Peek() == "" && d.Status.Config.Node.Name != "" {
		a.node.Set(nodeKey(d.Status.Config.Node))
		if d.Status.Config.Node.Mode != "" {
			a.mode.Set(d.Status.Config.Node.Mode)
		}
	}
	a.snapshot.Set(&d)
	if a.tray != nil {
		title := headline(&d)
		a.tray.SetToolTip("Feilian Proxy · " + title)
		a.tray.SetTitle(title)
	}
}

func (a *application) do(action string, payload any) {
	if a.backend == nil {
		a.notice.Set("演示模式，不会执行实际操作")
		return
	}
	if a.busy.Peek() {
		return
	}
	a.busy.Set(true)
	switch action {
	case "pull":
		a.notice.Set("正在拉取 Linux arm64 镜像…")
	case "connect", "reconnect":
		a.notice.Set("正在连接…")
	case "disconnect":
		a.notice.Set("正在断开…")
	default:
		a.notice.Set("正在处理…")
	}
	go func() {
		timeout := 45 * time.Second
		if action == "install" || action == "upgrade" || action == "pull" {
			timeout = 30 * time.Minute
		}
		ctx, cancel := context.WithTimeout(a.ctx, timeout)
		defer cancel()
		err := a.backend.Do(ctx, action, payload)
		if a.ctx.Err() != nil {
			return
		}
		mygo.RunOnMain(func() {
			defer a.request()
			if err == nil && (action == "connect" || action == "reconnect" || action == "disconnect") {
				a.vpnRefreshAfter = time.Now()
				return
			}
			a.busy.Set(false)
			if err != nil {
				a.notice.Set(err.Error())
			} else if action == "pull" {
				a.notice.Set("镜像已拉取，可使用镜像安装或重建容器")
			} else {
				a.notice.Set("")
			}
		})
	}()
}

func (a *application) checkUpdates(silent bool) {
	if a.updater == nil {
		return
	}
	cur := a.updateInfo.Peek()
	if cur.inProgress() {
		return
	}
	if !silent {
		a.updateInfo.Set(updateState{
			Status:         "checking",
			CurrentVersion: cur.CurrentVersion,
			Release:        cur.Release,
			CanSelfInstall: cur.CanSelfInstall,
			Message:        "正在从 GitHub Releases 检查新版本…",
			CheckedAt:      cur.CheckedAt,
		})
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
		defer cancel()
		rel, newer, err := a.updater.Check(ctx)
		if a.ctx.Err() != nil {
			return
		}
		mygo.RunOnMain(func() {
			now := time.Now()
			if err != nil {
				if silent {
					return
				}
				a.updateInfo.Set(updateState{
					Status:         "error",
					CurrentVersion: a.updater.CurrentVersion,
					CanSelfInstall: a.updater.CanSelfInstall(),
					Message:        err.Error(),
					CheckedAt:      now,
				})
				return
			}
			if newer {
				a.updateInfo.Set(updateState{
					Status:         "available",
					CurrentVersion: a.updater.CurrentVersion,
					Release:        rel,
					CanSelfInstall: a.updater.CanSelfInstall(),
					Message:        fmt.Sprintf("发现新版本 v%s", rel.Version),
					CheckedAt:      now,
				})
				return
			}
			a.updateInfo.Set(updateState{
				Status:         "up_to_date",
				CurrentVersion: a.updater.CurrentVersion,
				Release:        rel,
				CanSelfInstall: a.updater.CanSelfInstall(),
				Message:        "当前已是最新版本",
				CheckedAt:      now,
			})
		})
	}()
}

func (a *application) installUpdate() {
	if a.backend == nil {
		a.notice.Set("演示模式，不会执行软件更新")
		return
	}
	cur := a.updateInfo.Peek()
	if cur.inProgress() || cur.Release == nil {
		return
	}
	if !a.confirm("下载并安装 v"+cur.Release.Version+"？", "更新过程会校验 SHA-256 并自动重启桌面端。运行中的 Docker 容器与 VPN 隧道不会中断。") {
		return
	}
	rel := cur.Release
	a.updateInfo.Set(updateState{
		Status:         "downloading",
		CurrentVersion: cur.CurrentVersion,
		Release:        rel,
		Progress:       0,
		CanSelfInstall: cur.CanSelfInstall,
		Message:        "正在下载更新包…",
		CheckedAt:      cur.CheckedAt,
	})
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Minute)
		defer cancel()
		err := a.updater.Install(ctx, rel, func(p desktop.UpdateProgress) {
			if a.ctx.Err() != nil {
				return
			}
			mygo.RunOnMain(func() {
				msg := "正在下载更新包…"
				switch p.Stage {
				case "downloading":
					if p.Total > 0 {
						msg = fmt.Sprintf("正在下载更新包… %s / %s", formatBytes(p.Downloaded), formatBytes(p.Total))
					} else if p.Downloaded > 0 {
						msg = fmt.Sprintf("正在下载更新包… %s", formatBytes(p.Downloaded))
					}
				case "verifying":
					msg = "正在校验 SHA-256 完整性…"
				case "extracting":
					msg = "正在解压并验证应用签名结构…"
				case "installing":
					msg = "正在替换应用文件…"
				}
				a.updateInfo.Set(updateState{
					Status:         p.Stage,
					CurrentVersion: a.updater.CurrentVersion,
					Release:        rel,
					Progress:       p.Fraction,
					Downloaded:     p.Downloaded,
					Total:          p.Total,
					CanSelfInstall: a.updater.CanSelfInstall(),
					Message:        msg,
					CheckedAt:      cur.CheckedAt,
				})
			})
		})
		if a.ctx.Err() != nil {
			return
		}
		mygo.RunOnMain(func() {
			if err != nil {
				a.updateInfo.Set(updateState{
					Status:         "error",
					CurrentVersion: a.updater.CurrentVersion,
					Release:        rel,
					CanSelfInstall: a.updater.CanSelfInstall(),
					Message:        err.Error(),
					CheckedAt:      time.Now(),
				})
				a.notice.Set(err.Error())
				return
			}
			a.updateInfo.Set(updateState{
				Status:         "ready",
				CurrentVersion: a.updater.CurrentVersion,
				Release:        rel,
				Progress:       1,
				CanSelfInstall: a.updater.CanSelfInstall(),
				Message:        fmt.Sprintf("已安装 v%s，正在重新启动…", rel.Version),
				CheckedAt:      time.Now(),
			})
			if err := a.updater.ScheduleRelaunch(); err != nil {
				a.notice.Set("更新已完成，请手动重新打开应用")
				return
			}
			time.AfterFunc(400*time.Millisecond, func() { mygo.RunOnMain(mygo.App.Quit) })
		})
	}()
}

//go:embed assets/tray.png
var trayIcon []byte

//go:embed assets/sidebar.png
var sidebarIcon []byte

func (a *application) beforeQuit(event *mygo.QuitEvent) {
	if !event.SessionEnding && (a.busy.Peek() || a.updateInfo.Peek().inProgress()) {
		event.PreventDefault()
		a.notice.Set("操作或更新正在进行，请完成后再退出")
	}
}

func (a *application) ready(cancel context.CancelFunc) {
	show := func() { a.win.Show(); a.win.Focus() }
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "打开 Feilian Proxy", Click: func(*mygo.MenuItem, *mygo.Window) { show() }},
		{Label: "重新连接", Click: func(*mygo.MenuItem, *mygo.Window) { show(); a.do("reconnect", nil) }},
		{Label: "断开 VPN", Click: func(*mygo.MenuItem, *mygo.Window) { show(); a.do("disconnect", nil) }},
		mygo.Separator(),
		{Label: "检查更新…", Click: func(*mygo.MenuItem, *mygo.Window) {
			a.page.Set("关于与更新")
			show()
			a.checkUpdates(false)
		}},
		mygo.Separator(),
		{Label: "退出 · 保留容器运行", Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }},
	})
	tray, err := mygo.NewTray(mygo.TrayOptions{Icon: trayIcon, IconIsTemplate: true, Menu: menu})
	if err != nil {
		log.Fatal(err)
	}
	a.tray = tray
	a.win = mygo.NewWindow(mygo.WindowOptions{
		Title: "Feilian Proxy", Width: 900, Height: 660, MinWidth: 800, MinHeight: 560,
		StateKey: "main-window",
		Hidden:   a.backend != nil && mygo.App.WasOpenedAtLogin(), Content: ui.View(a.view),
	})
	quitting := false
	mygo.App.OnBeforeQuit(func(event *mygo.QuitEvent) {
		a.beforeQuit(event)
		quitting = !event.DefaultPrevented()
		if !quitting {
			show()
		}
	})
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) { cancel(); tray.Destroy() })
	mygo.App.OnSecondInstance(func([]string, string) { show() })
	a.win.OnClose(func(e *mygo.CloseEvent) {
		if !quitting {
			e.PreventDefault()
			a.win.Hide()
		}
	})
	if a.backend != nil {
		go a.monitor()
		time.AfterFunc(2*time.Second, func() {
			if a.ctx.Err() == nil {
				mygo.RunOnMain(func() { a.checkUpdates(true) })
			}
		})
		return
	}
	nodes := []api.Node{
		{ID: -1, Name: "AUTO", Mode: "split", Delay: 14},
		{ID: 101, Name: "北京办公网", Mode: "split", Delay: 18},
		{ID: 102, Name: "上海研发中心", Mode: "split", Delay: 36},
		{ID: 201, Name: "北京全局出口", Mode: "full", Delay: 22},
	}
	a.update(desktop.Snapshot{
		DockerEndpoint: "unix:///Users/demo/.orbstack/run/docker.sock",
		Container:      "running",
		Image:          desktop.DefaultImage,
		Ports:          desktop.Ports{SOCKS: 1080, HTTP: 8080, Admin: 9090},
		Nodes:          nodes,
		Logs: []string{
			"18:10:02 [agent] 服务已就绪，监听 127.0.0.1:1080 (SOCKS5) / 127.0.0.1:8080 (HTTP)",
			"18:10:05 [vpn] 已连接至 北京办公网（智能分流）",
			"18:11:05 [health] 隧道接口检测正常，延时 18 ms",
		},
		Status: api.Status{
			DesiredConnected: true,
			Login:            "logged_in",
			Health:           "healthy",
			Service:          "running",
			Version:          api.Version,
			VPN:              api.VPN{Status: "connected", Node: "北京办公网", Mode: "split", UpSpeed: "2.4 KB/s", DownSpeed: "58.2 KB/s"},
			Config:           api.Config{Node: nodes[0], Watchdog: true, Interval: 60},
			LatencyMS:        18,
			Connections:      4,
			BytesOut:         12 << 20,
			BytesIn:          86 << 20,
		},
	})
	a.notice.Set("演示模式 · 未连接真实容器")
}

func main() {
	demo := flag.Bool("demo", false, "展示示例状态，不访问容器")
	smoke := flag.Bool("smoke", false, "临时显示演示窗口，两秒后自动退出")
	flag.Parse()
	if *smoke {
		*demo = true
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := newApp(ctx)
	if !*demo {
		a.backend = desktop.New()
	}
	mygo.App.SetName("Feilian Proxy")
	mygo.App.SetVersion(api.Version)
	if !*demo && !mygo.App.RequestSingleInstanceLock() {
		return
	}
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	mygo.App.WhenReady(func() {
		a.ready(cancel)
		if *smoke {
			time.AfterFunc(2*time.Second, func() { mygo.RunOnMain(mygo.App.Quit) })
		}
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
