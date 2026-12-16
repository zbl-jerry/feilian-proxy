//go:build darwin

package main

import (
	"context"
	_ "embed"
	"flag"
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
	win                      *mygo.Window
	tray                     *mygo.Tray
	refresh                  chan struct{}
	snapshot                 *ui.Signal[*desktop.Snapshot]
	notice, problem          *ui.Signal[string]
	company, domain          *ui.Signal[string]
	page, mode, node, filter *ui.Signal[string]
	busy                     *ui.Signal[bool]
	vpnRefreshAfter          time.Time
}

func newApp(ctx context.Context) *application {
	return &application{
		ctx:      ctx,
		refresh:  make(chan struct{}, 1),
		snapshot: ui.NewSignal(&desktop.Snapshot{}),
		notice:   ui.NewSignal(""), problem: ui.NewSignal(""),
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
		a.tray.SetToolTip("Feilian Proxy · " + headline(&d))
		a.tray.SetTitle(headline(&d))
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

//go:embed assets/tray.png
var trayIcon []byte

//go:embed assets/sidebar.png
var sidebarIcon []byte

func (a *application) beforeQuit(event *mygo.QuitEvent) {
	if !event.SessionEnding && a.busy.Peek() {
		event.PreventDefault()
		a.notice.Set("操作或回滚正在进行，请完成后再退出")
	}
}

func (a *application) ready(cancel context.CancelFunc) {
	show := func() { a.win.Show(); a.win.Focus() }
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "打开 Feilian Proxy", Click: func(*mygo.MenuItem, *mygo.Window) { show() }},
		{Label: "重新连接", Click: func(*mygo.MenuItem, *mygo.Window) { show(); a.do("reconnect", nil) }},
		{Label: "断开 VPN", Click: func(*mygo.MenuItem, *mygo.Window) { show(); a.do("disconnect", nil) }},
		mygo.Separator(), {Label: "退出 · 保留容器运行", Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }},
	})
	tray, err := mygo.NewTray(mygo.TrayOptions{Icon: trayIcon, IconIsTemplate: true, Menu: menu})
	if err != nil {
		log.Fatal(err)
	}
	a.tray = tray
	a.win = mygo.NewWindow(mygo.WindowOptions{
		Title: "Feilian Proxy", Width: 820, Height: 635, MinWidth: 765, MinHeight: 550,
		Hidden: a.backend != nil && mygo.App.WasOpenedAtLogin(), Content: ui.View(a.view),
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
		return
	}
	node := api.Node{Name: "示例节点", Mode: "split", Delay: 18}
	a.update(desktop.Snapshot{Container: "running", Ports: desktop.Ports{SOCKS: 1080, HTTP: 8080, Admin: 9090}, Nodes: []api.Node{node}, Status: api.Status{DesiredConnected: true, Login: "logged_in", Health: "healthy", Service: "running", Version: api.Version, VPN: api.VPN{Status: "connected", Node: node.Name, UpSpeed: "2 KB/s", DownSpeed: "58 KB/s"}, Config: api.Config{Node: node, Interval: 60}, LatencyMS: 18}})
	a.notice.Set("演示模式 · 未连接容器")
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
