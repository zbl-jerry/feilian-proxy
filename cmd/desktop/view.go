//go:build darwin

package main

import (
	"cmp"
	"fmt"
	"strings"

	"feilian-proxy/internal/api"
	"feilian-proxy/internal/desktop"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	row   = s.Of(s.Gap(10), s.Align(s.Center))
	card  = s.Of(s.Padding(17), s.Gap(12), s.Radius(13), s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
	title = s.Of(s.FontSize(17), s.FontWeight(s.Bold))
	muted = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	grow  = s.Of(s.Grow(1), s.Width(0))
)

func headline(d *desktop.Snapshot) string {
	switch d.Container {
	case "unavailable":
		return "运行环境不可用"
	case "missing":
		return "等待安装"
	case "restarting":
		return "容器正在重启"
	case "stopped":
		return "容器已停止"
	case "conflict":
		return "容器冲突"
	case "running":
	default:
		return "正在检查"
	}
	switch d.Status.Login {
	case "starting":
		return "准备登录"
	case "waiting":
		return "等待扫码"
	case "logged_out":
		return "请登录"
	case "logged_in":
	default:
		return "检查服务中"
	}
	if d.Status.Recovering {
		if !d.Status.Config.Watchdog {
			return "代理已暂停"
		}
		return "恢复中"
	}
	switch d.Status.VPN.Status {
	case "connected":
		if !d.Status.DesiredConnected {
			return "代理已暂停"
		}
		if d.Status.Health == "unhealthy" {
			return "连接异常"
		}
		return "已连接"
	case "connecting":
		return "连接中"
	case "disconnecting":
		return "断开中"
	case "reasserting":
		return "恢复中"
	case "disconnected":
		return "已断开"
	default:
		return "状态未知"
	}
}

func (a *application) view() {
	ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(170), s.Height(s.Fill), s.Padding(22, 13), s.Gap(16), s.Background(s.Palette.Surface)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				if icon, err := ui.DecodeBitmap(sidebarIcon); err == nil {
					ui.Image(icon).Style(s.Width(36), s.Height(36))
				}
				ui.Text("Feilian Proxy").Style(title, s.FontSize(15))
			})
			ui.Sidebar(a.page, func() {
				for _, name := range []string{"概览", "登录与节点", "代理设置", "日志与诊断", "容器管理"} {
					ui.SidebarItem(name, nil, name)
				}
			})
			ui.Spacer()
			ui.Text("macOS  /  ARM64").Style(muted)
			ui.Text("桌面端  " + api.Version).Style(muted)
			if a.backend != nil {
				open := ui.NewSignal(mygo.App.OpenAtLogin())
				ui.Switch(open, "登录时启动")
				ui.Watch(open.Get, func(enabled, old bool) {
					if mygo.App.OpenAtLogin() == enabled {
						return
					}
					if err := mygo.App.SetOpenAtLogin(enabled); err != nil {
						a.notice.Set(err.Error())
						open.Set(old)
					}
				})
			}
			ui.Button("退出应用").OnClick(mygo.App.Quit)
		})
		ui.Column().Style(grow, s.Height(s.Fill), s.Gap(16), s.Padding(25)).Children(func() {
			ui.Row().Style(row).Children(func() {
				ui.Text(a.page).Style(s.FontSize(24), s.FontWeight(s.Bold))
				ui.Spacer()
				ui.Text(func() string { return headline(a.snapshot.Get()) }).Style(s.TextColor(s.Palette.Accent), s.FontWeight(s.Bold))
				ui.Button("刷新").OnClick(a.request)
			})
			ui.ScrollView().Style(s.Grow(1), s.Height(0), s.Gap(15)).Children(func() {
				ui.DynamicOn(a.page.Get, func(page string) {
					switch page {
					case "概览":
						a.overview()
					case "登录与节点":
						a.login()
					case "代理设置":
						a.settings()
					case "日志与诊断":
						a.logs()
					case "容器管理":
						a.container()
					}
				})
			})
			ui.Divider()
			ui.Text(func() string {
				return cmp.Or(a.problem.Get(), a.notice.Get(), a.snapshot.Get().Status.Message, "关闭窗口后可从菜单栏重新打开")
			}).Style(muted)
		})
	})
}

func (a *application) action(label, cmd string) {
	ui.Button(label).Disabled(a.busy).OnClick(func() { a.do(cmd, nil) })
}

func (a *application) overview() {
	ui.Column().Style(card, s.Background(s.Palette.Accent.Alpha(0.075))).Children(func() {
		ui.Text("VPN  /  当前节点").Style(muted)
		ui.Text(func() string {
			vpn := a.snapshot.Get().Status.VPN
			if vpn.Status == "connected" && vpn.Node == "" {
				return "当前节点未确认"
			}
			return cmp.Or(vpn.Node, "尚未选择节点")
		}).Style(title, s.FontSize(23))
		ui.Text(func() string {
			st := a.snapshot.Get().Status
			return fmt.Sprintf("↑ %s       ↓ %s       %d 条代理连接", cmp.Or(st.VPN.UpSpeed, "—"), cmp.Or(st.VPN.DownSpeed, "—"), st.Connections)
		})
		ui.Row().Style(row).Children(func() {
			ui.Dynamic(func() {
				d := a.snapshot.Get()
				switch {
				case d.Container == "stopped":
					a.action("启动容器", "start")
				case d.Container != "running":
					ui.PrimaryButton("检查运行环境").OnClick(func() { a.page.Set("容器管理") })
				case d.Status.Login != "logged_in":
					ui.PrimaryButton("前往登录").OnClick(func() { a.page.Set("登录与节点") })
				default:
					ui.PrimaryButton("选择节点").OnClick(func() { a.page.Set("登录与节点") })
					a.action("重新连接", "reconnect")
					a.action("断开 VPN", "disconnect")
				}
			})
		})
	})
	ui.Column().Style(card).Children(func() {
		ui.Text("本地代理").Style(title)
		for _, label := range []string{"SOCKS5", "HTTP"} {
			address := func() string {
				p := a.snapshot.Get().Ports
				port := p.HTTP
				if label == "SOCKS5" {
					port = p.SOCKS
				}
				if port == 0 {
					return "—"
				}
				return fmt.Sprintf("127.0.0.1:%d", port)
			}
			ui.Row().Style(row).Children(func() {
				ui.Text(label).Style(s.Width(90))
				ui.Text(address)
				ui.Spacer()
				ui.Button("复制地址").OnClick(func() { a.copy(address()) })
			})
		}
		ui.Divider()
		ui.Text(func() string {
			st := a.snapshot.Get().Status
			return fmt.Sprintf("上行 %.1f MiB      下行 %.1f MiB", float64(st.BytesOut)/(1<<20), float64(st.BytesIn)/(1<<20))
		}).Style(muted)
	})
	ui.Column().Style(card).Children(func() {
		ui.Text("连接检查").Style(title)
		ui.Text(func() string {
			st := a.snapshot.Get().Status
			switch st.Health {
			case "healthy":
				if st.Config.CheckURL == "" {
					return "隧道接口可用，未配置内网地址探测"
				}
				return fmt.Sprintf("正常  ·  %d ms", st.LatencyMS)
			case "unhealthy":
				return "探测失败，请检查网络和 VPN 状态"
			default:
				return "暂无探测结果"
			}
		})
		ui.Text(func() string { return a.snapshot.Get().Status.Message }).Style(muted)
	})
}

func (a *application) copy(text string) {
	if text == "" || text == "—" {
		a.notice.Set("暂无有效内容")
		return
	}
	mygo.Clipboard.WriteText(text)
	a.notice.Set("已复制到剪贴板")
}

func modeName(mode string) string {
	switch mode {
	case "split":
		return "智能分流"
	case "full":
		return "全局模式"
	default:
		return ""
	}
}

func nodeKey(n api.Node) string {
	return fmt.Sprintf("%s:%d", n.Mode, n.ID)
}

func findNode(nodes []api.Node, mode, key string) *api.Node {
	for i, n := range nodes {
		if n.Mode == mode && nodeKey(n) == key {
			return &nodes[i]
		}
	}
	return nil
}

func nodeLabel(nodes []api.Node, mode, key string) string {
	selected := findNode(nodes, mode, key)
	if selected == nil {
		return "请选择节点"
	}
	for _, n := range nodes {
		if n.Mode == mode && n.Name == selected.Name && n.ID != selected.ID {
			return fmt.Sprintf("%s（ID %d）", selected.Name, selected.ID)
		}
	}
	return selected.Name
}

type nodeControl struct {
	label    string
	disabled bool
}

// The selected target may be AUTO, while the daemon reports a specific
// endpoint. Compare targets, not resolved names or changing latency samples.
func nodeButton(st api.Status, selected *api.Node) nodeControl {
	switch st.VPN.Status {
	case "connecting":
		return nodeControl{label: "正在连接…", disabled: true}
	case "disconnecting":
		return nodeControl{label: "正在断开…", disabled: true}
	case "reasserting":
		return nodeControl{label: "正在恢复…", disabled: true}
	case "connected":
		if selected == nil {
			return nodeControl{}
		}
		target := st.Config.Node
		if selected.Mode != target.Mode || selected.ID != target.ID {
			return nodeControl{label: "切换节点"}
		}
		if !st.DesiredConnected || st.Recovering || st.Health == "unhealthy" {
			return nodeControl{label: "重新连接"}
		}
		return nodeControl{}
	default:
		return nodeControl{label: "连接节点", disabled: selected == nil}
	}
}

func (a *application) login() {
	ui.Column().Style(card).Children(func() {
		ui.Text("飞连账号").Style(title)
		ui.Show(func() bool { return a.snapshot.Get().Status.Message != "" }, func() { ui.Text(func() string { return a.snapshot.Get().Status.Message }).Style(muted) })
		ui.DynamicOn(func() string { return a.snapshot.Get().Status.Login }, func(login string) {
			switch login {
			case "logged_in":
				ui.Row().Style(row).Children(func() {
					ui.Text("已登录")
					ui.Spacer()
					ui.Button("退出登录").Disabled(a.busy).OnClick(func() {
						if a.confirm("退出飞连登录？", "再次连接时可能需要重新扫码。") {
							a.do("logout", nil)
						}
					})
				})
			case "starting", "waiting":
				ui.Row().Style(row).Children(func() {
					ui.Dynamic(func() {
						data := a.snapshot.Get().QR
						if len(data) == 0 {
							ui.Text("正在准备二维码…")
							return
						}
						img, err := ui.DecodeBitmap(data)
						if err != nil {
							ui.Text("二维码加载失败")
							return
						}
						ui.Image(img).Style(s.Width(215), s.Height(215))
					})
					ui.Column().Style(s.Gap(12)).Children(func() {
						ui.Text("请用手机飞连 App 扫码确认")
						a.action("取消登录", "cancel")
					})
				})
			default:
				ui.Row().Style(row).Children(func() {
					ui.TextInput(a.company).Placeholder("公司代码").Style(grow)
					ui.PrimaryButton("扫码登录").Disabled(func() bool {
						return a.busy.Get() || a.snapshot.Get().Container != "running" || strings.TrimSpace(a.company.Get()) == ""
					}).OnClick(func() { a.do("login", strings.TrimSpace(a.company.Peek())) })
				})
			}
		})
	})
	ui.Show(func() bool { return a.snapshot.Get().Status.Login == "logged_in" }, func() {
		ui.Column().Style(card).Children(func() {
			ui.Show(func() bool { return a.snapshot.Get().Status.VPN.Status == "connected" }, func() {
				ui.Row().Style(row).Children(func() {
					ui.Column().Style(grow, s.Gap(5)).Children(func() {
						ui.Text(func() string {
							d := a.snapshot.Get()
							if mode := modeName(d.Status.VPN.Mode); mode != "" {
								return headline(d) + " · " + mode
							}
							return headline(d)
						}).Style(title, s.TextColor(s.Palette.Accent))
						ui.Text(func() string {
							if name := a.snapshot.Get().Status.VPN.Node; name != "" {
								return "当前节点 · " + name
							}
							return "当前节点未确认"
						})
					})
					a.action("断开 VPN", "disconnect")
				})
				ui.Divider()
			})
			ui.Text("选择节点").Style(title)
			ui.SelectNamed(a.mode, []string{"split", "full"}, modeName).Label("模式")
			ui.SelectNamed(a.node, func() []string {
				var keys []string
				for _, n := range a.snapshot.Get().Nodes {
					if n.Mode == a.mode.Get() {
						keys = append(keys, nodeKey(n))
					}
				}
				return keys
			}, func(key string) string {
				return nodeLabel(a.snapshot.Get().Nodes, a.mode.Get(), key)
			}).Label("VPN 节点")
			current := func() *api.Node {
				return findNode(a.snapshot.Get().Nodes, a.mode.Get(), a.node.Get())
			}
			ui.Row().Style(row).Children(func() {
				ui.Text(func() string {
					if n := current(); n != nil {
						if n.Delay <= 0 {
							return "暂无延时数据"
						}
						return fmt.Sprintf("延时 %d ms", n.Delay)
					}
					return "请选择当前模式下的节点"
				}).Style(muted)
				ui.Spacer()
				ui.DynamicOn(func() nodeControl { return nodeButton(a.snapshot.Get().Status, current()) }, func(button nodeControl) {
					if button.label == "" {
						return
					}
					ui.PrimaryButton(button.label).Disabled(func() bool { return button.disabled || a.busy.Get() }).OnClick(func() {
						if n := current(); n != nil {
							a.do("connect", *n)
						}
					})
				})
			})
		})
	})
}
