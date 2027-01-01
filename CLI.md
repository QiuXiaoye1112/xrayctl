# xrayctl 非交互命令

从 v1.2.6 起，直接用 `xrayctl help all` 读取完整内置帮助。按需查询可用 `xrayctl help inbound add naive` 或 `xrayctl traffic user usage --help`，追加 `--json` 可读取结果中的 `output`。

适用于 xrayctl v1.2.5 及以上版本。先运行 `xrayctl inbound --help` 确认实际安装版本支持 `inbound website`。

## 给自动化工具的约定

1. 先用 `xrayctl inbound list --json` 确认入站标签、协议和端口。可用 `xrayctl client list <标签> --json` 查用户名。列表不会输出用户密码。
2. 写操作前可运行 `xrayctl backup`。用 `--non-interactive` 禁止交互，缺少必要信息会返回非零退出码。原有无参数菜单和向导继续可用。
3. `--json` 同时开启非交互模式，结果含 `dryRun`、`ok`、`code`、`output`、`error`。列表、流量快照等提供 `data`。判断结果要看退出码和 `ok`。分享链接、订阅、配置详情、用户凭据和部分新增命令的输出含敏感信息，避免公开或写入日志。
4. `--dry-run` 支持已有配置上的 `inbound add/modify/transport/cert/website/hopping/bandwidth`、`client add`、`outbound add/modify`。只构造和校验配置及元数据，有本地核心时调用其配置检查，不提交、不启动服务。不会检查远程站点可用性。其他操作带此参数会拒绝执行。自动分配的端口、名称和随机凭据在正式执行时重新生成。
5. 仅在确认目标后对明确支持的命令使用 `--yes`。不要把控制台菜单编号写进脚本。运行后用查询命令复核。需要密码时传 `--password-file 文件`，或用 `--password-file -` 从标准输入读一行，文件建议仅所有者可读。

## 入站、用户与网站

以下是独立示例。标签、证书标识和地址替换为本机实际值。TLS 入站的客户端域名由证书决定，监听地址没有唯一匹配时传 `--address 本机IP`。多域名或通配符证书用 `--sni 具体域名`。也可将 `--cert 标识` 换成 `--cert-file 证书路径 --key-file 私钥路径`。

```bash
xrayctl inbound add naive --tag blog --cert example.org --port 2053 --user alice --website builtin
xrayctl inbound website blog show
xrayctl inbound website blog https://www.example.org --dry-run
xrayctl inbound website blog https://www.example.org
xrayctl inbound website blog builtin
xrayctl inbound modify blog --port 8443 --dry-run
xrayctl inbound cert blog new-cert --sni blog.example.org
xrayctl client add blog bob
xrayctl client add blog carol --password-file /secure/client-password
xrayctl inbound add anytls --tag mytls --cert example.org --port 2054 --user alice
xrayctl inbound add hy2 --tag h2 --cert example.org --port 24443 --user alice --up 20 --down 100
xrayctl inbound hopping h2 30000-31000
xrayctl inbound hopping h2 off
xrayctl inbound bandwidth h2 20 100
```

- `inbound camouflage` 是 `inbound website` 的别名。Naive 网站默认内置。反代只接受自有或获授权的 HTTP(S) 源站，可带端口，不能带路径、查询、片段或凭据。
- HY2 新增时可用 `--range 30000-31000` 开启跳跃，内部端口可自动分配。新增时省略带宽表示不限，修改带宽时填 0 表示不限。
- 非 TLS 入站用 `inbound modify 标签 --address 本机IP` 修改地址，可同时指定端口。VLESS 改传输需要 `--yes`，例如 `xrayctl inbound transport edge --network ws --security tls --cert example.org --path /ws --yes`。
- 以下示例的 IP 是文档占位符。HTTP/SOCKS5 新增时需要密码。按协议自动生成的 UUID、密钥无需传入。

```bash
xrayctl inbound add vless --tag edge --address 192.0.2.1 --port 443 --user alice --network raw --security tls --cert example.org
xrayctl inbound add ss2022 --tag ss --address 192.0.2.1 --port 12001 --user alice --obfs off
xrayctl inbound add tsubasa --tag ts --address 192.0.2.1 --port 12002 --user alice --mode none
xrayctl inbound add http --tag web --address 192.0.2.1 --port 12003 --user alice --password-file /secure/web
xrayctl inbound add socks5 --tag sk --address 192.0.2.1 --port 12004 --user bob --password-file /secure/sk
```

## 迁移已用流量

```bash
xrayctl traffic refresh
xrayctl traffic user show blog --json
xrayctl traffic user usage blog alice 50GB --yes
xrayctl traffic user show blog --json
xrayctl traffic default-reset 1 03:00
```

`usage` 覆盖本周期已计费用量，接受 GB 数值（1 GB 按 2^30 字节，允许小数）或 0。输入最终显示的用量，不再乘以计费倍率。已设置额度的用户修改独立额度周期，未设置额度的用户修改默认周期。保留累计上下行、采集基线及重置时间，修改后同步额度封禁规则。达到额度可能立即停止该用户的访问。若提示同步失败，先查用量再刷新。原有 `traffic user reset` 仍是清零操作。默认重置时间按服务器本地时间执行，不覆盖单独配置的额度周期。

## 出站与分流模板

```bash
xrayctl outbound add socks5 --tag office --address proxy.example.org --port 1080 --user proxyuser --password-file /secure/proxy
xrayctl outbound modify office --address new.example.org --port 1081
xrayctl outbound list --json
xrayctl outbound template create docs
xrayctl outbound template add docs suffix example.org,example.net
xrayctl outbound template show docs
xrayctl outbound template apply blog docs office
xrayctl outbound template bindings blog
xrayctl outbound template user-apply blog alice docs office
xrayctl outbound template bindings blog alice
```

`outbound modify` 支持本工具创建的单服务器 HTTP/SOCKS5 代理。省略认证参数会保留原凭据，显式传 `--no-auth` 才删除认证。用 `outbound local 本机IP [回退IPv4或代理标签]` 注册本机出站，回退只适用于 IPv6 来源，依赖项目定制的 Xray 核心（见 `scripts/build-scoped-xray.sh`）。使用返回的标签配置分流。更多绑定和解除命令见 `xrayctl outbound --help`。

## 证书和系统

```bash
xrayctl cert cloudflare set admin@example.org --key-stdin < /secure/cloudflare-global-key
xrayctl cert cloudflare status --json
xrayctl cert issue example.org admin@example.org --verify cloudflare
xrayctl cert issue www.example.org admin@example.org --verify webroot --webroot /var/www/html
xrayctl bbr status
```

Cloudflare 沿用现有邮箱和 Global API Key 格式。另支持 `--verify http`。需要人工添加 TXT 的 DNS 验证继续走交互向导。已有证书强制重签、删除 Cloudflare 凭据需要明确确认。修改内核用 `bbr enable` 或 `bbr disable`，需要宿主机支持和对应权限。配置编辑器和整机卸载确认保留交互。
