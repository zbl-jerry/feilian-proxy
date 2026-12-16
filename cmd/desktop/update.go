//go:build darwin

package main

import (
	"fmt"

	"feilian-proxy/internal/api"
	"feilian-proxy/internal/desktop"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *application) aboutUpdate() {
	// Card 1: Software Update Status & Actions
	ui.Column().Style(card, s.Gap(16)).Children(func() {
		ui.Row().Style(row).Children(func() {
			if icon, err := ui.DecodeBitmap(sidebarIcon); err == nil {
				ui.Image(icon).Style(s.Width(44), s.Height(44), s.Radius(10))
			}
			ui.Column().Style(grow, s.Gap(3)).Children(func() {
				ui.Text("Feilian Proxy 桌面端").Style(s.FontSize(17), s.FontWeight(s.Bold), s.TextColor(colorTextPrimary))
				ui.Text("Apple Silicon (macOS ARM64) · 自动检查 GitHub Releases").Style(sectionDesc)
			})
			statusPill(
				func() statusTone {
					u := a.updateInfo.Get()
					switch u.Status {
					case "available":
						return toneAccent
					case "up_to_date", "ready":
						return toneSuccess
					case "downloading", "verifying", "extracting", "installing", "checking":
						return toneWarning
					case "error":
						return toneDanger
					default:
						return toneNeutral
					}
				},
				func() string {
					u := a.updateInfo.Get()
					switch u.Status {
					case "checking":
						return "检查中…"
					case "up_to_date":
						return "已是最新"
					case "available":
						if u.Release != nil {
							return "新版本 v" + u.Release.Version
						}
						return "有新版本"
					case "downloading":
						return "下载中"
					case "verifying":
						return "校验中"
					case "extracting":
						return "解压中"
					case "installing":
						return "安装中"
					case "ready":
						return "准备重启"
					case "error":
						return "更新异常"
					default:
						return "未检查"
					}
				},
			)
		})

		// Version breakdown — clearly distinguishes Desktop App vs Container Agent
		ui.Row().Style(s.Gap(12)).Children(func() {
			ui.Column().Style(subCard, grow, s.Gap(4)).Children(func() {
				ui.Text("当前桌面端版本").Style(s.FontSize(11), s.TextColor(colorTextMuted))
				ui.Text("v"+api.Version).Style(s.FontSize(16), s.FontWeight(s.Semibold), mono, s.TextColor(colorTextPrimary))
				ui.Text("macOS 菜单栏应用").Style(s.FontSize(11), s.TextColor(colorTextSecondary))
			})
			ui.Column().Style(subCard, grow, s.Gap(4)).Children(func() {
				ui.Text("容器内 Agent 版本").Style(s.FontSize(11), s.TextColor(colorTextMuted))
				ui.Text(func() string {
					d := a.snapshot.Get()
					if d.Container != "running" {
						return "容器未运行"
					}
					if d.Status.Version == "" {
						return "未知"
					}
					return "v" + d.Status.Version
				}).Style(s.FontSize(16), s.FontWeight(s.Semibold), mono, s.TextColor(colorTextPrimary))
				ui.Text("随 Docker 镜像升级").Style(s.FontSize(11), s.TextColor(colorTextSecondary))
			})
		})

		// Progress bar & live status message
		ui.Show(func() bool {
			u := a.updateInfo.Get()
			return u.Status == "downloading" || u.Status == "verifying" || u.Status == "extracting" || u.Status == "installing"
		}, func() {
			ui.Column().Style(s.Gap(6)).Children(func() {
				ui.ProgressBar(func() float64 { return a.updateInfo.Get().Progress }).Style(s.Width(s.Fill), s.Height(6), s.Radius(999))
				ui.Text(func() string { return a.updateInfo.Get().Message }).Style(s.FontSize(12), s.TextColor(colorTextSecondary), tabular)
			})
		})

		ui.Show(func() bool {
			u := a.updateInfo.Get()
			return u.Message != "" && !u.inProgress()
		}, func() {
			ui.Text(func() string { return a.updateInfo.Get().Message }).Style(s.FontSize(13), s.TextColor(func() s.Color {
				switch a.updateInfo.Get().Status {
				case "error":
					return colorDanger
				case "up_to_date", "ready":
					return colorSuccess
				case "available":
					return s.Palette.Accent
				default:
					return colorTextSecondary
				}
			}))
		})

		// Release notes preview when a newer version is available
		ui.Show(func() bool { return a.updateInfo.Get().hasUpdate() }, func() {
			ui.Column().Style(subCard, s.Gap(6)).Children(func() {
				ui.Row().Style(row).Children(func() {
					ui.Text(func() string {
						rel := a.updateInfo.Get().Release
						if rel == nil {
							return ""
						}
						if rel.Name != "" {
							return rel.Name
						}
						return "v" + rel.Version
					}).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(colorTextPrimary))
					ui.Spacer()
					ui.Text(func() string {
						rel := a.updateInfo.Get().Release
						if rel == nil || rel.AssetSize <= 0 {
							return ""
						}
						return fmt.Sprintf("%s · %s", rel.AssetName, formatBytes(rel.AssetSize))
					}).Style(muted, mono)
				})
				ui.Text(func() string {
					rel := a.updateInfo.Get().Release
					if rel == nil || rel.Notes == "" {
						return "此版本未附带更新日志。"
					}
					return rel.Notes
				}).Style(s.FontSize(12), s.TextColor(colorTextSecondary))
			})
		})

		// Non-.app mode hint when an update is available
		ui.Show(func() bool {
			u := a.updateInfo.Get()
			return u.hasUpdate() && !u.CanSelfInstall
		}, func() {
			ui.Text("当前并非从 .app 应用包运行（如开发模式），无法原地替换；请点击右侧链接前往 GitHub Releases 手动下载。").Style(s.FontSize(12), s.TextColor(colorWarning))
		})

		// Action row
		ui.Row().Style(row).Children(func() {
			ui.Dynamic(func() {
				u := a.updateInfo.Get()
				if u.hasUpdate() && u.CanSelfInstall && u.Status != "ready" {
					ui.PrimaryButton("下载并安装 v"+u.Release.Version).Disabled(func() bool {
						return a.updateInfo.Get().inProgress()
					}).OnClick(a.installUpdate)
					ui.Button("重新检查").Disabled(func() bool {
						return a.updateInfo.Get().inProgress()
					}).OnClick(func() { a.checkUpdates(false) })
				} else {
					ui.PrimaryButton("检查更新").Disabled(func() bool {
						return a.updateInfo.Get().inProgress()
					}).OnClick(func() { a.checkUpdates(false) })
				}
			})
			ui.Spacer()
			ui.Link("查看 GitHub Releases", desktop.DefaultReleasesURL).Style(s.FontSize(12), s.TextColor(s.Palette.Accent))
		})
	})

	// Card 2: Verification & Safety Guarantees
	ui.Column().Style(card, s.Gap(10)).Children(func() {
		ui.Row().Style(rowTight).Children(func() {
			if iconShield != nil {
				ui.Icon(iconShield).Style(s.TextColor(colorSuccess))
			}
			ui.Text("安全更新机制").Style(cardTitle)
		})
		ui.Column().Style(s.Gap(6)).Children(func() {
			ui.Text("• 仅从官方 GitHub Releases（HTTPS）下载安装包与 SHA256SUMS 校验文件。").Style(sectionDesc)
			ui.Text("• 安装前强制校验 SHA-256 哈希与 Bundle Identifier（dev.feilian.proxy），异常自动中止。").Style(sectionDesc)
			ui.Text("• 采用原子替换并在失败时自动回滚；升级桌面端不会停止运行中的 Docker 容器与 VPN 隧道。").Style(sectionDesc)
		})
	})
}
