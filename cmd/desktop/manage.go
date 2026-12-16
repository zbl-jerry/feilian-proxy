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
	ui.Column().Style(card).Children(func() {
		ui.Text("Docker  /  feilian-proxy").Style(title)
		ui.Text(func() string { return a.snapshot.Get().DockerEndpoint }).Style(muted)
		ui.DynamicOn(func() string { return a.snapshot.Get().Container }, func(state string) {
			switch state {
			case "unavailable":
				ui.Text("请确认已安装 Docker CLI 并启动本机 Docker 引擎，再点刷新。")
			case "missing":
				ui.Text("确认端口后，可使用下方 Docker 镜像，或从官方安装包构建。")
				ui.Button("导入 .deb 并安装").Disabled(a.busy).OnClick(func() { a.install(false) })
			case "restarting":
				ui.Text("容器正在重启，停止后可重建。")
				a.action("停止容器", "stop")
			case "running", "stopped":
				ui.Row().Style(row).Children(func() {
					if state == "running" {
						a.action("停止容器", "stop")
						a.action("重启容器", "restart")
					} else {
						a.action("启动容器", "start")
					}
					ui.Button("升级安装包").Disabled(a.busy).OnClick(func() { a.install(true) })
				})
			case "conflict":
				ui.Text("同名容器或端口映射不符合要求，已暂停管理。")
			default:
				ui.Text("检查中…")
			}
		})
		ui.Text(func() string {
			st := a.snapshot.Get().Status
			return fmt.Sprintf("Agent  %s    ·    服务  %s    ·    重启 %d 次", st.Version, st.Service, st.Restarts)
		}).Style(muted)
	})
	ui.Column().Style(card).Children(func() {
		ui.Text("Docker 镜像").Style(title)
		ui.Text("保存后可直接安装或重建。Docker 优先使用本地镜像，缺少时自动拉取。").Style(muted)
		ui.DynamicOn(func() string { return a.snapshot.Get().Image }, func(saved string) {
			ref := ui.NewSignal(saved)
			ui.Row().Style(row).Children(func() {
				ui.TextInput(ref).Placeholder(desktop.DefaultImage).Style(grow)
				ui.Button("保存镜像").Disabled(func() bool {
					return a.busy.Get() || strings.TrimSpace(ref.Get()) == saved
				}).OnClick(func() { a.do("image", ref.Peek()) })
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
	ui.Column().Style(card).Children(func() {
		ui.Text("端口映射").Style(title)
		ui.Text("仅在安装前可改，所有端口都绑定到 127.0.0.1。").Style(muted)
		ui.DynamicOn(func() desktop.Ports { return a.snapshot.Get().Ports }, func(p desktop.Ports) {
			var fields [3]*ui.Signal[string]
			for i, port := range []int{p.SOCKS, p.HTTP, p.Admin} {
				fields[i] = ui.NewSignal(strconv.Itoa(port))
				ui.Row().Style(row).Children(func() {
					ui.Text([]string{"SOCKS5", "HTTP", "管理 API"}[i]).Style(s.Width(92))
					ui.TextInput(fields[i]).ReadOnly(func() bool { return a.snapshot.Get().Container != "missing" }).Style(grow)
				})
			}
			ui.Button("保存端口").Disabled(func() bool { return a.busy.Get() || a.snapshot.Get().Container != "missing" }).OnClick(func() {
				var ports desktop.Ports
				for i, v := range []*int{&ports.SOCKS, &ports.HTTP, &ports.Admin} {
					n, err := strconv.Atoi(fields[i].Peek())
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
}

func (a *application) settings() {
	ui.Column().Style(card).Children(func() {
		ui.Text("自动恢复").Style(title)
		ui.DynamicOn(func() api.Config { return a.snapshot.Get().Status.Config }, func(cfg api.Config) {
			watch, url, seconds := ui.NewSignal(cfg.Watchdog), ui.NewSignal(cfg.CheckURL), ui.NewSignal(strconv.Itoa(cfg.Interval))
			ui.Switch(watch, "网络异常时自动重连")
			ui.Text("内网探测地址（留空时仅检查隧道接口）").Style(muted)
			ui.TextInput(url).Placeholder("https://intranet.example.com/health")
			ui.Row().Style(row).Children(func() {
				ui.Text("检测间隔（秒）")
				ui.TextInput(seconds).Style(s.Width(90))
				ui.Spacer()
				ui.PrimaryButton("保存设置").Disabled(func() bool { return a.busy.Get() || a.snapshot.Get().Container != "running" }).OnClick(func() {
					n, err := strconv.Atoi(seconds.Peek())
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
	ui.Column().Style(card).Children(func() {
		ui.Text("Clash Verge Rev").Style(title)
		ui.Text("生成本地代理与域名分流片段。请自行核对网关直连规则。").Style(muted)
		ui.TextInput(a.domain).Placeholder("公司域名，例如 example.com")
		ui.Button("复制 Clash 配置").OnClick(func() {
			config, err := desktop.Clash(a.snapshot.Peek().Ports, a.domain.Peek())
			if err != nil {
				a.notice.Set(err.Error())
				return
			}
			a.copy(config)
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

func (a *application) logs() {
	ui.Column().Style(card).Children(func() {
		ui.Row().Style(row).Children(func() { ui.Text("网络诊断").Style(title); ui.Spacer(); a.action("运行诊断", "diagnostics") })
		ui.Text(func() string { return strings.Join(a.snapshot.Get().Diagnostics, "\n") })
	})
	ui.Column().Style(card).Children(func() {
		ui.Row().Style(row).Children(func() {
			ui.Text("运行日志").Style(title)
			ui.TextInput(a.filter).Placeholder("按来源或关键词筛选").Style(grow)
			ui.Button("导出").OnClick(func() {
				if a.backend == nil {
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
		ui.TextArea(data).ReadOnly(true).Placeholder("暂无匹配日志").Style(s.Height(260))
	})
}
