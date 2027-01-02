# FluBox 非交互命令

直接用 `flubox help all` 读取完整内置帮助。按需查询可用 `flubox help inbound add naive` 或 `flubox traffic user usage --help`，追加 `--json` 可读取结果中的 `output`。

适用于 FluBox v2.0.0。先运行 `flubox inbound --help` 确认实际安装版本支持 `inbound website`。

## 给自动化工具的约定

1. 先用 `flubox inbound list --json` 确认入站标签、协议和端口。可用 `flubox client list <标签> --json` 查用户名。列表不会输出用户密码。
2. 写操作前可运行 `flubox backup`。用 `--non-interactive` 禁止交互，缺少必要信息会返回非零退出码。原有无参数菜单和向导继续可用。
3. `--json` 同时开启非交互模式，结果含 `dryRun`、`ok`、`code`、`output`、`error`。列表、流量快照等提供 `data`。判断结果要看退出码和 `ok`。分享链接、订阅、配置详情、用户凭据和部分新增命令的输出含敏感信息，避免公开或写入日志。
4. `--dry-run` 支持已有配置上的 `inbound add/modify/transport/cert/website/hopping/bandwidth`、`client add`、`outbound add/modify`。只构造和校验配置及元数据，有本地核心时调用其配置检查，不提交、不启动服务。不会检查远程站点可用性。其他操作带此参数会拒绝执行。自动分配的端口、名称和随机凭据在正式执行时重新生成。
5. 仅在确认目标后对明确支持的命令使用 `--yes`。不要把控制台菜单编号写进脚本。运行后用查询命令复核。需要密码时传 `--password-file 文件`，或用 `--password-file -` 从标准输入读一行，文件建议仅所有者可读。

## 入站、用户与网站

以下是独立示例。标签、证书标识和地址替换为本机实际值。TLS 入站的客户端域名由证书决定，监听地址没有唯一匹配时传 `--address 本机IP`。多域名或通配符证书用 `--sni 具体域名`。也可将 `--cert 标识` 换成 `--cert-file 证书路径 --key-file 私钥路径`。

```bash
flubox inbound add naive --tag blog --cert example.org --port 2053 --user alice --website builtin
flubox inbound website blog show
flubox inbound website blog https://www.example.org --dry-run
flubox inbound website blog https://www.example.org
flubox inbound website blog builtin
flubox inbound modify blog --port 8443 --dry-run
flubox inbound cert blog new-cert --sni blog.example.org
flubox client add blog bob
flubox client add blog carol --password-file /secure/client-password
flubox inbound add anytls --tag mytls --cert example.org --port 2054 --user alice
flubox inbound add hy2 --tag h2 --cert example.org --port 24443 --user alice --up 20 --down 100
flubox inbound hopping h2 30000-31000
flubox inbound hopping h2 off
flubox inbound bandwidth h2 20 100
```

- `inbound camouflage` 是 `inbound website` 的别名。Naive 网站默认内置。反代只接受自有或获授权的 HTTP(S) 源站，可带端口，不能带路径、查询、片段或凭据。
- HY2 新增时可用 `--range 30000-31000` 开启跳跃，内部端口可自动分配。新增时省略带宽表示不限，修改带宽时填 0 表示不限。
- 非 TLS 入站用 `inbound modify 标签 --address 本机IP` 修改地址，可同时指定端口。VLESS 改传输需要 `--yes`，例如 `flubox inbound transport edge --network ws --security tls --cert example.org --path /ws --yes`。
- 以下示例的 IP 是文档占位符。HTTP/SOCKS5 新增时需要密码。按协议自动生成的 UUID、密钥无需传入。

```bash
flubox inbound add vless --tag edge --address 192.0.2.1 --port 443 --user alice --network raw --security tls --cert example.org
flubox inbound add ss2022 --tag ss --address 192.0.2.1 --port 12001 --user alice --obfs off
flubox inbound add tsubasa --tag ts --address 192.0.2.1 --port 12002 --user alice --mode none
flubox inbound add http --tag web --address 192.0.2.1 --port 12003 --user alice --password-file /secure/web
flubox inbound add socks5 --tag sk --address 192.0.2.1 --port 12004 --user bob --password-file /secure/sk
```

## 迁移已用流量

```bash
flubox traffic refresh
flubox traffic user show blog --json
flubox traffic user usage blog alice 50GB --yes
flubox traffic user show blog --json
flubox traffic default-reset 1 03:00
```

`usage` 覆盖本周期已计费用量，接受 GB 数值（1 GB 按 2^30 字节，允许小数）或 0。输入最终显示的用量，不再乘以计费倍率。已设置额度的用户修改独立额度周期，未设置额度的用户修改默认周期。保留累计上下行、采集基线及重置时间，修改后同步额度封禁规则。达到额度可能立即停止该用户的访问。若提示同步失败，先查用量再刷新。原有 `traffic user reset` 仍是清零操作。默认重置时间按服务器本地时间执行，不覆盖单独配置的额度周期。

## 出站与分流模板

```bash
flubox outbound add socks5 --tag office --address proxy.example.org --port 1080 --user proxyuser --password-file /secure/proxy
flubox outbound modify office --address new.example.org --port 1081
flubox outbound list --json
flubox outbound template create docs
flubox outbound template add docs suffix example.org,example.net
flubox outbound template show docs
flubox outbound template apply blog docs office
flubox outbound template bindings blog
flubox outbound template user-apply blog alice docs office
flubox outbound template bindings blog alice
```

`outbound modify` 支持本工具创建的单服务器 HTTP/SOCKS5 代理。省略认证参数会保留原凭据，显式传 `--no-auth` 才删除认证。用 `outbound local 本机IP [回退IPv4或代理标签]` 注册本机出站，回退只适用于 IPv6 来源，依赖项目定制的 Xray 核心（见 `scripts/build-scoped-xray.sh`）。使用返回的标签配置分流。更多绑定和解除命令见 `flubox outbound --help`。

## 证书和系统

```bash
flubox cert cloudflare set admin@example.org --key-stdin < /secure/cloudflare-global-key
flubox cert cloudflare status --json
flubox cert issue example.org admin@example.org --verify cloudflare
flubox cert issue www.example.org admin@example.org --verify webroot --webroot /var/www/html
flubox bbr status
```

Cloudflare 沿用现有邮箱和 Global API Key 格式。另支持 `--verify http`。需要人工添加 TXT 的 DNS 验证继续走交互向导。已有证书强制重签、删除 Cloudflare 凭据需要明确确认。修改内核用 `bbr enable` 或 `bbr disable`，需要宿主机支持和对应权限。配置编辑器和整机卸载确认保留交互。

## 流量与协议设置

### 流量重置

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
