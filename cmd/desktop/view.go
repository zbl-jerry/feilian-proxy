//go:build darwin

package main

import (
	"cmp"
	"fmt"
	"strings"

	"feilian-proxy/internal/api"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *application) view() {
	ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(colorCanvas)).Children(func() {
		a.sidebar()
		ui.Column().Style(grow, s.Height(s.Fill), s.Background(colorCanvas)).Children(func() {
			// Top header bar
			ui.Row().Style(
				s.Padding(18, 24, 14, 24),
				s.Gap(12),
				s.Align(s.Center),
				s.Background(colorCard),
				s.BorderWidth(0, 0, 1, 0),
				s.BorderColor(colorBorderSoft),
			).Children(func() {
				ui.Text(a.page).Style(s.FontSize(20), s.FontWeight(s.Bold), s.TextColor(colorTextPrimary))
				ui.Spacer()
				statusPill(
					func() statusTone { return summarize(a.snapshot.Get()).Tone },
					func() string { return summarize(a.snapshot.Get()).Badge },
				)
				ui.ButtonBase().Label("刷新").OnClick(a.request).Style(
					s.Padding(6, 11),
					s.Gap(6),
					s.Radius(8),
					s.Background(colorSubCard),
					s.BorderWidth(1),
					s.BorderColor(colorBorderSoft),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(colorBorderStrong)),
				).Children(func() {
					if iconRefresh != nil {
						ui.Icon(iconRefresh).Style(s.TextColor(colorTextSecondary))
					}
					ui.Text("刷新").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colorTextPrimary))
				})
			})

			// Scrollable page body
			ui.ScrollView().Style(s.Grow(1), s.Height(0), s.Padding(20, 24), s.Gap(16)).Children(func() {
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
					case "关于与更新":
						a.aboutUpdate()
					}
				})
			})

			// Subtle status footer bar
			ui.Row().Style(
				s.Padding(9, 24),
				s.Gap(8),
				s.Align(s.Center),
				s.Background(colorCard),
				s.BorderWidth(1, 0, 0, 0),
				s.BorderColor(colorBorderSoft),
			).Children(func() {
				ui.Box().Style(
					s.Width(6),
					s.Height(6),
					s.Radius(999),
					s.Background(func() s.Color {
						if a.problem.Get() != "" {
							return colorDanger
						}
						if a.notice.Get() != "" {
							return s.Palette.Accent
						}
						return colorTextMuted.Alpha(0.5)
					}),
				)
				ui.Text(func() string {
					return cmp.Or(a.problem.Get(), a.notice.Get(), a.snapshot.Get().Status.Message, "关闭窗口后应用将继续在菜单栏运行")
				}).Style(s.FontSize(12), s.TextColor(func() s.Color {
					if a.problem.Get() != "" {
						return colorDanger
					}
					if a.notice.Get() != "" {
						return colorTextPrimary
					}
					return colorTextMuted
				}), s.Grow(1), s.Width(0))
			})
		})
	})
}

func (a *application) sidebar() {
	ui.Column().Style(
		s.Width(212),
		s.Height(s.Fill),
		s.Padding(20, 14, 16, 14),
		s.Gap(16),
		s.Background(colorSidebar),
		s.BorderWidth(0, 1, 0, 0),
		s.BorderColor(colorBorderSoft),
	).Children(func() {
		// Brand header
		ui.Row().Style(s.Align(s.Center), s.Gap(10), s.Padding(0, 4)).Children(func() {
			if icon, err := ui.DecodeBitmap(sidebarIcon); err == nil {
				ui.Image(icon).Style(s.Width(34), s.Height(34), s.Radius(8))
			}
			ui.Column().Style(s.Gap(1)).Children(func() {
				ui.Text("Feilian Proxy").Style(s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(colorTextPrimary))
				ui.Text("本地按需代理").Style(s.FontSize(11), s.TextColor(colorTextMuted))
			})
		})

		// Navigation
		ui.Sidebar(a.page, func() {
			ui.SidebarItem("概览", iconOverview, "概览")
			ui.SidebarItem("登录与节点", iconNodes, "登录与节点")
			ui.SidebarItem("代理设置", iconProxy, "代理设置")
			ui.SidebarItem("日志与诊断", iconLogs, "日志与诊断")
			ui.SidebarItem("容器管理", iconDocker, "容器管理").Children(func() {
				ui.Show(func() bool {
					st := a.snapshot.Get().Container
					return st == "missing" || st == "conflict" || st == "unavailable" || st == "restarting"
				}, func() {
					ui.Badge("!").Style(s.Background(colorWarning.Alpha(0.18)), s.TextColor(colorWarning))
				})
			})
			ui.SidebarItem("关于与更新", iconUpdate, "关于与更新").Children(func() {
				ui.Show(func() bool { return a.updateInfo.Get().hasUpdate() }, func() {
					ui.Badge("新版本").Style(s.Background(s.Palette.Accent.Alpha(0.16)), s.TextColor(s.Palette.Accent))
				})
			})
		}).Style(s.Background(s.Color{}), s.Padding(0))

		ui.Spacer()

		// Update quick banner if available (hidden when already on About & Update page)
		ui.Show(func() bool { return a.updateInfo.Get().hasUpdate() && a.page.Get() != "关于与更新" }, func() {
			ui.ButtonBase().OnClick(func() { a.page.Set("关于与更新") }).Style(
				s.Padding(10, 12),
				s.Radius(10),
				s.Background(s.Palette.Accent.Alpha(0.10)),
				s.BorderWidth(1),
				s.BorderColor(s.Palette.Accent.Alpha(0.24)),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(s.Palette.Accent.Alpha(0.16))),
			).Children(func() {
				ui.Column().Style(grow, s.Gap(2)).Children(func() {
					ui.Text(func() string {
						if rel := a.updateInfo.Get().Release; rel != nil {
							return "发现新版本 v" + rel.Version
						}
						return "发现新版本"
					}).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Accent))
					ui.Text("点击查看并自动更新").Style(s.FontSize(11), s.TextColor(colorTextSecondary))
				})
			})
		})

		ui.Divider()

		// Footer controls
		ui.Column().Style(s.Gap(10), s.Padding(0, 4)).Children(func() {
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
			ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
				ui.Text("v" + api.Version + " · ARM64").Style(s.FontSize(11), s.TextColor(colorTextMuted), mono)
				ui.Spacer()
				ui.ButtonBase().Label("退出应用").OnClick(mygo.App.Quit).Style(
					s.Padding(4, 9),
					s.Radius(6),
					s.Background(colorCard),
					s.BorderWidth(1),
					s.BorderColor(colorBorderSoft),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(colorDanger.Alpha(0.10)), s.BorderColor(colorDanger.Alpha(0.30))),
				).Children(func() {
					ui.Text("退出应用").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(colorTextSecondary))
				})
			})
		})
	})
}

func (a *application) action(label, cmd string) {
	ui.Button(label).Disabled(a.busy).OnClick(func() { a.do(cmd, nil) })
}

func (a *application) primaryAction(label, cmd string) {
	ui.PrimaryButton(label).Disabled(a.busy).OnClick(func() { a.do(cmd, nil) })
}

func (a *application) overview() {
	// 1. Hero status card — unified, unambiguous state and context-aware actions
	ui.Column().Style(
		card,
		s.Background(func() s.Color {
			t := summarize(a.snapshot.Get()).Tone
			if t == toneNeutral {
				return colorCard
			}
			return toneColor(t).Alpha(0.06)
		}),
		s.BorderColor(func() s.Color {
			t := summarize(a.snapshot.Get()).Tone
			if t == toneNeutral {
				return colorBorderSoft
			}
			return toneBorder(t)
		}),
		s.Gap(14),
	).Children(func() {
		ui.Row().Style(row).Children(func() {
			statusPill(
				func() statusTone { return summarize(a.snapshot.Get()).Tone },
				func() string { return summarize(a.snapshot.Get()).Badge },
			)
			ui.Show(func() bool {
				d := a.snapshot.Get()
				return d.Container == "running" && d.Status.Login == "logged_in" && d.Status.Config.Node.Name != ""
			}, func() {
				ui.Text(func() string {
					target := a.snapshot.Get().Status.Config.Node
					if m := modeName(target.Mode); m != "" {
						return fmt.Sprintf("目标配置：%s · %s", target.Name, m)
					}
					return "目标配置：" + target.Name
				}).Style(s.FontSize(12), s.TextColor(colorTextSecondary))
			})
			ui.Spacer()
		})

		ui.Column().Style(s.Gap(4)).Children(func() {
			ui.Text(func() string { return summarize(a.snapshot.Get()).HeroTitle }).Style(
				s.FontSize(22), s.FontWeight(s.Bold), s.TextColor(colorTextPrimary),
			)
			ui.Text(func() string { return summarize(a.snapshot.Get()).Description }).Style(
				s.FontSize(13), s.TextColor(colorTextSecondary),
			)
		})

		ui.Row().Style(row).Children(func() {
			ui.Dynamic(func() {
				d := a.snapshot.Get()
				switch {
				case d.Container == "stopped":
					a.primaryAction("启动容器", "start")
					ui.Button("容器管理").OnClick(func() { a.page.Set("容器管理") })
				case d.Container != "running":
					ui.PrimaryButton("检查运行环境").OnClick(func() { a.page.Set("容器管理") })
				case d.Status.Login != "logged_in":
					ui.PrimaryButton("前往登录").OnClick(func() { a.page.Set("登录与节点") })
				default:
					btnLabel := "选择节点"
					if d.Status.VPN.Status == "connected" && d.Status.DesiredConnected {
						btnLabel = "切换节点"
					}
					ui.PrimaryButton(btnLabel).OnClick(func() { a.page.Set("登录与节点") })
					if canReconnect(d.Status) {
						a.action("重新连接", "reconnect")
					}
					if canDisconnect(d.Status) {
						a.action("断开 VPN", "disconnect")
					}
				}
			})
		})
	})

	// 2. Guided setup strip (only shown when not actively forwarding)
	ui.Show(func() bool { return summarize(a.snapshot.Get()).BlockingStep > 0 }, func() {
		ui.Row().Style(card, s.Padding(14, 18), s.Gap(12), s.Align(s.Center)).Children(func() {
			a.setupStep(1, "运行环境", "容器管理", func() bool { return a.snapshot.Get().Container == "running" })
			ui.Text("→").Style(muted)
			a.setupStep(2, "扫码登录", "登录与节点", func() bool { return a.snapshot.Get().Status.Login == "logged_in" })
			ui.Text("→").Style(muted)
			a.setupStep(3, "连接节点", "登录与节点", func() bool { return summarize(a.snapshot.Get()).Forwarding })
		})
	})

	// 3. Three-column live telemetry strip (shown when container is running & logged in)
	ui.Show(func() bool {
		d := a.snapshot.Get()
		return d.Container == "running" && d.Status.Login == "logged_in"
	}, func() {
		ui.Row().Style(s.Gap(12), s.Align(s.Stretch)).Children(func() {
			metricTile(
				"实时速率",
				func() string {
					vpn := a.snapshot.Get().Status.VPN
					return fmt.Sprintf("↑ %s · ↓ %s", cmp.Or(vpn.UpSpeed, "—"), cmp.Or(vpn.DownSpeed, "—"))
				},
				func() string {
					st := a.snapshot.Get().Status
					return fmt.Sprintf("累计 ↑ %.1f MiB  ↓ %.1f MiB", float64(st.BytesOut)/(1<<20), float64(st.BytesIn)/(1<<20))
				},
				nil,
			)
			metricTile(
				"代理转发",
				func() string { return fmt.Sprintf("%d 条连接", a.snapshot.Get().Status.Connections) },
				func() string { return "本地端口状态 · " + summarize(a.snapshot.Get()).ProxyBadge },
				func() statusTone { return summarize(a.snapshot.Get()).ProxyTone },
			)
			metricTile(
				"连接健康",
				func() string {
					st := a.snapshot.Get().Status
					switch st.Health {
					case "healthy":
						if st.Config.CheckURL == "" {
							return "隧道正常"
						}
						return fmt.Sprintf("正常 · %d ms", st.LatencyMS)
					case "unhealthy":
						return "探测失败"
					default:
						return "暂无探测"
					}
				},
				func() string {
					st := a.snapshot.Get().Status
					if st.Config.CheckURL != "" {
						return "已配置内网地址探测"
					}
					if st.Health == "healthy" {
						return "隧道接口可用，未配置内网探测"
					}
					return "可在「代理设置」配置探测地址"
				},
				func() statusTone {
					switch a.snapshot.Get().Status.Health {
					case "healthy":
						return toneSuccess
					case "unhealthy":
						return toneDanger
					default:
						return toneNeutral
					}
				},
			)
		})
	})

	// 4. Local proxy endpoints card with live forwarding indicator
	ui.Column().Style(card).Children(func() {
		ui.Row().Style(row).Children(func() {
			sectionHeader("本地代理", "仅绑定在 127.0.0.1，应用或分流工具按需指向以下地址即可访问内网")
			ui.Spacer()
			statusPill(
				func() statusTone { return summarize(a.snapshot.Get()).ProxyTone },
				func() string { return summarize(a.snapshot.Get()).ProxyBadge },
			)
		})
		for _, item := range []struct {
			label string
			desc  string
			socks bool
		}{
			{"SOCKS5", "推荐使用，支持容器内飞连 DNS 解析域名", true},
			{"HTTP", "支持 HTTP 正向代理与 HTTPS CONNECT", false},
		} {
			address := func() string {
				p := a.snapshot.Get().Ports
				port := p.HTTP
				if item.socks {
					port = p.SOCKS
				}
				if port == 0 {
					return "—"
				}
				return fmt.Sprintf("127.0.0.1:%d", port)
			}
			ui.Row().Style(subCard, s.Align(s.Center), s.Gap(12)).Children(func() {
				ui.Column().Style(s.Width(84), s.Gap(1)).Children(func() {
					ui.Text(item.label).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(colorTextPrimary))
				})
				ui.Column().Style(grow, s.Gap(2)).Children(func() {
					ui.Text(address).Style(s.FontSize(14), s.FontWeight(s.Semibold), mono, s.TextColor(colorTextPrimary))
					ui.Text(item.desc).Style(s.FontSize(11), s.TextColor(colorTextMuted))
				})
				ui.ButtonBase().Label("复制地址").OnClick(func() { a.copy(address()) }).Style(
					s.Padding(6, 11),
					s.Gap(5),
					s.Radius(8),
					s.Background(colorCard),
					s.BorderWidth(1),
					s.BorderColor(colorBorderSoft),
					s.Cursor(s.CursorPointer),
					s.Hover(s.Background(s.Palette.SurfaceHover), s.BorderColor(colorBorderStrong)),
				).Children(func() {
					if iconCopy != nil {
						ui.Icon(iconCopy).Style(s.TextColor(colorTextSecondary))
					}
					ui.Text("复制地址").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colorTextPrimary))
				})
			})
		}
	})
}

func (a *application) setupStep(num int, label, targetPage string, done func() bool) {
	ui.ButtonBase().OnClick(func() { a.page.Set(targetPage) }).Style(
		grow,
		s.Padding(8, 10),
		s.Gap(8),
		s.Radius(10),
		s.Align(s.Center),
		s.Cursor(s.CursorPointer),
		s.Background(func() s.Color {
			if done() {
				return colorSuccess.Alpha(0.08)
			}
			if summarize(a.snapshot.Get()).BlockingStep == num {
				return s.Palette.Accent.Alpha(0.09)
			}
			return colorSubCard
		}),
		s.BorderWidth(1),
		s.BorderColor(func() s.Color {
			if done() {
				return colorSuccess.Alpha(0.24)
			}
			if summarize(a.snapshot.Get()).BlockingStep == num {
				return s.Palette.Accent.Alpha(0.28)
			}
			return colorBorderSoft
		}),
	).Children(func() {
		ui.Box().Style(
			s.Width(20), s.Height(20), s.Radius(999),
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(func() s.Color {
				if done() {
					return colorSuccess
				}
				if summarize(a.snapshot.Get()).BlockingStep == num {
					return s.Palette.Accent
				}
				return colorBorderStrong
			}),
		).Children(func() {
			ui.Text(func() string {
				if done() {
					return "✓"
				}
				return fmt.Sprintf("%d", num)
			}).Style(s.FontSize(11), s.FontWeight(s.Bold), s.TextColor(s.Hex("#FFFFFF")))
		})
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(colorTextPrimary))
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
	matched  bool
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
		return nodeControl{matched: true}
	default:
		return nodeControl{label: "连接节点", disabled: selected == nil}
	}
}

func (a *application) login() {
	// Clear empty-state notice if container is not running
	ui.Show(func() bool { return a.snapshot.Get().Container != "running" }, func() {
		ui.Row().Style(card, s.Background(colorWarning.Alpha(0.08)), s.BorderColor(colorWarning.Alpha(0.28)), s.Align(s.Center), s.Gap(12)).Children(func() {
			if iconAlert != nil {
				ui.Icon(iconAlert).Style(s.TextColor(colorWarning))
			}
			ui.Column().Style(grow, s.Gap(3)).Children(func() {
				ui.Text("代理容器尚未运行").Style(cardTitle)
				ui.Text("登录飞连和选择 VPN 节点需要受管容器处于运行状态。").Style(sectionDesc)
			})
			ui.PrimaryButton("前往容器管理").OnClick(func() { a.page.Set("容器管理") })
		})
	})

	// Account card
	ui.Column().Style(card).Children(func() {
		ui.Row().Style(row).Children(func() {
			sectionHeader("飞连账号", "凭据仅保存在容器数据卷中，桌面端不采集密码或二维码")
			ui.Spacer()
			statusPill(
				func() statusTone {
					switch a.snapshot.Get().Status.Login {
					case "logged_in":
						return toneSuccess
					case "waiting", "starting":
						return toneWarning
					default:
						return toneNeutral
					}
				},
				func() string {
					switch a.snapshot.Get().Status.Login {
					case "logged_in":
						return "已登录"
					case "waiting":
						return "等待扫码"
					case "starting":
						return "准备中"
					default:
						return "未登录"
					}
				},
			)
		})
		ui.Show(func() bool { return a.snapshot.Get().Status.Message != "" }, func() {
			ui.Text(func() string { return a.snapshot.Get().Status.Message }).Style(sectionDesc)
		})
		ui.DynamicOn(func() string { return a.snapshot.Get().Status.Login }, func(login string) {
			switch login {
			case "logged_in":
				ui.Row().Style(subCard, s.Align(s.Center)).Children(func() {
					ui.Text("当前飞连会话有效，可在下方选择或切换 VPN 节点。").Style(s.FontSize(13), s.TextColor(colorTextSecondary))
					ui.Spacer()
					ui.Button("退出登录").Disabled(a.busy).OnClick(func() {
						if a.confirm("退出飞连登录？", "退出后会断开当前隧道，再次连接时需要重新扫码。") {
							a.do("logout", nil)
						}
					})
				})
			case "starting", "waiting":
				ui.Row().Style(subCard, s.Padding(16), s.Gap(18), s.Align(s.Center)).Children(func() {
					ui.Box().Style(
						s.Padding(10),
						s.Radius(12),
						s.Background(s.Hex("#FFFFFF")),
						s.BorderWidth(1),
						s.BorderColor(colorBorderSoft),
					).Children(func() {
						ui.Dynamic(func() {
							data := a.snapshot.Get().QR
							if len(data) == 0 {
								ui.Box().Style(s.Width(190), s.Height(190), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
									ui.Text("正在准备二维码…").Style(muted)
								})
								return
							}
							img, err := ui.DecodeBitmap(data)
							if err != nil {
								ui.Text("二维码加载失败").Style(s.TextColor(colorDanger))
								return
							}
							ui.Image(img).Style(s.Width(190), s.Height(190))
						})
					})
					ui.Column().Style(grow, s.Gap(10)).Children(func() {
						ui.Text("请用手机飞连 App 扫码确认").Style(s.FontSize(15), s.FontWeight(s.Semibold), s.TextColor(colorTextPrimary))
						ui.Text("1. 打开手机端飞连 App，点击右上角扫一扫\n2. 扫描左侧二维码并完成组织身份确认\n3. 登录成功后将自动加载可用节点列表").Style(sectionDesc)
						ui.Row().Style(row).Children(func() {
							a.action("取消登录", "cancel")
						})
					})
				})
			default:
				ui.Column().Style(s.Gap(8)).Children(func() {
					ui.Row().Style(row).Children(func() {
						ui.TextInput(a.company).Placeholder("请输入公司代码（如 corp-id）").Style(grow)
						ui.PrimaryButton("扫码登录").Disabled(func() bool {
							return a.busy.Get() || a.snapshot.Get().Container != "running" || strings.TrimSpace(a.company.Get()) == ""
						}).OnClick(func() { a.do("login", strings.TrimSpace(a.company.Peek())) })
					})
					ui.Text("重新扫码会清除旧组织的节点选择与内网探测地址，保留自动恢复设置。").Style(muted)
				})
			}
		})
	})

	// Active Tunnel & Node Selector card
	ui.Show(func() bool { return a.snapshot.Get().Status.Login == "logged_in" }, func() {
		ui.Column().Style(card, s.Gap(14)).Children(func() {
			// Active tunnel state banner (clearly distinguished from target selector below)
			ui.Show(func() bool {
				st := a.snapshot.Get().Status.VPN.Status
				return st == "connected" || st == "connecting" || st == "reasserting" || st == "disconnecting"
			}, func() {
				ui.Row().Style(
					subCard,
					s.Padding(14, 16),
					s.Align(s.Center),
					s.Background(func() s.Color { return toneTint(summarize(a.snapshot.Get()).Tone) }),
					s.BorderColor(func() s.Color { return toneBorder(summarize(a.snapshot.Get()).Tone) }),
				).Children(func() {
					ui.Column().Style(grow, s.Gap(4)).Children(func() {
						ui.Text(func() string {
							d := a.snapshot.Get()
							if mode := modeName(d.Status.VPN.Mode); mode != "" {
								return headline(d) + " · " + mode
							}
							return headline(d)
						}).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(func() s.Color { return toneColor(summarize(a.snapshot.Get()).Tone) }))
						ui.Text(func() string {
							if name := a.snapshot.Get().Status.VPN.Node; name != "" {
								return "当前节点 · " + name
							}
							return "当前节点未确认"
						}).Style(s.FontSize(13), s.TextColor(colorTextPrimary))
					})
					ui.Show(func() bool { return canDisconnect(a.snapshot.Get().Status) }, func() {
						a.action("断开 VPN", "disconnect")
					})
				})
			})

			sectionHeader("选择节点", "切换下方模式或节点仅修改目标选择，点击操作按钮后才会变更实际连接")

			// Segmented mode selector
			ui.Column().Style(s.Gap(6)).Children(func() {
				ui.Text("路由模式").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colorTextSecondary))
				ui.Row().Style(
					s.Padding(4),
					s.Gap(4),
					s.Radius(10),
					s.Background(colorSubCard),
					s.BorderWidth(1),
					s.BorderColor(colorBorderSoft),
				).Children(func() {
					for _, opt := range []struct{ id, name, hint string }{
						{"split", "智能分流", "按企业规则路由"},
						{"full", "全局模式", "容器内全流量走隧道"},
					} {
						id, name, hint := opt.id, opt.name, opt.hint
						ui.ButtonBase().Label(name).OnClick(func() { a.mode.Set(id) }).Style(
							grow,
							s.Padding(8, 12),
							s.Radius(8),
							s.Cursor(s.CursorPointer),
							s.Background(func() s.Color {
								if a.mode.Get() == id {
									return colorCard
								}
								return s.Color{}
							}),
							s.BorderWidth(1),
							s.BorderColor(func() s.Color {
								if a.mode.Get() == id {
									return colorBorderStrong
								}
								return s.Color{}
							}),
						).Children(func() {
							ui.Column().Style(s.Align(s.Center), s.Gap(1)).Children(func() {
								ui.Text(name).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(func() s.Color {
									if a.mode.Get() == id {
										return s.Palette.Accent
									}
									return colorTextPrimary
								}))
								ui.Text(hint).Style(s.FontSize(11), s.TextColor(colorTextMuted))
							})
						})
					}
				})
			})

			// Node dropdown
			ui.Column().Style(s.Gap(6)).Children(func() {
				ui.Text("目标 VPN 节点").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colorTextSecondary))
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
			})

			current := func() *api.Node {
				return findNode(a.snapshot.Get().Nodes, a.mode.Get(), a.node.Get())
			}

			ui.Row().Style(row).Children(func() {
				statusPill(
					func() statusTone {
						if n := current(); n != nil {
							return delayTone(n.Delay)
						}
						return toneNeutral
					},
					func() string {
						if n := current(); n != nil {
							if n.Delay <= 0 {
								return "暂无延时数据"
							}
							return fmt.Sprintf("延时 %d ms", n.Delay)
						}
						return "请选择当前模式下的节点"
					},
				)
				ui.Spacer()
				ui.DynamicOn(func() nodeControl { return nodeButton(a.snapshot.Get().Status, current()) }, func(button nodeControl) {
					if button.matched {
						staticPill(toneSuccess, "已连接此目标")
						return
					}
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
