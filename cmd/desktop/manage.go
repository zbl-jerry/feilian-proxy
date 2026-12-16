//go:build darwin

package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"feilian-proxy/internal/api"
	"feilian-proxy/internal/desktop"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *application) confirm(question, detail string) bool {
	result, err := mygo.Dialog.Message(mygo.MessageOptions{Parent: a.win, Type: mygo.MessageWarning, Message: question, Detail: detail, Buttons: []string{"取消", "继续"}, CancelButton: 0, DefaultButton: 0})
	return err == nil && result.Button == 1
}

func (a *application) install(upgrade bool) {
	if a.backend == nil {
		return
	}
	files, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.win, Title: "选择官方飞连 Linux ARM64 安装包", Filters: []mygo.FileFilter{{Name: "Debian 安装包", Extensions: []string{"deb"}}}})
	if err != nil {
		a.notice.Set(err.Error())
		return
	}
	if len(files) == 0 {
		return
	}
	if upgrade {
		if a.confirm("升级并重建受管容器？", "升级会中断网络连接。部分登录信息可能无法保留，升级后可能需要重新扫码。") {
			a.do("upgrade", files[0])
		}
	} else if a.confirm("构建本地镜像并启动容器？", "请仅使用可信的官方安装包。容器需要 TUN 设备和 NET_ADMIN 权限。") {
		a.do("install", files[0])
	}
}

func (a *application) container() {
	// Card 1: Docker Engine & Managed Container Status
	ui.Column().Style(card, s.Gap(14)).Children(func() {
		ui.Row().Style(row).Children(func() {
			sectionHeader("Docker / feilian-proxy", "桌面端仅托管名为 feilian-proxy 且归属标签匹配的本机容器")
			ui.Spacer()
			statusPill(
				func() statusTone {
					t, _ := containerStateInfo(a.snapshot.Get().Container)
					return t
				},
				func() string {
					_, label := containerStateInfo(a.snapshot.Get().Container)
					return label
				},
			)
		})

		ui.Row().Style(subCard, s.Align(s.Center), s.Gap(10)).Children(func() {
			ui.Text("Docker 端点").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colorTextSecondary), s.Width(84))
			ui.Text(func() string {
				if ep := a.snapshot.Get().DockerEndpoint; ep != "" {
					return ep
				}
				return "未连接到本机 Docker 引擎"
			}).Style(s.FontSize(12), mono, s.TextColor(colorTextPrimary), grow)
		})

		ui.Show(func() bool { return a.snapshot.Get().Container == "running" }, func() {
			ui.Row().Style(subCard, s.Align(s.Center), s.Gap(16)).Children(func() {
				ui.Text(func() string {
					st := a.snapshot.Get().Status
					ver := st.Version
					if ver == "" {
						ver = "—"
					}
					svc := st.Service
					if svc == "" {
						svc = "—"
					}
					return fmt.Sprintf("Agent %s    ·    服务 %s    ·    重启 %d 次", ver, svc, st.Restarts)
				}).Style(s.FontSize(12), tabular, s.TextColor(colorTextSecondary))
			})
		})

		ui.DynamicOn(func() string { return a.snapshot.Get().Container }, func(state string) {
			switch state {
			case "unavailable":
				ui.Text("请确认已安装 Docker CLI 并启动本机 Docker 引擎（推荐 OrbStack），然后点击右上角「刷新」。").Style(sectionDesc)
			case "missing":
				ui.Column().Style(s.Gap(10)).Children(func() {
					ui.Text("确认下方端口映射后，可使用默认 Docker 镜像一键安装，或导入官方 .deb 包构建。").Style(sectionDesc)
					ui.Row().Style(row).Children(func() {
						ui.Button("导入 .deb 并安装").Disabled(a.busy).OnClick(func() { a.install(false) })
					})
				})
			case "restarting":
				ui.Column().Style(s.Gap(10)).Children(func() {
					ui.Text("容器处于重启循环中。请先停止容器，再使用兼容镜像重建。").Style(s.FontSize(12), s.TextColor(colorWarning))
					ui.Row().Style(row).Children(func() {
						a.primaryAction("停止容器", "stop")
					})
				})
			case "running", "stopped":
				ui.Row().Style(row).Children(func() {
					if state == "running" {
						a.action("停止容器", "stop")
						a.action("重启容器", "restart")
					} else {
						a.primaryAction("启动容器", "start")
					}
					ui.Spacer()
					ui.Button("升级安装包").Disabled(a.busy).OnClick(func() { a.install(true) })
				})
			case "conflict":
				ui.Text("检测到同名容器不受本应用管理，或端口映射未绑定到 127.0.0.1，已暂停自动托管以防误操作。").Style(s.FontSize(12), s.TextColor(colorDanger))
			default:
				ui.Text("正在检查本机 Docker 环境…").Style(muted)
			}
		})
	})

	// Card 2: Docker Image Management
	ui.Column().Style(card, s.Gap(12)).Children(func() {
		sectionHeader("Docker 镜像", "保存后可直接安装或重建容器。Docker 优先使用本地镜像，缺少时自动拉取。")
		ui.DynamicOn(func() string { return a.snapshot.Get().Image }, func(saved string) {
			ref := ui.NewSignal(saved)
			ui.Row().Style(row).Children(func() {
				ui.TextInput(ref).Placeholder(desktop.DefaultImage).Style(grow, mono)
				ui.Button("保存镜像").Disabled(func() bool {
					return a.busy.Get() || strings.TrimSpace(ref.Get()) == saved
				}).OnClick(func() { a.do("image", ref.Peek()) })
			})
			ui.Show(func() bool { return strings.TrimSpace(ref.Get()) != saved }, func() {
				ui.Text("镜像地址已修改，请先点击「保存镜像」再执行拉取或部署。").Style(s.FontSize(12), s.TextColor(colorWarning))
			})
			ui.DynamicOn(func() string { return a.snapshot.Get().Container }, func(state string) {
				if state != "running" && state != "stopped" && state != "missing" {
					return
				}
				action, label := "install", "使用镜像安装"
				detail := "本地缺少镜像时 Docker 会自动拉取。请只使用可信镜像，容器将获得 TUN、NET_ADMIN 和管理令牌。"
				if state != "missing" {
					action, label = "upgrade", "使用镜像重建"
					detail += " 重建会中断连接，可能需要重新扫码。"
				}
				disabled := func() bool {
					return a.busy.Get() || saved == "" || strings.TrimSpace(ref.Get()) != saved
				}
				ui.Row().Style(row).Children(func() {
					ui.Button("拉取镜像（可选）").Disabled(disabled).OnClick(func() {
						if a.backend != nil && a.confirm("从镜像仓库拉取？", saved+"\n下载 Linux arm64 镜像，不会重建或停止容器。") {
							a.do("pull", saved)
						}
					})
					ui.PrimaryButton(label).Disabled(disabled).OnClick(func() {
						if a.backend != nil && a.confirm(label+"？", saved+"\n"+detail) {
							a.do(action, desktop.LocalImage(saved))
						}
					})
				})
			})
		})
	})

	// Card 3: Port Mapping
	ui.Column().Style(card, s.Gap(12)).Children(func() {
		ui.Row().Style(row).Children(func() {
			sectionHeader("端口映射", "所有端口均绑定到 127.0.0.1（仅本机访问），安装容器后锁定")
			ui.Spacer()
			statusPill(
				func() statusTone {
					if a.snapshot.Get().Container == "missing" {
						return toneAccent
					}
					return toneNeutral
				},
				func() string {
					if a.snapshot.Get().Container == "missing" {
						return "可修改"
					}
					return "已锁定"
				},
			)
		})
		ui.DynamicOn(func() desktop.Ports { return a.snapshot.Get().Ports }, func(p desktop.Ports) {
			var fields [3]*ui.Signal[string]
			labels := []string{"SOCKS5", "HTTP", "管理 API"}
			for i, port := range []int{p.SOCKS, p.HTTP, p.Admin} {
				fields[i] = ui.NewSignal(strconv.Itoa(port))
				idx := i
				ui.Row().Style(row).Children(func() {
					ui.Text(labels[idx]).Style(s.Width(84), s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(colorTextPrimary))
					ui.Text("127.0.0.1 :").Style(mono, s.FontSize(12), s.TextColor(colorTextMuted))
					ui.TextInput(fields[idx]).ReadOnly(func() bool { return a.snapshot.Get().Container != "missing" }).Style(grow, mono)
				})
			}
			ui.Show(func() bool { return a.snapshot.Get().Container == "missing" }, func() {
				ui.Row().Style(row).Children(func() {
					ui.Spacer()
					ui.PrimaryButton("保存端口").Disabled(func() bool { return a.busy.Get() }).OnClick(func() {
						var ports desktop.Ports
						for i, v := range []*int{&ports.SOCKS, &ports.HTTP, &ports.Admin} {
							n, err := strconv.Atoi(strings.TrimSpace(fields[i].Peek()))
							if err != nil || n < 1 || n > 65535 {
								a.notice.Set("端口应为 1 到 65535 之间的数字")
								return
							}
							*v = n
						}
						a.do("ports", ports)
					})
				})
			})
		})
	})
}

func (a *application) settings() {
	// Card 1: Auto-recovery & Health Probe
	ui.Column().Style(card, s.Gap(14)).Children(func() {
		ui.Row().Style(row).Children(func() {
			sectionHeader("自动恢复与健康探测", "检测隧道或指定内网地址连通性，连续两次失败时自动暂停转发并重连")
			ui.Spacer()
			ui.Show(func() bool { return a.snapshot.Get().Container == "running" }, func() {
				statusPill(
					func() statusTone {
						if a.snapshot.Get().Status.Config.Watchdog {
							return toneSuccess
						}
						return toneNeutral
					},
					func() string {
						if a.snapshot.Get().Status.Config.Watchdog {
							return "已开启"
						}
						return "未开启"
					},
				)
			})
		})

		ui.Show(func() bool { return a.snapshot.Get().Container != "running" }, func() {
			ui.Row().Style(subCard, s.Align(s.Center), s.Gap(12)).Children(func() {
				ui.Text("自动恢复配置保存在容器内 Agent 中，请先启动容器后再查看或修改。").Style(sectionDesc, grow)
				ui.Button("前往容器管理").OnClick(func() { a.page.Set("容器管理") })
			})
		})

		ui.DynamicOn(func() api.Config { return a.snapshot.Get().Status.Config }, func(cfg api.Config) {
			intervalVal := cfg.Interval
			if intervalVal == 0 {
				intervalVal = 60
			}
			watch, url, seconds := ui.NewSignal(cfg.Watchdog), ui.NewSignal(cfg.CheckURL), ui.NewSignal(strconv.Itoa(intervalVal))
			ui.Switch(watch, "网络异常时自动重连")
			ui.Column().Style(s.Gap(6)).Children(func() {
				ui.Text("内网探测地址（可选，留空时仅检查隧道接口）").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(colorTextSecondary))
				ui.TextInput(url).Placeholder("https://intranet.example.com/health").Style(mono)
			})
			ui.Row().Style(row).Children(func() {
				ui.Text("检测间隔（秒）").Style(s.FontSize(13), s.TextColor(colorTextPrimary))
				ui.TextInput(seconds).Style(s.Width(96), mono)
				ui.Text("建议 30–120 秒").Style(muted)
				ui.Spacer()
				ui.PrimaryButton("保存设置").Disabled(func() bool { return a.busy.Get() || a.snapshot.Get().Container != "running" }).OnClick(func() {
					n, err := strconv.Atoi(strings.TrimSpace(seconds.Peek()))
					if err != nil || n < 5 || n > 3600 {
						a.notice.Set("检测间隔应为 5 到 3600 秒")
						return
					}
					cfg.Interval = n
					cfg.Watchdog = watch.Peek()
					cfg.CheckURL = strings.TrimSpace(url.Peek())
					cfg.Node = api.Node{} // Only a connection action chooses the target.
					a.do("config", cfg)
				})
			})
		})
	})

	// Card 2: Clash Verge Rev & CLI Quick Snippets with live preview
	ui.Column().Style(card, s.Gap(12)).Children(func() {
		sectionHeader("Clash Verge Rev 分流配置", "生成本地代理与按域名分流片段。请确保将飞连登录网关直连规则放在域名规则之前。")
		ui.TextInput(a.domain).Placeholder("输入内网域名后缀，例如 intranet.example.com").Style(mono)

		// Live YAML preview
		ui.Box().Style(codeBlock).Children(func() {
			ui.Text(func() string {
				cfg, err := desktop.Clash(a.snapshot.Get().Ports, a.domain.Get())
				if err != nil {
					return "# " + err.Error()
				}
				return strings.TrimRight(cfg, "\n")
			}).Style(mono, s.FontSize(12), s.TextColor(func() s.Color {
				if _, err := desktop.Clash(a.snapshot.Get().Ports, a.domain.Get()); err != nil {
					return colorDanger
				}
				return colorTextPrimary
			}))
		})

		ui.Row().Style(row).Children(func() {
			ui.PrimaryButton("复制 Clash 配置").OnClick(func() {
				config, err := desktop.Clash(a.snapshot.Peek().Ports, a.domain.Peek())
				if err != nil {
					a.notice.Set(err.Error())
					return
				}
				a.copy(config)
			})
			ui.Button("复制 curl 测试命令").OnClick(func() {
				a.copy(curlSnippet(a.snapshot.Peek().Ports, a.domain.Peek()))
			})
		})
	})
}

func filterLogs(lines []string, query string) string {
	query = strings.ToLower(strings.TrimSpace(query))
	var result []string
	for _, line := range lines {
		if strings.Contains(strings.ToLower(line), query) {
			result = append(result, line)
		}
	}
	return strings.Join(result, "\n")
}

func countMatchingLogs(lines []string, query string) int {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return len(lines)
	}
	count := 0
	for _, line := range lines {
		if strings.Contains(strings.ToLower(line), query) {
			count++
		}
	}
	return count
}

func (a *application) logs() {
	// Card 1: Network Diagnostics
	ui.Column().Style(card, s.Gap(12)).Children(func() {
		ui.Row().Style(row).Children(func() {
			sectionHeader("网络诊断", "检查容器内隧道接口、DNS 解析与代理端口状态")
			ui.Spacer()
			a.primaryAction("运行诊断", "diagnostics")
		})
		ui.Box().Style(codeBlock).Children(func() {
			ui.Text(func() string {
				lines := a.snapshot.Get().Diagnostics
				if len(lines) == 0 {
					return "尚未运行诊断。点击右上角「运行诊断」获取实时检测报告。"
				}
				return strings.Join(lines, "\n")
			}).Style(mono, s.FontSize(12), s.TextColor(func() s.Color {
				if len(a.snapshot.Get().Diagnostics) == 0 {
					return colorTextMuted
				}
				return colorTextPrimary
			}))
		})
	})

	// Card 2: Runtime Logs
	ui.Column().Style(card, s.Gap(12)).Children(func() {
		ui.Row().Style(row).Children(func() {
			sectionHeader("运行日志", "Agent 最近 300 条脱敏事件记录")
			ui.Spacer()
			ui.Text(func() string {
				total := len(a.snapshot.Get().Logs)
				matched := countMatchingLogs(a.snapshot.Get().Logs, a.filter.Get())
				if strings.TrimSpace(a.filter.Get()) == "" {
					return fmt.Sprintf("共 %d 条", total)
				}
				return fmt.Sprintf("匹配 %d / %d 条", matched, total)
			}).Style(muted, tabular)
		})
		ui.Row().Style(row).Children(func() {
			ui.TextInput(a.filter).Placeholder("按来源或关键词筛选（如 vpn、health、error）").Style(grow)
			ui.Show(func() bool { return strings.TrimSpace(a.filter.Get()) != "" }, func() {
				ui.Button("清除").OnClick(func() { a.filter.Set("") })
			})
			ui.Button("导出").OnClick(func() {
				if a.backend == nil {
					a.notice.Set("演示模式，不会导出文件")
					return
				}
				path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: a.win, Title: "导出筛选后的日志", DefaultPath: "feilian-proxy.log"})
				if err == nil && path != "" {
					err = os.WriteFile(path, []byte(filterLogs(a.snapshot.Peek().Logs, a.filter.Peek())), 0600)
				}
				if err != nil {
					a.notice.Set(err.Error())
				} else if path != "" {
					a.notice.Set("已导出日志")
				}
			})
		})
		data := ui.NewSignal("")
		ui.Effect(func() { data.Set(filterLogs(a.snapshot.Get().Logs, a.filter.Get())) })
		ui.TextArea(data).ReadOnly(true).Placeholder("暂无匹配日志").Style(s.Height(260), mono, s.FontSize(12))
	})
}
