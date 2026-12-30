# xrayctl

`xrayctl` 是一个同时支持 systemd 与 Alpine/OpenRC 的 Xray 管理工具。开发源码按领域保存在 `src/`，发布时构建为单文件 `dist/xrayctl`。交互界面按“先看对象、再直接操作”设计；每次生产配置变更都会先创建 candidate，执行 JSON/Xray 校验，再联合提交 config 与 metadata，服务重启失败时一起回滚。

当前版本：`1.1`

> Alpine/OpenRC 平台差异由 `platform.sh` 统一处理。参见 [Alpine/OpenRC 说明](alpine/README.md)。

## 功能

- 主菜单彻底删除受管理资源
- VLESS、SS2022、SOCKS5、HTTP 入站
- SS2022 入站使用 `2022-blake3-aes-256-gcm`，自动生成服务端密钥和独立用户密钥，入站至少保留一个用户。可选 HTTP 混淆兼容 Mihomo 的 simple-obfs 和 v2rayN 使用 Xray 内核时的 RAW HTTP。启用时需填写 `obfs-host`，TCP 经过混淆组件，UDP 经原端口直通。分享链接自动附带 SIP003 `?plugin=...` 参数。
- 新建 SOCKS5/HTTP 入站必须设置用户名和密码；不创建无认证入站
- RAW、XHTTP、WebSocket 传输
- REALITY、TLS、无传输安全（仅建议可信私网）
- 入站新增、重命名、修改监听信息、修改传输、安全方式、删除、JSON 高级编辑
- 删除入站时同步删除其中的全部用户、专属出站规则和其他入站路由引用
- 入站管理页直接显示完整配置文件路径，并可输出全部用户的原始分享链接
- 首页直接显示全部入站的协议、端口、传输、安全方式
- 多用户新增、重命名、更换 UUID/密码、删除；用户列表直接显示当前凭据
- 更换凭据时支持自定义输入；UUID 格式错误会要求重试，密码或 UUID 留空则自动生成
- 密码输入过程可见；留空时自动生成并在添加完成后显示（请避免在共享终端或录屏中操作）
- SOCKS5、HTTP 出站新增、入站绑定和删除
- VLESS、SS2022、SOCKS5、HTTP 分享链接与 Base64 订阅输出
- Let's Encrypt 域名/公网 IP 签发、HTTP Webroot 自动验证与续期、已有证书导入和安全删除
- IP 证书优先免 APT 创建 Certbot 环境；证书依赖安装均带硬超时，避免 NAT 主机无限等待软件源
- 配置校验、systemd/OpenRC 服务与日志管理
- VLESS、SS2022、认证 SOCKS5/HTTP 用户可分别查看流量并设置月度额度；超额后只限制对应入站中的账号，到期或手动重置后恢复
- 新装时自动配置用户统计并启动每分钟采集。新用户默认不限量，可在「流量限制」中按用户设置额度和重置时间。
- Linux x86_64 默认支持不同入站使用相同的 SOCKS5/HTTP 用户名，分别计量、限流和清零。同一入站的用户名仍须唯一。
- 无认证 SOCKS5/HTTP 没有可识别的用户，无法按用户统计和限流。
- 配置校验失败时显示 Xray 核心的原始错误，便于准确定位问题
- BBR 环境检测和开启/关闭
- 通过 `xrayctl` 快捷命令启动
- 新建入站时从本机 IPv4 或 IPv6 地址列表选择要绑定的具体 IP
- 新增入站按「协议 → 加密与传输 → 证书或 REALITY 设置 → 本机 IP 和端口 → 用户」排列
- TLS 使用证书中的名称作为 SNI，分享链接的连接地址使用所选 IP
- 证书同时包含具体域名和通配符域名时，只显示可直接使用的具体域名

## 交互菜单

主菜单只保留日常管理需要的入口。入站列表、服务状态、证书数量、BBR 状态会直接显示。

```text
Xray Linux 管理脚本
├─ 入站管理（进入即显示入站列表）
│  ├─ 显示完整配置文件路径
│  ├─ 新增入站
│  ├─ 管理已有入站
│  │  ├─ 分享信息 / 客户端配置
│  │  ├─ 用户管理（进入即显示凭据列表）
│  │  ├─ 修改入站信息
│  │  │  ├─ 修改入站名称
│  │  │  ├─ 修改客户端连接地址（分享链接和订阅）
│  │  │  ├─ 修改监听端口
│  │  │  └─ 修改传输和安全方式
│  │  └─ 查看 JSON
│  ├─ 全部分享链接（输出各入站用户的原始分享链接）
│  └─ 删除入站（同时删除该入站内的全部用户和关联规则）
├─ 出站管理
│  ├─ 入站出站管理
│  │  ├─ 设置入站默认出站
│  │  ├─ 管理入站公共域名分流
│  │  └─ 按用户设置独立默认出站和域名分流，或恢复继承
│  ├─ 域名模板库（新建、管理和删除模板）
│  ├─ 添加 SOCKS5/HTTP 出站
│  ├─ 查看手动添加的代理出站详情
│  └─ 删除出站
├─ TLS 证书（签发、导入、查看、续期测试）
├─ 流量限制：按入站标签查看并管理 VLESS、SS2022、认证 SOCKS5/HTTP 用户额度
├─ 服务管理（启停、重启、自启、查看日志、BBR、HTTP 混淆 simple-obfs）
└─ 卸载
```

修改客户端连接地址时，选择要绑定的本机 IPv4 或 IPv6，原端口保持不变。分享链接会改用所选 IP。新地址与现有监听冲突时会拒绝修改。监听变化时会在重启服务前尝试采集用户用量。原入站标签、月度用量和用户额度都会保留。原先使用域名的入站可以继续使用已有分享链接，直到手动修改其连接地址。

只有一个入站或一张证书时会自动选中；有多个时才显示选择列表。输入时按 `Ctrl+D` 可取消当前操作，不保存未完成的修改，也不会显示内部错误。

删除域名模板时，会同时移除它的入站和用户绑定及对应的模板规则；如果其他已绑定模板包含相同域名，对应规则会恢复生效。

## 支持环境

- 使用 systemd 的 Linux：Debian、Ubuntu、RHEL、CentOS、Rocky Linux、AlmaLinux、Fedora、Arch Linux、openSUSE
- Alpine Linux + OpenRC
- systemd 平台使用 XTLS 官方安装器；Alpine/OpenRC 支持 x86_64、aarch64、armv7
- 以 root 身份运行写操作

### 与 sbctl 共存

xrayctl 可以与 sbctl/sing-box 同时安装。两者使用独立的命令、服务、配置、metadata、备份和 Certbot 环境。新增 Xray 入站时只依据当前 Xray 配置和 `ss`/`netstat` 的实时监听结果避开端口，自动端口同时固定避开 Hysteria2 默认跳跃范围 `30000-50000`。xrayctl 不读取 sbctl 的配置、metadata 或自定义跳跃范围；已停止服务的端口不作预留，之后重新启动时仍可能因端口已被占用而失败。

BBR 是主机全局开关，xrayctl 与 sbctl 都读取内核当前状态，也都可以开启或关闭。关闭时会清理两者的已知持久化文件，避免重启后被另一份配置重新开启；第三方 sysctl 配置不会被修改。两套证书环境保持隔离，但 Certbot 操作会通过 `/run/lock/certbot.lock` 串行执行，避免同时操作 80 端口/nginx；同一个域名仍建议只交给一个工具自动签发和续期，避免重复申请。

用户流量限制由 Xray 本机统计接口和路由规则实现，无需安装 nftables 或 iptables。升级时会尝试清理旧版 xrayctl 的入站计数规则，遇到其他程序的规则会跳过清理。

## 安装

通用 Linux（需要 root）：

```bash
curl -fsSL https://raw.githubusercontent.com/QiuXiaoye1112/xrayctl/main/install.sh | sudo bash
```

Alpine Linux（以 root 运行）：

```sh
wget -qO- https://raw.githubusercontent.com/QiuXiaoye1112/xrayctl/main/alpine/install.sh | sh
```

首次运行安装器会安装管理命令和 Xray 核心；Linux x86_64 已有安装再次运行时会校验并切换到配套核心，正在运行的 Xray 首次切换时会短暂重启。相同版本重复更新不会重启核心。运行 `xrayctl` 进入菜单，或使用 `xrayctl install [版本]` 安装或修复核心。bootstrap 下载的是仓库 main 分支的发行文件；本地修改发布到该分支后上述远程命令才会生效。

### 配套核心

[Linux amd64 核心和校验文件](https://github.com/QiuXiaoye1112/xrayctl/releases/tag/xray-scoped-v26.6.27-r1) 适用于 systemd 和 Alpine/OpenRC。安装前管理脚本会核对内置 SHA-256、功能标识和现有配置。启动失败会尝试恢复旧核心。切换后请使用原安装命令更新，直接覆盖为官方核心会导致重名用户失去独立计数。

源码构建的定制核心增加了本机 IPv4 的 TCP 连接回退。安装脚本当前固定的 r1 仍只支持 DNS 回退。对于 xrayctl 生成的本机双栈域名规则，新核心优先尝试 IPv6，所有 AAAA 地址共享 2 秒的 TCP 建连时间。明确失败时可提前尝试下一地址。IPv6 建连失败后，使用规则指定的本机 IPv4 连接 A 记录地址。DNS 查询和 IPv4 建连耗时另计。未选回退、第三方代理、UDP、IP 字面量和已经建立的连接不受影响。

在 Linux amd64 上构建并验证，无需替换正在使用的核心。

```bash
bash scripts/build-scoped-xray.sh
python3 tests/integration/test_local_fallback.py dist/xray-scoped tests/fixtures/local-fallback.json
```


维护时使用 `scripts/build-scoped-xray.sh` 中固定的 Xray 源码提交和 `patches/xr-account.patch`。推送新的 `xray-scoped-v*` 标签会触发 GitHub Actions 编译、实测和发布。验证发布包后再更新 `src/core.sh` 的 URL、版本和摘要，并运行 `XRAYCTL_BUILD_COMMIT=release bash scripts/build.sh`。

## 常用命令

```bash
xrayctl                          # 交互菜单
xrayctl status                   # 状态
xrayctl inbound list             # 入站列表
xrayctl inbound add              # 新建入站
xrayctl inbound rename OLD NEW   # 修改入站名称
xrayctl inbound modify TAG       # 修改本机连接 IP 和监听端口
xrayctl inbound transport TAG    # 修改传输和安全方式
xrayctl inbound delete TAG       # 删除入站
xrayctl outbound list            # 查看入站与出站规则
xrayctl outbound add             # 添加 SOCKS5/HTTP 出站
xrayctl outbound assign TAG OUT  # 为入站选择出站或 direct
xrayctl outbound inbound list    # 查看入站默认、公共规则和用户数
xrayctl outbound inbound unset TAG # 取消入站默认，回到 Xray 原生默认
xrayctl outbound user list TAG   # 查看该入站的用户出站配置
xrayctl outbound user set TAG USER OUT # 设置用户默认出站
xrayctl outbound user unset TAG USER # 仅取消用户默认，保留域名规则
xrayctl outbound user rule list TAG USER
xrayctl outbound user rule add TAG USER suffix|exact DOMAIN[,DOMAIN...] OUT
xrayctl outbound user rule delete TAG USER suffix|exact DOMAIN[,DOMAIN...]
xrayctl outbound user restore TAG USER --yes # 清除用户专属规则并恢复继承
xrayctl outbound delete OUT      # 删除出站
xrayctl client add TAG           # 添加用户
xrayctl client rename TAG OLD NEW
xrayctl client rotate TAG USER --yes # 自动生成并更新 UUID/密码
xrayctl client delete TAG USER
xrayctl link TAG                 # 分享链接
xrayctl subscription [TAG]      # Base64 订阅内容
xrayctl config check             # JSON + Xray 核心检查
xrayctl logs 100                 # 服务日志和 Xray 错误日志各最近 100 行
xrayctl traffic                  # 查看用户用量和额度
xrayctl traffic user enable      # 配置本机用户统计 API
xrayctl traffic user show        # 按入站查看 VLESS、SS2022 和认证 SOCKS5/HTTP 用户流量
xrayctl traffic user set TAG USER 100 15 18:30 # 用户每月 100 GB
xrayctl traffic user remove TAG USER --yes # 取消用户额度
xrayctl traffic user reset TAG USER --yes  # 清零用户流量和当前额度周期
xrayctl cert issue example.com admin@example.com
xrayctl obfs status              # 查看 HTTP 混淆组件与实例状态
xrayctl obfs logs 100            # 查看混淆服务日志
xrayctl obfs install             # 安装或更新 HTTP 混淆组件
xrayctl obfs uninstall --yes     # 卸载 xrayctl 托管的 HTTP 混淆组件
```

已有 HTTP 混淆入站的服务器更新 xrayctl 后，执行 `sudo xrayctl obfs update`，即可安装兼容组件并切换现有混淆服务。该命令会重启混淆服务，继续使用原有分享链接。组件需要系统 Python 3，缺少时会通过系统包管理器安装。

非交互执行凭据轮换和用户路由恢复时必须显式添加 `--yes`，否则命令报错并返回非零状态。入站默认出站和用户默认出站的设置命令支持出站标签，也支持已配置本机出站的完整 IPv4/IPv6 地址；同一 IP 对应多个出站时需使用明确的标签。非交互执行 `xrayctl bbr` 只显示状态，不修改内核或持久化配置。

完整命令帮助：

```bash
xrayctl help
```

用户统计通过监听在 `127.0.0.1` 的 Xray StatsService 读取上下行载荷。显示用量和额度按（上传 + 下载）× 2 估算服务器两段链路，不包含协议开销和重传。VLESS 和 SS2022 使用脚本生成的唯一统计邮箱，配套核心使用入站标签和 SOCKS5/HTTP 用户名分别计数。用户名、密码和分享链接保持不变。历史上已合并的流量无法追溯拆分。使用官方核心的其他架构仍要求账号全局唯一，遇到重名时暂停相关账号的独立累计和封禁。已有安装首次启用统计时可能需要重启 Xray。

首次设置或取消后重新设置额度时，计入该用户本自然月已统计的计费用量。用量达到或超过新额度时立即阻断。修改已有额度保留当前额度周期的已用量，取消额度后恢复显示自然月用量。所有不限量用户按服务器本地时间每月 1 日 00:00 开始新的统计周期，后台累计上传和下载保留。手动清零保留额度配置。用户超额时在现有路由前插入仅匹配该用户与入站的黑洞规则；规则保存在 Xray 配置中。当前应用和恢复这些规则需要通过配置事务重启 Xray，可能短暂中断其他连接。采集按现有定时周期执行，不是精确的字节级硬限额，实际使用可能超过额度。Xray 重启前未采集的用户流量无法追回；API 失败时保留上次用户累计和封禁状态。

采样跨越周期边界时，该间隔的增量计入新周期。升级保留用户额度和已用量，旧版入站汇总记录不再更新。

## 默认路径

| 内容 | 路径 |
| --- | --- |
| Xray 核心 | `/usr/local/bin/xray` |
| Xray 配置 | `/usr/local/etc/xray/config.json` |
| 管理元数据 | `/usr/local/etc/xray/xrayctl.meta.json` |
| 托管证书 | `/usr/local/etc/xray/certs/` |
| 手动备份 | `/var/backups/xrayctl/` |
| 流量记录 | `/var/lib/xrayctl/traffic.json` |
| Xray 日志 | `/var/log/xray/` |
| 快捷命令 | `/usr/local/sbin/xrayctl`，并链接到 `/usr/local/bin/xrayctl` |

路径可通过 `XRAYCTL_*` 环境变量覆盖，脚本顶部列出了全部变量。

## 安全说明

- VLESS 暴露在公网时不要选择“无传输安全”。这个选项只用于可信私网。
- xrayctl 新建 SOCKS5/HTTP 入站会强制设置账号密码。旧配置或手工配置中的无认证 SOCKS5/HTTP 无法识别并限制单个用户。
- 添加入站或用户域名规则、应用模板或修改模板出站时，选本机 IPv6 后会列出本机 IPv4，最后一项是「不回退」。没有可用 IPv4 时跳过此步。指定回退地址后，Xray 优先解析 AAAA，无 IPv6 结果时解析 A 并使用所选 IPv4。此回退仅针对 DNS 解析，已有 AAAA 但 IPv6 连接失败时不会重试 IPv4。启用期间路由使用全局 IPOnDemand，其他 IP 规则也可能提前触发 DNS 查询。移除最后一条回退规则后恢复原解析策略。默认出站仍使用单个地址。 已保存的代理回退规则继续生效，新增回退仅可选择本机 IPv4。
- 新建 VLESS、SS2022、SOCKS5、HTTP 入站时，选择的本机 IP 同时用于监听和分享链接。需要固定分开使用 IPv4 和 IPv6 时，可以分别创建两个入站，只要监听地址不冲突就能共用端口。
- SOCKS5/HTTP 出站本身不加密，只应连接可信代理；HTTP 出站仅支持 TCP。
- 路由先按流量额度封禁和内置安全规则处理，再匹配用户域名、入站公共域名、用户默认和入站默认；未设置默认时继承下一层。HTTP 出站不支持 UDP，相关请求不会改走 direct。
- 用户管理页和代理出站详情会直接显示 UUID 或密码，请避免在录屏、截图和共享终端中泄露。
- 分享链接、配置和手动备份含有 UUID 或密码，应按密钥材料保护。
- 云厂商安全组需要在云控制台单独设置。
- 配置校验只接受上述协议和传输；其他入站协议或传输会被拒绝。
- 请遵守服务器所在地法律、服务商条款和网络使用政策。

## 删除

主菜单“卸载”进入彻底删除确认，删除受管理资源和备份，并检查残留。资源归属和路径检查仍会保护无关数据。

## 开发、构建与测试

源码领域固定为 13 个模块：

```text
core + platform
state
security + certificate
protocols
inbound + outbound + share + traffic
service + uninstall
menu
```

`xrayctl.sh` 只是开发入口，所有模块加载集中在这里。模块自身禁止 `source` 其他文件。构建单文件：

```bash
bash scripts/build.sh
bash -n dist/xrayctl
```

完整检查：

```bash
bash tests/run.sh
```

测试覆盖 Bash syntax、ShellCheck、重复函数、模块 source 依赖、validator、协议 fixture、config/metadata 联合事务、migration 幂等、inbound/client/outbound 生命周期、流量统计与月度限额、旧版计数规则清理、CLI 与单文件构建。CI 还会下载并校验当前 Xray release，用真实核心检查默认配置和全部协议 fixture，并在 Alpine 容器复跑统一测试套件。本地已有 Xray 二进制时可执行：

```bash
XRAYCTL_REAL_XRAY_BIN=/path/to/xray bash tests/integration/test_real_xray.sh
```

同一 Certbot 数据目录存在多个 Let's Encrypt 账户时，已有证书优先沿用 lineage 记录的账户；非交互式新签发可通过 `XRAYCTL_CERTBOT_ACCOUNT=<账户ID>` 明确选择。重构前审计见 [`architecture-audit.md`](architecture-audit.md)。

NAT 容器没有 `NET_ADMIN` 权限时，请使用服务商控制台管理端口。

如果 80 端口已有 HTTP 服务，签发域名或公网 IP 证书时可选择 **HTTP Webroot**，填写网站根目录的绝对路径，如 `/var/www/html`。现有 HTTP 服务需要通过公网 80 端口为申请的域名或 IP 提供 `/.well-known/acme-challenge/` 文件。Certbot `5.4+` 会保存该目录供续期使用。

IP 证书会优先使用现有 Python，通过 PyPA 引导 pip，不安装 `python3-venv` 系统包。只有免 APT 方式不可用时才回退包管理器；APT 默认最多等待 60 秒，pip 默认最多等待 120 秒，可分别通过 `XRAYCTL_CERT_APT_TIMEOUT`、`XRAYCTL_CERT_PIP_TIMEOUT` 调整。

脚本会自动检测 IPv4 连通性：IPv4 可用时 APT 使用 IPv4，只有 IPv6 时自动使用 IPv6，不需要额外安装参数。

### 流量采集可靠性与统计边界

systemd 采集器启动后一分钟首次运行，此后在上一次采集结束一分钟后再次运行，调度精度为一秒并允许最多五秒随机延迟。安装或升级会重新启动定时器，以恢复没有下一次触发时间的旧实例。

用户 API 或额度同步失败时，采集任务返回非零状态。systemd 主机可通过 `journalctl -u xrayctl-traffic-collect.service` 排查。

如果 Xray 重启，尚未采集的用量无法追回。用户跨额度周期采集时会记录警告，并在额度记录的 `lastCycleEstimate` 中保留估算时间范围。

采集服务保留 `ProtectSystem=strict`，为统计文件、管理锁、采集锁及实际文件日志的目录授予写权限。通过 xrayctl 编辑配置更换日志路径后，会按需刷新托管采集服务的白名单。文件日志应使用专用目录下的绝对路径；不会为日志开放整个根目录。
