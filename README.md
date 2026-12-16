# Feilian Proxy

Feilian Proxy 把飞连 VPN 变成个人 Mac 上的 **SOCKS5 和 HTTP 代理**，让你可以只把访问内网的请求交给飞连。

## 为什么需要智能分流

在个人电脑上开启飞连全局 VPN 后，原本经个人 VPN 访问海外服务的流量也可能被飞连接管。如果你的 Claude Code、Codex 等开发工具依赖这条线路，连接飞连后就可能遇到请求超时或无法连接的问题。

Feilian Proxy 将飞连服务和 VPN 隧道放在 OrbStack 的 Linux 容器里。你可以在 Clash 等工具中按域名分流，让内网站点走飞连，开发工具继续沿用个人 VPN 的规则。

| 访问目标 | 分流规则示例 | 网络出口 |
| --- | --- | --- |
| 公司内网站点 | 匹配指定的内网域名后缀 | Feilian Proxy → 飞连 VPN |
| Claude Code、Codex | 保留已有的开发工具规则 | 个人 VPN |
| 其他网站 | 继续匹配原有规则 | 直连或其他代理 |

分流由应用或代理客户端的规则决定。Feilian Proxy 不会在 macOS 上创建 TUN 接口，也不会修改系统代理、默认路由或 Clash 配置。请仅在组织允许个人设备接入的环境中使用。项目只支持 TCP，暂不支持 UDP。

## 安装与连接

需要 Apple Silicon Mac、macOS 13 或更新版本、OrbStack 和 Docker CLI。请自行准备可信的本地镜像，或官方飞连 Linux arm64 3.3.24 r10013 安装包。应用不附带镜像和安装包。

1. 启动 OrbStack。将 `Feilian Proxy.app` 复制到“应用程序”并打开。从源码构建可参考[本地开发](#本地开发)。当前构建采用本地 ad hoc 签名，未公证。
2. 打开“容器管理”，检查下表中的端口。若有冲突，在安装前修改并保存。
3. 选择一种安装方式。已有镜像时，填写本地名称或 ID，例如 `feilian-proxy:local-3.3.24`，点击“保存镜像”和“使用镜像安装”。有安装包时，点击“导入 .deb 并安装”，构建过程会下载 Ubuntu 24.04 和系统依赖。
4. 在“登录与节点”中输入公司代码，用手机飞连 App 扫码。选择节点和模式后连接。
5. 按下文配置需要访问内网的应用或分流工具。连接成功后，未指定代理的应用仍沿用原来的网络设置。

| 本机默认地址 | 用途 |
| --- | --- |
| `127.0.0.1:1080` | SOCKS5 代理，建议由代理端解析内网域名 |
| `127.0.0.1:8080` | HTTP 正向代理和 HTTPS CONNECT |
| `127.0.0.1:9090` | 桌面端和 CLI 使用的管理 API，需要令牌 |

## 按需分流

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

关闭窗口会收回到菜单栏，退出桌面应用后容器仍会运行。需要停止代理转发时，点击“断开”，该选择会保留到下次主动连接。也可以在“容器管理”中停止整个容器。

在“代理设置”中可配置获授权的 HTTPS 健康检查地址，留空时只检查隧道接口。默认每 60 秒检查一次，启用自动重连后，连续两次失败会触发恢复。

## 提前构建本地镜像

在仓库根目录运行以下命令。构建上下文只有 Dockerfile、Agent 和安装包。

```sh
make image DEB=/path/to/feilian.deb IMAGE=feilian-proxy:custom
```

省略 `DEB` 时，`make image` 优先在仓库根目录查找 `FeiLian_Linux_arm64_v3.3.24_*.deb`，找不到时再查上一级目录。省略 `IMAGE` 时默认使用 `feilian-proxy:local-3.3.24`。

构建后，在“容器管理”中保存对应的镜像名。保存只影响下一次安装或重建。若已有受管容器，点击“使用镜像重建”即可切换。

应用将已保存的引用直接交给 OrbStack 的 `docker create --pull never`，不会列举、检查、构建或拉取所选镜像。容器创建、令牌注入或启动命令失败时，应用尝试恢复旧容器。Docker 成功启动后不再执行镜像内的就绪检查。若镜像不含兼容 Agent，即使容器启动成功，页面仍可能无法连接，且不会因 API 不兼容自动回滚。请只使用可信镜像，因为容器会获得管理令牌、数据卷和网络权限。

## 生命周期和安全边界

- 仅检查名为 feilian-proxy 的目标容器，管理操作要求归属标签和本地端口匹配。单独创建 feilian-proxy-bridge、feilian-proxy-state、feilian-proxy-data。独立主机名 feilian-proxy-box 可能注册为新设备，请遵守企业设备策略。
- 三个端口都只发布到宿主机 127.0.0.1。两种数据代理采用无密码本机模式，其他本机进程或能直连容器 IP 的进程可能使用它们。仅在可信的单用户环境中运行，勿开放给局域网或让不可信容器加入专用网络。
- 管理口需要独立随机令牌，Mac 端存于钥匙串，容器端通过受限文件注入。官方 gRPC 认证数据不离开容器。进程只记录状态与错误类别，原始服务输出可能带凭据，因此不会收集或转发。日志按来源和关键词筛选，可导出。
- Agent 使用 Linux TUN 和 NET_ADMIN。厂商 3.3.24 包中部分安全组件为 x86-64，企业策略如要求不兼容的检查或额外认证，需要使用组织支持的客户端。
- 升级会停止原受管容器，保留旧容器并使用原数据卷；启动失败时尝试恢复旧容器。卷中已被修改的内容不会自动恢复。部分飞连会话数据位于容器可写层，重建后可能需要重新扫码。不会迁移官方身份文件。
- 容器停机可在“容器管理”执行。应用不删除卷、其他项目的容器或镜像。桌面自启动与容器重启策略独立。镜像入口为 tini，负责启动 Agent，Agent 负责守护官方服务。

## 本地开发

在仓库根目录执行，使用 Go 1.27.4 或更高版本和 macOS 命令行工具。组件职责、连接状态、容器升级与回滚流程见[设计文档](DESIGN.md)。

```sh
make test       # 竞态测试及两种目标平台静态检查
make all        # dist/Feilian Proxy.app、dist/feilianctl 和 build/feilian-agent
make smoke      # 两秒演示窗口，不触碰 Docker 或真实账号
make dmg        # 生成并验证 dist/Feilian-Proxy-arm64.dmg
"dist/Feilian Proxy.app/Contents/MacOS/feilian-proxy" --demo
```

独立 CLI 使用调用者提供的私有管理令牌文件（权限 0600），详见 `dist/feilianctl -help`。管理令牌与官方飞连认证文件无关。CLI 的 qr 命令只写入新的 0600 文件，扫码后应删除二维码文件。

管理接口前缀为 /api/v1，包含 GET health、status、nodes、login、login/qr.png、logs、diagnostics、config、events，POST login/start、login/cancel、logout、vpn/connect、vpn/disconnect、vpn/reconnect、service/restart，以及 PUT config。订阅 events 收到变更后重新读取 status。请求用 Authorization Bearer 头，不经过系统代理。

## 验证范围

常规测试使用本地临时端口、模拟 RPC、模拟 Docker 命令与内存钥匙串，覆盖协议转发、扫码取消、超时退避、持久化、安装升级回滚和原生 UI 交互。真实扫码、隧道 DNS、网络切换、设备策略和容器重建后的登录态需要在获授权的环境中验收。

以下可选测试在 OrbStack 中使用临时容器、独立网络与卷，检查本地镜像安装、重建、管理接口、代理端口及镜像缺失时的回滚。测试结束后清理临时资源，保留镜像。测试不会扫码登录。

```sh
FEILIAN_TEST_IMAGE=feilian-proxy:local-3.3.24 go test -tags integration -count=1 -v -run '^TestLocalImageOrbStack$' ./internal/desktop
```

协议定义和生成文件源自 corplink-headless dbc7c65，授权声明见 internal/corplink/LICENSE。官方客户端需由使用者另行提供。
