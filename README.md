# FluBox

Linux 多协议代理服务管理工具，采用 Go 静态单二进制（`CGO_ENABLED=0`），支持 systemd 与 Alpine/OpenRC（仅 Linux AMD64）。每次配置变更先校验再原子提交，重启失败自动回滚。

当前版本：`2.0.0` · Alpine 说明见 [alpine/README.md](alpine/README.md)

## 安装

FluBox 2.0 使用独立的配置目录和服务 `flubox-xray`。按全新安装处理，不自动迁移旧配置、证书、备份或用量。已有部署请先备份，并避免两套服务占用相同端口。

### 私有仓库

在已登录 GitHub CLI 的机器上，从空目录下载管理程序、校验清单和配套改版核心。

```sh
gh release download v2.0.0 -R nulleaf/flubox -p flubox-linux-amd64 -p SHA256SUMS
gh release download xray-scoped-v26.6.27-r3 -R nulleaf/flubox -p xray-linux-amd64
```

将三个文件放到 Linux AMD64 服务器的同一目录，以 root 运行以下命令。安装时会校验改版核心的 SHA-256 和版本标识。缺少地理数据时单独下载并校验 GeoIP 和 GeoSite 文件。Alpine 请先安装 ca-certificates、curl、unzip 和 iproute2。

```sh
grep '  flubox-linux-amd64$' SHA256SUMS | sha256sum -c - &&
chmod 755 flubox-linux-amd64 &&
FLUBOX_CORE_FILE="$PWD/xray-linux-amd64" ./flubox-linux-amd64 install
```

完成后运行 `flubox`。更新时使用同一版本对应的程序和配套核心重复上述步骤。安装、修复与更新均只接受项目固定的改版核心。

### 可匿名访问仓库时的在线安装

```bash
# 通用 Linux（systemd，需要 root）
curl -fsSL https://raw.githubusercontent.com/nulleaf/flubox/main/install.sh | sudo bash
```

```sh
# Alpine Linux（OpenRC）
wget -qO- https://raw.githubusercontent.com/nulleaf/flubox/main/alpine/install.sh | sh
```

## 核心特性

- **协议支持**：VLESS（RAW / XHTTP + REALITY/TLS、WebSocket + TLS）、AnyTLS（内置 `sing-anytls` 前端）、NaiveProxy（HTTPS / HTTP/2）、SS2022（内置 Go HTTP 混淆中继）、Hysteria2（原生 QUIC + UDP 端口跳跃/限速）、Tsubasa v2、SOCKS5、HTTP
- **出站与分流**：SOCKS5/HTTP 出站、本机 IPv4/IPv6、双栈 IPv6 优先 / IPv4 回退、入站与用户级域名分流、域名模板库
- **证书管理**：Let's Encrypt 自动签发与每 6 小时自动续期检查（Cloudflare DNS / HTTP / Webroot / nginx / 手动 DNS / IP 证书）、PEM 导入
- **流量与运维**：按用户流量统计与月度配额（Linux `amd64` 配套核心 [`xray-scoped`](https://github.com/nulleaf/flubox/releases/tag/xray-scoped-v26.6.27-r3) 支持跨入站同名账号独立计量）、`tar.gz` 备份恢复、BBR 开关与安全卸载

在「流量限制 → 3) 设置默认流量重置时间」中，按服务器本地时间填写主机每月结算日（1–31）和时间（HH:MM）。默认每月 1 日 00:00 重置，短月取当月最后一天。修改时保留本期已用流量，适用于不限额用户和新建额度。已有额度仍按各自的时间重置，可在「管理用户额度」中单独修改。

### NaiveProxy

选择 `3) NaiveProxy`，使用与连接域名匹配的可信 TLS 证书，放行所选 TCP 端口。支持 `naive+https://` 的客户端可直接导入分享链接。官方命令行客户端的 `proxy` 字段使用 `https://用户名:密码@域名:端口`，用户名和密码中的特殊字符须按 URL 规则编码。修改用户名或密码后需更新客户端配置。

新增 Naive 入站时，第 4 步选择网站模式，第 5 步创建初始用户。输入 `1` 直接使用内置网页，输入 `2` 后填写网站后端地址。已有入站可在「修改入站信息 → 网站设置」中切换。旧配置默认使用内置网页。

- **内置默认网页**：随程序打包的「山野小记 · 山间一日」多页面纯静态站（含独立 CSS/JS、4 幅矢量 SVG 图版、行记/图志/关于子页、自定义 404 及 `robots.txt` / `sitemap.xml` / `feed.xml`），无需网站目录或外部资源。
- **反向代理已有网站**：填写自有或获授权网站的 HTTP/HTTPS 地址，如 `http://127.0.0.1:8080` 或 `https://www.example.com`。只填源站地址，不包含凭据、路径或查询参数。后端将公开提供网站服务，请勿指向管理端口或该入站自身。后端需支持对外域名，绝对跳转和 Cookie 域名由网站配置。

普通网页支持 HTTP/1.1 和 HTTP/2。仅经过认证的 HTTPS/HTTP/2 `CONNECT` 建立代理隧道；未认证、密码错误或非 HTTP/2 的 `CONNECT` 按 Caddy `probe_resistance` 原则透传给网站层处理（反代模式转交上游源站并剥离代理凭据与填充头，内置网页模式返回 `405 Method Not Allowed` + `Allow: GET, HEAD`）。

内置前端通过 HTTP/2 CONNECT 接收 TCP 流量，并按用户转发至本机 Xray 的 VLESS 入站。无需额外安装 Caddy。暂不支持 HTTP/3 或 UDP 转发。

### Tsubasa v2

在添加入站时选择 `6) Tsubasa`，填写监听地址、UDP 端口、用户名和密码。每个入站最多支持 64 个用户，密码须各不相同。放行所选 UDP 端口即可，无需证书或另装 Mihomo。使用支持 Tsubasa v2 Streams 的客户端导入 `tsubasa://` 链接。

flubox 内置 Tsubasa 前端，启用 FEC，通过本机 VLESS 和 XUDP 将 TCP 与 UDP 流量交给 Xray。每个用户独立计量，Xray 统计不含外层握手和纠错冗余流量。

创建入站或在「修改入站信息 → 修改混淆方式」中选择无混淆或 Chrome QUIC 拟态。修改只影响新生成的分享链接和订阅，无需重启。旧节点默认为无混淆。

Yamabiko Slugger Android 3.5.8 规则模式支持通过隧道向公网 IPv4 DNS 服务器发送 UDP 53 查询。此兼容处理仅适用于未分片的 IPv4 DNS 查询，不提供通用 IP 隧道。

## 常用命令

使用 `flubox help` 查看命令索引，`flubox inbound add naive --help` 查看具体参数和示例，`flubox help all` 查看完整离线手册。另见 [非交互命令手册](CLI.md)。`--non-interactive` 禁止交互，`--json` 返回机器可读结果。支持预检的命令可先传 `--dry-run`。

```bash
flubox                                                # 交互菜单
flubox status | start | stop | restart | logs [行数]
flubox inbound  list|add|show|rename|modify|transport|cert|website|bandwidth|hopping|delete
flubox client   list|add|rename|rotate|delete
flubox outbound list|show|add|modify|local|assign|delete|inbound|user|rule|template
flubox link [标签] [用户] / flubox subscription [标签]
flubox traffic refresh / flubox traffic default-reset <日> <HH:MM>
flubox traffic user show|enable|set|usage|remove|reset
flubox cert list|issue|import|delete|renew|renew-auto|cloudflare
flubox config check|show|edit  /  flubox backup|restore  /  flubox bbr
```

## 默认路径

| 内容 | 路径 |
| --- | --- |
| Xray 核心 / 快捷命令 | `/usr/local/lib/flubox/xray` · `/usr/local/sbin/flubox` |
| 配置 / 元数据 / 证书 | `/etc/flubox/config.json` · `flubox.meta.json` · `certs/` |
| 流量记录 / 备份 / 日志 | `/var/lib/flubox/traffic.json` · `/var/backups/flubox/` · `/var/log/flubox/` |

全部路径均可通过 `FLUBOX_*` 环境变量覆盖，详见 [`internal/config/paths.go`](internal/config/paths.go)。

## 许可

本项目包含 [Mihomo 的 Tsubasa 协议库](https://github.com/MetaCubeX/mihomo/tree/5b5893115515/transport/tsubasa)、[sing-anytls](https://github.com/SagerNet/sing-anytls/tree/3d7db6ab4eb1)、[sing](https://github.com/SagerNet/sing/tree/v0.8.14) 和 [sing-vmess](https://github.com/SagerNet/sing-vmess/tree/v0.2.8)，按 [GNU GPL v3 或更高版本](COPYING) 分发；对应源码与依赖许可打包于发布页的 `flubox-2.0.0.zip`。
