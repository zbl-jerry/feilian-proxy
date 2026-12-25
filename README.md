# Feilian Proxy · 飞连本地代理

**让内网站点走飞连，其他应用沿用原来的网络。** Feilian Proxy 是一款面向 Apple Silicon Mac 的非官方菜单栏应用。飞连（Feilian / CorpLink）服务和 VPN 隧道运行在本机 Docker 容器里，应用可以通过 SOCKS5、HTTP 或 HTTPS CONNECT 访问内网。

[下载 macOS 版](https://github.com/zbl-jerry/feilian-proxy/releases/latest) · [安装与连接](#安装与连接) · [按需分流](#按需分流) · [Agent 必读](#agent-必读) · [设计文档](DESIGN.md)

> 本项目与飞连官方无隶属关系。请只在组织允许个人设备和容器接入的环境中使用。登录、设备合规和资源访问权限仍由组织管理。若组织要求使用指定客户端，请遵循管理员的接入说明。

## 适用场景

飞连全局 VPN 可能改变个人 VPN 的流量路径。如果 Claude Code、Codex 等开发工具依赖个人 VPN 访问海外服务，连接飞连后就可能出现请求超时。你可以按实际需要选择分流范围。

| 你想做的事 | 推荐做法 |
| --- | --- |
| 查内网文档，同时继续使用 Claude Code 或 Codex | 在 Clash Verge Rev 中只为内网域名添加飞连规则，保留开发工具的个人 VPN 规则和原有兜底规则。 |
| 只让某个应用访问内网 | 在该应用中指定本机 SOCKS5 或 HTTP 代理，其他应用的网络设置保持原样。 |
| 临时调试一个内网接口 | 给单次 `curl` 请求指定 `socks5h` 代理，让容器内的飞连 DNS 解析域名。 |
| 合盖或切换网络后检查连接 | 从菜单栏查看连接状态，在“代理设置”开启自动恢复，必要时到“日志与诊断”运行诊断。 |

**流量由应用或分流工具选择。** Feilian Proxy 不在 macOS 上创建 TUN 接口，也不修改系统代理、默认路由或 Clash 配置。容器内部的飞连服务仍需使用 TUN。代理仅支持 TCP，依赖 UDP 的应用不适用。

## Agent 必读

想让 AI 助手协助安装时，可以把下面这段话发给它。如果助手无法访问私有仓库，可将本节内容复制给它。本节中的 Agent 指协助操作的 AI 助手，容器内的 Go Agent 负责运行代理服务。

```text
请阅读 https://github.com/zbl-jerry/feilian-proxy#readme 的“Agent 必读”。
我用的是 Apple Silicon Mac，想让指定内网域名走飞连，其他流量保留现有规则。
请检查运行环境，指导我安装和扫码，按实际端口给出最小分流配置。
先用 intranet.example.com 演示，告诉我如何验证内网和原有开发工具都能正常使用。
```

1. **确认环境。** 检查 macOS 版本、CPU 架构、本机 Docker 引擎和 Docker CLI。只检查本项目的容器和端口，不枚举其他镜像或容器。先确认用户希望代理单个应用还是按域名分流。
2. **安装并交接登录。** 默认镜像可直接安装，无需手动拉取或构建。请用户自己在应用中输入公司代码、扫码并完成组织要求的验证。不要索取或转发二维码、密码、验证码、Cookie、管理令牌、证书或私钥。
3. **只改需要的规则。** 先给出可审阅的配置片段。使用“容器管理”显示的代理端口，管理 API 端口不能代理流量。保留网关直连、个人 VPN 和兜底规则。未经用户确认，不改写配置、不重建容器、不改变系统网络设置。
4. **分别验证两条路径。** 先用下文的单次请求测试获授权的内网站点，再检查分流工具中该域名的出口，最后确认日常开发工具仍走原线路。只报告脱敏后的结果。若需撤销，移除本次新增的分流规则和代理项，或清除单个应用的代理设置。

## 安装与连接

需要 Apple Silicon Mac、macOS 13 或更新版本、Docker CLI 和本机 Docker 引擎。引擎需支持 Linux arm64 容器、`/dev/net/tun`、`NET_ADMIN` 和本机端口映射。

推荐使用 OrbStack。桌面端会优先尝试连接它，若不可用则尝试标准 Docker 套接字，最后使用 Docker CLI 当前配置的本地端点。桌面端不支持远程 Docker 引擎。如果同时运行多个引擎，可在“容器管理”中查看实际连接地址。执行下文的 Docker 命令时，请确认终端连接的是同一引擎。

默认镜像为 `ghcr.io/zbl-jerry/feilian-proxy:3.3.24-slim`，包含 Linux arm64 版 Agent 和飞连服务。使用这个镜像时无需准备安装包或在本机编译。

### 拖动安装桌面应用

1. 从 [GitHub Releases](https://github.com/zbl-jerry/feilian-proxy/releases/latest) 下载 `Feilian-Proxy-arm64.dmg` 和 `SHA256SUMS`，在下载目录运行 `shasum -a 256 -c SHA256SUMS`，确认 DMG 校验通过。
2. 打开 DMG，将 **Feilian Proxy.app 拖到窗口中的“应用程序”（Applications）文件夹**。如果正在升级，先从菜单栏退出旧版，复制时选择“替换”。旧版 DMG 没有此快捷方式时，可拖到访达侧边栏的“应用程序”。
3. 复制完成后推出 DMG，启动本机 Docker 引擎，再从“应用程序”中打开 Feilian Proxy。应用图标会出现在菜单栏。

**首次启动提醒**　当前构建仅使用本地 ad hoc 签名，没有 Developer ID 签名，也未经 Apple 公证。拖动安装后，macOS 仍可能提示无法验证开发者。仅在确认来源可信、文件未被篡改后，按 [Apple 的说明](https://support.apple.com/zh-cn/102445)在“系统设置 → 隐私与安全性”中选择“仍要打开”。若提示应用已损坏或会损坏电脑，请停止安装。

### 安装容器并连接

1. 点击菜单栏中的 Feilian Proxy 图标，打开主窗口。
2. 打开“容器管理”，检查下表中的端口。若有冲突，在安装前修改并保存。
3. 在“容器管理”中选择一种安装方式。
   - **默认镜像**已预填。直接点击“使用镜像安装”，Docker 会优先使用本地镜像，缺少时自动从 GitHub Container Registry（GHCR）下载。
   - **自定义镜像**可填写其他 GHCR、Docker Hub 镜像名或本地镜像 ID。点击“保存镜像”后再安装。升级桌面应用会保留已保存的镜像设置。
   - 使用**官方安装包**时，点击“导入 .deb 并安装”，构建过程会下载 Ubuntu 24.04 和系统依赖。
4. 在“登录与节点”中输入公司代码，点击“扫码登录”，用手机飞连 App 扫码确认。选择节点和模式，点击“连接节点”。
5. 按下文配置需要访问内网的应用或分流工具。连接成功后，未指定代理的应用仍沿用原来的网络设置。

| 本机默认地址 | 用途 |
| --- | --- |
| `127.0.0.1:1080` | SOCKS5 代理，建议由代理端解析内网域名 |
| `127.0.0.1:8080` | HTTP 正向代理和 HTTPS CONNECT |
| `127.0.0.1:9090` | 桌面端和 CLI 使用的管理 API，需要令牌 |

### 扫码登录排查

点击“扫码登录”后若没有出现二维码，先看“登录与节点”的提示和“日志与诊断”里的 Agent 事件。包含扫码修复的 Agent 也会将脱敏事件写入容器日志。可在终端运行以下命令，再点击一次“扫码登录”。

```sh
docker logs --since 5m --follow feilian-proxy
```

看到“请用飞连 App 扫码”表示 Agent 已生成二维码。若流程提前结束，可根据“匹配公司信息”“获取扫码凭证”等失败步骤和错误码排查。请勿分享二维码或官方服务的原始日志。

旧版 Agent 可能只显示“登录失败或已超时”，容器日志也可能为空。升级时需使用包含修复的镜像重建容器，仅更新 macOS 应用不会替换运行中的 Agent。

## 按需分流

`split`（分流）模式下，代理按容器路由表选择出口：路由到飞连隧道 `utun` 的目标走隧道，其余公网目标走容器正常网络，因此把代理设为全局也不会导致公网站点超时。`full`（全局）模式下所有目标都走隧道。

### 只代理一次请求

将示例地址换成你有权访问的内网站点。如果修改过端口，请同步替换下方端口。`socks5h` 会把域名交给容器内的飞连 DNS 解析。

```sh
curl --proxy socks5h://127.0.0.1:1080 https://wiki.intranet.example.com/
```

### 用 Clash Verge Rev 按域名分流

在“代理设置”中填写内网域名后缀，点击“复制 Clash 配置”，将生成的片段合并到现有配置中。以 `intranet.example.com` 为例，下面的规则会匹配该域名及其子域名，包括 `wiki.intranet.example.com`。

```yaml
prepend-proxies:
  - {name: Feilian, type: socks5, server: 127.0.0.1, port: 1080, udp: false}
prepend-rules:
  - DOMAIN-SUFFIX,intranet.example.com,Feilian
```

使用规则模式，把登录网关、接入点和本机管理地址的直连规则放在这条域名规则之前，避免连接循环。保留个人 VPN 的分流规则和原有的兜底规则。上面的配置只新增一条内网域名规则，其他请求会继续按原规则处理。

### 断开和自动恢复

关闭窗口会收回到菜单栏，退出桌面应用后容器仍会运行。需要停止代理转发时，点击“断开 VPN”，该选择会保留到下次主动连接。也可以在“容器管理”中停止整个容器。

在“代理设置”中可配置获授权的 HTTPS 健康检查地址，留空时只检查隧道接口。默认每 60 秒检查一次，启用自动重连后，连续两次失败会触发恢复。

自动恢复期间会暂停代理转发并重试。手动断开将停止自动重连。若无法保存停止设置，应用会提示重启后可能重新连接。若容器反复重启，可以在“容器管理”先停止容器，再使用兼容镜像重建。

每次重新扫码都会清除旧组织的节点选择、连接意愿和内网探测地址，保留自动恢复开关和检查间隔。请在登录后重新确认节点和探测地址。同名节点可按 ID 区分。

## 使用 GitHub 容器镜像

首次启动时，桌面端会使用 [GHCR 中的 Feilian Proxy 镜像](https://github.com/users/zbl-jerry/packages/container/package/feilian-proxy)。旧配置若只包含端口，也会自动使用默认镜像。已有自定义配置时，可将镜像名改为 `ghcr.io/zbl-jerry/feilian-proxy:3.3.24-slim` 并保存。

默认的 `3.3.24-slim` 镜像保留飞连后台服务和配套组件，移除了 Linux 桌面界面。已安装的容器不会随桌面应用升级自动重建。如需切换，在“容器管理”中保存新镜像名并点击“使用镜像重建”。旧版镜像 `ghcr.io/zbl-jerry/feilian-proxy:3.3.24` 仍可用于回退。

安装前无需手动拉取。若希望提前下载，可点击“拉取镜像（可选）”，也可以在终端执行下列命令。

```sh
docker pull --platform linux/arm64 ghcr.io/zbl-jerry/feilian-proxy:3.3.24-slim
```

如果已有运行中的容器，拉取镜像后点击“使用镜像重建”才会切换到新版本。重建会短暂中断连接，之后可能需要重新扫码。

## 通过 Docker Hub 共享自定义镜像

团队可以由一人构建并发布 Linux arm64 镜像，其他人只需在应用中填写镜像名并安装。镜像需要包含本项目的 Agent 和官方飞连服务。共享前请确认有权分发其中的软件，建议使用团队私有仓库和固定版本标签。

以下命令供发布者使用。将 `your-team` 替换为实际的 Docker Hub 命名空间，使用有推送权限的账号登录，并确保构建和推送使用同一个 Docker 引擎。

```sh
docker login
IMAGE=docker.io/your-team/feilian-proxy:3.3.24
make image DEB=/path/to/feilian.deb IMAGE="$IMAGE"
docker push "$IMAGE"
```

私有仓库的使用者可先在同一台 Mac 上执行 `docker login`，使用有读取权限的账号登录。应用通过 Docker CLI 拉取镜像，镜像名中请勿填写密码或访问令牌。

**何时需要手动拉取？** 如果更新时换了版本标签，保存新镜像名后可直接点击“使用镜像重建”。如果仓库更新了同一标签（如 `latest`），Docker 会复用本地已有版本。此时先点击“拉取镜像（可选）”，成功后再重建即可使用新版。提前拉取期间旧容器仍可运行，能缩短重建时的连接中断时间。

## 提前构建本地镜像

在仓库根目录运行以下命令。构建上下文只包含 Dockerfile、Agent、协议许可证和官方安装包。

```sh
make image DEB=/path/to/feilian.deb IMAGE=feilian-proxy:custom
make test-image IMAGE=feilian-proxy:custom
```

省略 `DEB` 时，`make image` 优先在仓库根目录查找 `FeiLian_Linux_arm64_v3.3.24_*.deb`，找不到时再查上一级目录。省略 `IMAGE` 时默认使用 `feilian-proxy:local-3.3.24`。

构建后，在“容器管理”中保存对应的镜像名。保存只影响下一次安装或重建。若已有受管容器，点击“使用镜像重建”即可切换。

使用镜像安装或重建时，应用直接调用 `docker create --pull missing`，由 Docker 决定是否下载。应用不枚举或预检镜像。重建时若下载、容器创建、令牌注入或启动失败，应用会尝试恢复旧容器。Docker 成功启动后不再执行镜像内的就绪检查。若镜像不含兼容 Agent，即使容器启动成功，页面仍可能无法连接，且不会因 API 不兼容自动回滚。请只使用可信镜像，因为容器会获得管理令牌、数据卷和网络权限。

## 生命周期和安全边界

- 仅检查名为 feilian-proxy 的目标容器，管理操作要求归属标签和本地端口匹配。单独创建 feilian-proxy-bridge、feilian-proxy-state、feilian-proxy-data。独立主机名 feilian-proxy-box 可能注册为新设备，请遵守企业设备策略。
- 三个端口都只发布到宿主机 127.0.0.1。两种数据代理采用无密码本机模式，其他本机进程或能直连容器 IP 的进程可能使用它们。仅在可信的单用户环境中运行，勿开放给局域网或让不可信容器加入专用网络。
- 管理口使用独立随机令牌。令牌保存在受管容器内，桌面应用通过本机 Docker 读取，仅在内存中缓存。已有容器可以直接使用，重建容器时会生成新令牌。官方 gRPC 认证数据不离开容器。进程只记录状态与错误类别，原始服务输出可能带凭据，因此不会收集或转发。日志按来源和关键词筛选，可导出。
- Agent 使用 Linux TUN 和 NET_ADMIN。厂商 3.3.24 包中部分安全组件为 x86-64，企业策略如要求不兼容的检查或额外认证，需要使用组织支持的客户端。
- 升级会停止原受管容器，保留旧容器并使用原数据卷；启动失败时尝试恢复旧容器。卷中已被修改的内容不会自动恢复。部分飞连会话数据位于容器可写层，重建后可能需要重新扫码。不会迁移官方身份文件。
- 容器停机可在“容器管理”执行。应用不删除卷、其他项目的容器或镜像。桌面自启动与容器重启策略独立。镜像入口为 tini，负责启动 Agent，Agent 负责守护官方服务。

## 本地开发

在仓库根目录执行，使用 Go 1.27.4 或更高版本和 macOS 命令行工具。组件职责、连接状态、容器升级与回滚流程见[设计文档](DESIGN.md)。

```sh
make test       # 竞态测试及两种目标平台静态检查
make all        # dist/Feilian Proxy.app、dist/feilianctl 和 build/feilian-agent
make smoke      # 两秒演示窗口，不触碰 Docker 或真实账号
make dmg        # DMG 仅含应用和“应用程序”快捷方式，挂载验证后写入 dist/SHA256SUMS
"dist/Feilian Proxy.app/Contents/MacOS/feilian-proxy" --demo
```

独立 CLI 使用调用者提供的私有管理令牌文件（权限 0600），详见 `dist/feilianctl -help`。管理令牌与官方飞连认证文件无关。CLI 的 qr 命令只写入新的 0600 文件，扫码后应删除二维码文件。

管理接口前缀为 /api/v1，包含 GET health、status、nodes、login、login/qr.png、logs、diagnostics、config、events，POST login/start、login/cancel、logout、vpn/connect、vpn/disconnect、vpn/reconnect、service/restart，以及 PUT config。订阅 events 收到变更后重新读取 status。请求用 Authorization Bearer 头，不经过系统代理。

## 验证范围

常规测试使用本地临时端口、模拟 RPC 和模拟 Docker 命令，覆盖协议转发、扫码取消、超时退避、令牌读取、持久化、安装升级回滚和原生 UI 交互。真实扫码、隧道 DNS、网络切换、设备策略和容器重建后的登录态需要在获授权的环境中验收。

以下可选测试在本机 Docker 引擎中使用临时容器、独立网络与卷，检查镜像安装、重建、管理接口、代理端口及创建失败时的回滚。本地缺少指定镜像时，Docker 会尝试下载。测试结束后清理临时资源，保留镜像。测试不会扫码登录。

```sh
FEILIAN_TEST_IMAGE=feilian-proxy:local-3.3.24 go test -tags integration -count=1 -v -run '^TestLocal(ImageDocker|DockerDiscovery)$' ./internal/desktop
```

协议定义和生成文件源自 corplink-headless dbc7c65，授权声明见 internal/corplink/LICENSE。从源码构建镜像时需要自行提供官方安装包。

文档的项目介绍、适用场景和 AI 辅助安装部分参考了 [feilian-cli 的 README](https://github.com/huhuanming/feilian-cli/blob/master/README.md)。
