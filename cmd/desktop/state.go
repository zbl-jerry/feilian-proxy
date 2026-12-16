//go:build darwin

package main

import (
	"fmt"
	"strings"
	"time"

	"feilian-proxy/internal/api"
	"feilian-proxy/internal/desktop"
)

type statusTone uint8

const (
	toneNeutral statusTone = iota
	toneSuccess
	toneWarning
	toneDanger
	toneAccent
)

// appSummary is the single source of truth for connection, proxy forwarding,
// and setup state across every view, header badge, and tray title.
type appSummary struct {
	Tone         statusTone
	Badge        string // Short label for header pill & tray title
	HeroTitle    string // Primary headline in Overview hero card
	Description  string // Clear 1-sentence explanation of actual state
	Forwarding   bool   // True iff local SOCKS5/HTTP proxy is actively forwarding to VPN
	ProxyBadge   string // Label for local proxy status pill
	ProxyTone    statusTone
	BlockingStep int // 0=none, 1=environment/container, 2=login, 3=node/vpn
}

func summarize(d *desktop.Snapshot) appSummary {
	if d == nil {
		return appSummary{
			Tone: toneNeutral, Badge: "正在检查", HeroTitle: "正在检查运行环境…",
			Description: "正在探测本机 Docker 引擎与容器状态", ProxyBadge: "检查中", ProxyTone: toneNeutral, BlockingStep: 1,
		}
	}
	switch d.Container {
	case "unavailable":
		return appSummary{
			Tone: toneDanger, Badge: "运行环境不可用", HeroTitle: "未检测到本机 Docker 引擎",
			Description: "请启动 OrbStack 或 Docker Desktop，并确认 Docker CLI 可用后点击刷新。",
			ProxyBadge:  "未就绪", ProxyTone: toneDanger, BlockingStep: 1,
		}
	case "missing":
		return appSummary{
			Tone: toneWarning, Badge: "等待安装", HeroTitle: "尚未安装代理容器",
			Description: "前往「容器管理」一键使用默认镜像安装，或导入官方 .deb 包构建。",
			ProxyBadge:  "未安装", ProxyTone: toneWarning, BlockingStep: 1,
		}
	case "restarting":
		return appSummary{
			Tone: toneWarning, Badge: "容器正在重启", HeroTitle: "受管容器正在反复重启",
			Description: "容器未能稳定启动，建议前往「容器管理」停止后重建容器。",
			ProxyBadge:  "不可用", ProxyTone: toneWarning, BlockingStep: 1,
		}
	case "stopped":
		return appSummary{
			Tone: toneNeutral, Badge: "容器已停止", HeroTitle: "代理容器已停止",
			Description: "启动容器后即可恢复飞连服务与本地 SOCKS5 / HTTP 代理端口。",
			ProxyBadge:  "已停止", ProxyTone: toneNeutral, BlockingStep: 1,
		}
	case "conflict":
		return appSummary{
			Tone: toneDanger, Badge: "容器冲突", HeroTitle: "检测到同名容器或端口冲突",
			Description: "同名容器不受本应用管理或端口映射不安全，已暂停托管，请前往「容器管理」排查。",
			ProxyBadge:  "冲突暂停", ProxyTone: toneDanger, BlockingStep: 1,
		}
	case "running":
	default:
		return appSummary{
			Tone: toneNeutral, Badge: "正在检查", HeroTitle: "正在连接容器服务…",
			Description: "正在同步容器与 Agent 状态，请稍候。",
			ProxyBadge:  "检查中", ProxyTone: toneNeutral, BlockingStep: 1,
		}
	}

	switch d.Status.Login {
	case "starting":
		return appSummary{
			Tone: toneAccent, Badge: "准备登录", HeroTitle: "正在初始化扫码会话…",
			Description: "正在向飞连服务请求登录二维码，请稍候。",
			ProxyBadge:  "等待登录", ProxyTone: toneNeutral, BlockingStep: 2,
		}
	case "waiting":
		return appSummary{
			Tone: toneWarning, Badge: "等待扫码", HeroTitle: "请使用手机飞连 App 扫码",
			Description: "前往「登录与节点」扫描二维码完成企业身份验证。",
			ProxyBadge:  "等待登录", ProxyTone: toneWarning, BlockingStep: 2,
		}
	case "logged_out":
		return appSummary{
			Tone: toneWarning, Badge: "请登录", HeroTitle: "尚未登录飞连账号",
			Description: "输入公司代码并扫码登录后，即可选择节点建立本地代理隧道。",
			ProxyBadge:  "未登录", ProxyTone: toneNeutral, BlockingStep: 2,
		}
	case "logged_in":
	default:
		return appSummary{
			Tone: toneNeutral, Badge: "检查服务中", HeroTitle: "正在检查飞连服务状态…",
			Description: "容器已启动，正在等待 Agent 返回登录与隧道信息。",
			ProxyBadge:  "初始化中", ProxyTone: toneNeutral, BlockingStep: 2,
		}
	}

	if d.Status.Recovering {
		if !d.Status.Config.Watchdog {
			return appSummary{
				Tone: toneWarning, Badge: "代理已暂停", HeroTitle: "代理转发已暂停",
				Description: "当前未开启自动恢复，代理端口暂不转发流量；可手动重新连接。",
				ProxyBadge:  "已暂停", ProxyTone: toneWarning, BlockingStep: 3,
			}
		}
		return appSummary{
			Tone: toneWarning, Badge: "恢复中", HeroTitle: "正在自动恢复 VPN 隧道…",
			Description: "检测到隧道异常，已暂时挂起代理转发并尝试重新建立连接。",
			ProxyBadge:  "恢复中", ProxyTone: toneWarning, BlockingStep: 3,
		}
	}

	nodeTitle := d.Status.VPN.Node
	if nodeTitle == "" {
		nodeTitle = "当前节点未确认"
	}
	modeSuffix := ""
	if m := modeName(d.Status.VPN.Mode); m != "" {
		modeSuffix = " · " + m
	}

	switch d.Status.VPN.Status {
	case "connected":
		if !d.Status.DesiredConnected {
			return appSummary{
				Tone: toneWarning, Badge: "代理已暂停", HeroTitle: "代理转发已暂停",
				Description: "已停止代理转发，本地端口不再将流量送入飞连隧道；可随时重新连接。",
				ProxyBadge:  "已暂停", ProxyTone: toneWarning, BlockingStep: 3,
			}
		}
		if d.Status.Health == "unhealthy" {
			return appSummary{
				Tone: toneDanger, Badge: "连接异常", HeroTitle: nodeTitle + modeSuffix,
				Description: "隧道已连接但健康探测失败，请检查网络状况或尝试重新连接。",
				ProxyBadge:  "探测异常", ProxyTone: toneDanger, BlockingStep: 3,
			}
		}
		return appSummary{
			Tone: toneSuccess, Badge: "已连接", HeroTitle: nodeTitle + modeSuffix,
			Description: "本地 SOCKS5 / HTTP 代理正在通过飞连隧道正常转发内网流量。",
			Forwarding:  true, ProxyBadge: "转发中", ProxyTone: toneSuccess, BlockingStep: 0,
		}
	case "connecting":
		return appSummary{
			Tone: toneAccent, Badge: "连接中", HeroTitle: "正在连接 VPN 节点…",
			Description: "正在建立飞连加密隧道，完成后本地代理将自动开始转发。",
			ProxyBadge:  "连接中", ProxyTone: toneAccent, BlockingStep: 3,
		}
	case "disconnecting":
		return appSummary{
			Tone: toneWarning, Badge: "断开中", HeroTitle: "正在断开 VPN 隧道…",
			Description: "正在关闭现有代理转发并释放隧道连接。",
			ProxyBadge:  "断开中", ProxyTone: toneWarning, BlockingStep: 3,
		}
	case "reasserting":
		return appSummary{
			Tone: toneWarning, Badge: "恢复中", HeroTitle: "正在重建 VPN 隧道…",
			Description: "网络发生变化，飞连服务正在重新协商隧道连接。",
			ProxyBadge:  "恢复中", ProxyTone: toneWarning, BlockingStep: 3,
		}
	case "disconnected":
		return appSummary{
			Tone: toneNeutral, Badge: "已断开", HeroTitle: "VPN 未连接",
			Description: "账号已登录。选择节点并连接后，本机代理端口即可开始转发内网流量。",
			ProxyBadge:  "未转发", ProxyTone: toneNeutral, BlockingStep: 3,
		}
	default:
		return appSummary{
			Tone: toneNeutral, Badge: "状态未知", HeroTitle: "VPN 状态未知",
			Description: "尚未获取到有效隧道状态，请点击刷新或前往「日志与诊断」排查。",
			ProxyBadge:  "未知", ProxyTone: toneNeutral, BlockingStep: 3,
		}
	}
}

func headline(d *desktop.Snapshot) string {
	return summarize(d).Badge
}

// updateState holds reactive state for the desktop self-updater.
type updateState struct {
	Status         string // "idle", "checking", "up_to_date", "available", "downloading", "verifying", "extracting", "installing", "ready", "error"
	CurrentVersion string
	Release        *desktop.ReleaseInfo
	Progress       float64
	Downloaded     int64
	Total          int64
	Message        string
	CanSelfInstall bool
	CheckedAt      time.Time
}

func (u updateState) inProgress() bool {
	switch u.Status {
	case "checking", "downloading", "verifying", "extracting", "installing":
		return true
	default:
		return false
	}
}

func (u updateState) hasUpdate() bool {
	return u.Release != nil && desktop.CompareVersion(u.Release.Version, u.CurrentVersion) > 0
}

func formatBytes(b int64) string {
	const (
		kiB = 1024
		miB = 1024 * kiB
		giB = 1024 * miB
	)
	switch {
	case b >= giB:
		return fmt.Sprintf("%.2f GiB", float64(b)/giB)
	case b >= miB:
		return fmt.Sprintf("%.1f MiB", float64(b)/miB)
	case b >= kiB:
		return fmt.Sprintf("%.0f KiB", float64(b)/kiB)
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func delayTone(ms int32) statusTone {
	switch {
	case ms <= 0:
		return toneNeutral
	case ms < 60:
		return toneSuccess
	case ms < 160:
		return toneWarning
	default:
		return toneDanger
	}
}

func containerStateInfo(state string) (statusTone, string) {
	switch state {
	case "running":
		return toneSuccess, "运行中"
	case "stopped":
		return toneNeutral, "已停止"
	case "missing":
		return toneWarning, "未安装"
	case "restarting":
		return toneWarning, "重启中"
	case "conflict":
		return toneDanger, "冲突"
	case "unavailable":
		return toneDanger, "引擎不可用"
	default:
		return toneNeutral, "检查中"
	}
}

// canReconnect reports whether a quick "重新连接" action makes sense for the current status.
func canReconnect(st api.Status) bool {
	if st.Login != "logged_in" {
		return false
	}
	// If a node is configured or VPN is currently connected/paused/unhealthy, reconnect is valid.
	if st.Config.Node.Name != "" || st.VPN.Status == "connected" {
		return true
	}
	return false
}

// canDisconnect reports whether a "断开 VPN" action makes sense right now.
func canDisconnect(st api.Status) bool {
	if st.Login != "logged_in" {
		return false
	}
	switch st.VPN.Status {
	case "connected", "connecting", "reasserting":
		return st.DesiredConnected || st.Recovering || st.VPN.Status == "connecting"
	default:
		return false
	}
}

func curlSnippet(p desktop.Ports, domain string) string {
	port := p.SOCKS
	if port == 0 {
		port = 1080
	}
	host := strings.TrimSpace(domain)
	if host == "" {
		host = "intranet.example.com"
	}
	return fmt.Sprintf("curl --proxy socks5h://127.0.0.1:%d https://%s/", port, host)
}
