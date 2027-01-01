package cli

const (
	listenArgs   = " [--tag 标签] [--port 端口] [--user 用户]"
	tlsArgs      = " (--cert 标识 | --cert-file 证书 --key-file 私钥) [--sni 域名]"
	passwordArgs = " [--password-file 文件或-]"
	tlsInfo      = "\nTLS 必须选一种证书来源。用 cert list 查询托管标识，或同时给出证书和私钥路径。多域名或通配符证书用 --sni 指定证书覆盖的具体名称。"
	listener     = "\n--tag 为唯一标签，--port 为未占用端口 1–65535，--user 为首个用户名。三者可自动生成。--address 填本机 IP，TLS 可在唯一匹配时省略，客户端地址由证书决定。"
	passwordInfo = "\n--password-file 指向仅本人可读的普通文件，或用 - 从管道或重定向读取。单行非空，含换行最多 8192 字节。"
	generated    = "\n默认随机生成密码，可用 --password-file 指定。" + passwordInfo
	websiteInfo  = "builtin 使用内置网页。反代请填写自有或获授权的完整 http:// 或 https:// 源站，可带端口，不带路径、查询、片段或账号密码。"
	streamArgs   = "--security none|tls|reality --network raw|ws|xhttp [--path 路径] [--target 域名:端口] [TLS参数]"
	streamInfo   = "必须同时指定 --security 和 --network。none 无传输加密。ws 和 xhttp 可用 --path 指定以 / 开头且无空格的路径，默认随机。reality 只支持 raw 或 xhttp，--target 默认 www.microsoft.com:443，--sni 默认取目标域名。tls 需提供证书。" + tlsInfo
	accountArgs  = "--address 本机IP --user 用户 --password-file 文件或- [--tag 标签] [--port 端口]"
	accountInfo  = "必须提供本机 IP、用户名及密码。标签和端口可自动分配，手动端口范围 1–65535。请限制访问来源。" + passwordInfo
	proxyArgs    = "--address 主机 --port 端口 [--tag 标签] [--user 用户 --password-file 文件或-]"
	proxyInfo    = "地址填代理服务器域名或 IP，端口 1–65535。标签默认生成。默认无认证，启用认证时用户名和密码成对传入。" + passwordInfo
	domains      = "suffix 匹配域名及子域，exact 仅匹配完整域名。域名列表用英文逗号分隔，不带协议和路径。"
	confirm      = " 自动化时核对目标后加 --yes 跳过确认。"
	schedule     = "重置日为每月 1–31，短月份按月末处理。HH:MM 使用服务器本地时间。"
)

var manual = []helpEntry{
	{"help", "[命令路径|all]", "按层级查看用法和示例。也可在命令后加 -h 或 --help。all 输出全部说明，支持 --json。", "inbound add naive\nall"},
	{"menu", "", "交互专用。打开管理菜单，等同于直接执行 xrayctl。", ""},
	{"version", "", "查看当前管理程序版本。", "--json"},
	{"install", "[版本]", "安装或修复 Xray 核心并启动服务，仅 Linux AMD64。默认使用项目固定的定制核心。指定其他版本可能影响同名用户计费和本机回退。", "--non-interactive"},
	{"status", "", "查看本机服务运行状态和版本。", ""},
	{"start", "", "启动 Xray 及受管服务，随后用 status 核实。", ""},
	{"stop", "", "停止服务，会中断连接。需要恢复时执行 start。", ""},
	{"restart", "", "重启服务，现有连接可能中断。失败时检查 logs 和 config check。", ""},
	{"enable", "", "设置服务开机自启。用 status 检查当前运行状态。", ""},
	{"disable", "", "关闭服务开机自启。需要立即停止时使用 stop。", ""},
	{"logs", "[行数]", "查看服务及 Xray 错误日志。行数为正整数，默认 100。日志可能包含访问地址。", "200"},
	{"traffic enable", "", "启用或修复流量统计。默认开启，需使用支持统计的配置。", ""},
	{"traffic disable", "", "兼容命令，仅提示流量统计默认开启，执行后仍会统计。", ""},
	{"traffic refresh", "", "立即更新统计。迁移或核对用量前可先执行，再查 traffic user show。", ""},
	{"traffic default-reset", "<重置日> <HH:MM>", "设置默认流量周期，初始每月 1 日 00:00，不覆盖单独设置的用户额度周期。" + schedule, "1 03:00"},
	{"traffic user enable", "", "与 traffic enable 相同，启用或修复流量统计。", ""},
	{"traffic user show", "[入站]", "查看用户用量与额度，省略入站查看全部。--json 返回快照，需要最新数据时先运行 traffic refresh。", "blog --json"},
	{"traffic user set", "<入站> <用户> <GB> <重置日> [HH:MM]", "设置每月额度。GB 填正数，可含小数，不带单位，1 GB = 2^30 字节。省略时间沿用原周期或默认值。" + schedule + " 达到额度会限制访问。", "blog alice 100 1 03:00 --non-interactive"},
	{"traffic user usage", "<入站> <用户> <本周期已用GB> --yes", "覆盖本周期最终计费用量，不做累加或再次乘倍率。允许 0、正小数及可选 GB 后缀，1 GB = 2^30 字节。保留累计上下行和重置时间。有额度时修改独立周期，否则修改默认周期。必须加 --yes，达额可能立即限制访问。用 traffic user show 复核。", "blog alice 50.5GB --yes"},
	{"traffic user remove", "<入站> <用户> [--yes]", "取消该用户的独立额度，保留账号。" + confirm, "blog alice --yes"},
	{"traffic user reset", "<入站> <用户> [--yes]", "清零累计上下行和周期记录，保留额度设置。只清本周期请用 traffic user usage <入站> <用户> 0 --yes。" + confirm, "blog alice --yes"},

	{"inbound list", "", "列出入站标签、协议和端口，--json 可供脚本读取。", "--json"},
	{"inbound show", "<标签>", "输出指定入站的配置 JSON，可能包含凭据和私钥，勿公开。", "blog"},
	{"inbound add", "<协议> [监听参数] [协议参数]", "不带参数进入交互向导。自动化用协议名或 --protocol 协议，二选一。用 inbound add <协议> --help 查具体参数。新增后可能输出含凭据的分享链接。", "naive --tag blog --cert example.org --user alice --port 2053 --dry-run"},
	{"inbound add naive", "[--address 本机IP]" + listenArgs + tlsArgs + passwordArgs + " [--website builtin|URL]", "创建 Naive 入站，默认 --website builtin。" + websiteInfo + listener + tlsInfo + generated, "--tag blog --port 2053 --user alice --cert example.org --website builtin --dry-run\n--tag blog --user alice --cert-file /secure/fullchain.pem --key-file /secure/key.pem --sni blog.example.org --website https://origin.example.org"},
	{"inbound add anytls", "[--address 本机IP]" + listenArgs + tlsArgs + passwordArgs, "创建 AnyTLS 入站。" + listener + tlsInfo + generated, "--tag edge --cert example.org --port 2054 --user alice --dry-run"},
	{"inbound add hy2", "[--address 本机IP]" + listenArgs + tlsArgs + passwordArgs + " [--range 起始-结束] [--up Mbps] [--down Mbps]", "创建 Hysteria2 UDP 入站。默认单端口，指定 --range 开启端口跳跃，--port 此时为范围外的内部端口。上下行分别填正整数，省略不限。" + listener + tlsInfo + generated, "--tag h2 --cert example.org --user alice --port 24443 --up 20 --down 100 --dry-run\n--tag h2 --cert example.org --range 30000-31000 --dry-run"},
	{"inbound add vless", streamArgs + " [--address 本机IP]" + listenArgs, "自动生成 UUID。非 TLS 必须传 --address。" + streamInfo + listener, "--security tls --network ws --cert example.org --path /ws --tag edge --user alice --dry-run\n--security none --network raw --address 192.0.2.1 --tag edge --dry-run"},
	{"inbound add ss2022", "--address 本机IP" + listenArgs + " [--obfs on|off] [--obfs-host 域名]", "创建 Shadowsocks 2022 入站，自动生成密钥。HTTP 混淆默认 off，on 必须提供 --obfs-host。" + listener, "--tag ss --address 192.0.2.1 --port 12001 --user alice --obfs off --dry-run"},
	{"inbound add tsubasa", "--address 本机IP" + listenArgs + " [--mode none|quic]" + passwordArgs, "创建 UDP 入站。--mode 控制分享链接的客户端模式，默认 none。" + listener + generated, "--tag ts --address 192.0.2.1 --port 12002 --user alice --mode none --dry-run"},
	{"inbound add http", accountArgs, "创建 HTTP 代理。" + accountInfo, "--tag web --address 192.0.2.1 --port 12003 --user alice --password-file /secure/web --dry-run"},
	{"inbound add socks5", accountArgs, "创建 SOCKS5 代理。" + accountInfo, "--tag sk --address 192.0.2.1 --port 12004 --user alice --password-file /secure/sk --dry-run"},
	{"inbound rename", "<旧标签> <新标签>", "更改入站标签。新标签应唯一，脚本以后使用新名称。", "blog blog2"},
	{"inbound modify", "<标签> [--port 端口] [--address 本机IP]", "非交互至少提供一个修改项。端口 1–65535。非 TLS 可改本机地址，TLS 客户端域名由证书决定。修改后重新获取链接。", "blog --port 8443 --dry-run"},
	{"inbound transport", "<标签> <协议参数> [--yes]", "按原协议调整，客户端需同步更新。VLESS 传 " + streamArgs + " 和 --yes。" + streamInfo + "\nSS2022 用 --obfs on --obfs-host 域名 或 --obfs off --yes。Tsubasa 用 --mode none|quic。Naive、AnyTLS 和 HY2 更换证书使用 --cert 标识，或 --cert-file 证书 --key-file 私钥，也可用 inbound cert。", "edge --security tls --network ws --cert example.org --path /ws --yes --dry-run\nts --mode quic --dry-run"},
	{"inbound cert", "<标签> (<托管标识>|--cert 标识|--cert-file 证书 --key-file 私钥) [--sni 域名]", "更换已有 TLS 入站证书，会校验证书名称。" + tlsInfo, "blog managed --sni blog.example.org --dry-run\nblog --cert-file /secure/fullchain.pem --key-file /secure/key.pem --dry-run"},
	{"inbound website", "<标签> show|builtin|URL", "仅 Naive。show 查看当前设置。" + websiteInfo, "blog show\nblog builtin\nblog https://origin.example.org --dry-run"},
	{"inbound hopping", "<HY2标签> <起始端口-结束端口|off>", "修改 Hysteria2 UDP 端口跳跃范围，off 关闭。起始端口必须小于结束端口，范围不能与已有 UDP 监听或跳跃范围重叠。检查防火墙和主机端口转发支持。", "h2 30000-31000 --dry-run\nh2 off"},
	{"inbound bandwidth", "<HY2标签> <上行Mbps> <下行Mbps>", "同时设置两方向带宽，单位 Mbps，填非负整数，0 表示该方向不限。", "h2 20 100 --dry-run\nh2 0 0"},
	{"inbound delete", "<标签> [--yes]", "删除入站及其全部用户。先备份并检查标签。" + confirm, "blog --yes"},

	{"client list", "[标签]", "列出用户。自动化建议指定入站，--json 可省略标签查询全部，列表不含密码。", "blog --json"},
	{"client add", "<标签> <用户名> [--password-file 文件或-]", "在入站下新增用户。用户名也可用 --user 指定，不能重复传入。不带参数进入向导。密码型协议省略密码时自动生成，UUID 或密钥型协议不传密码。输出可能包含凭据。" + passwordInfo, "blog bob --dry-run\nblog carol --password-file /secure/password"},
	{"client rename", "<标签> <旧名称> <新名称>", "更改用户名称。先用 client list 确认所属入站。使用用户名认证的客户端需核对新链接。", "blog alice alice2"},
	{"client rotate", "<标签> <用户> [--yes]", "重新生成用户凭据。旧凭据会失效，用 link 获取新链接并安全分发。" + confirm, "blog alice --yes"},
	{"client delete", "<标签> <用户> [--yes]", "删除指定用户并撤销访问。部分协议要求保留最后一个用户。" + confirm, "blog bob --yes"},
	{"link", "<标签> [用户]", "输出分享链接。省略用户输出该入站全部链接，省略标签需交互选择。链接含认证信息，勿复制到公共日志。", "blog alice"},
	{"subscription", "[标签]", "输出 Base64 订阅内容。省略标签汇总所有可分享入站。Base64 可解码，请按明文凭据保管。", "blog"},

	{"outbound list", "", "查看出站标签和类型。设置路由前先确认目标存在。", "--json"},
	{"outbound show", "<标签>", "查看指定出站详情。输出按敏感配置处理。", "office"},
	{"outbound local", "<本机IP> [回退IPv4或代理标签]", "注册本机源地址出站，使用返回标签绑定路由。仅 IPv6 源地址可设回退，需项目定制核心。", "192.0.2.1\n2001:db8::1 192.0.2.1"},
	{"outbound add", "<socks5|http> " + proxyArgs, "创建单服务器代理出站。无参数进入向导。协议名与 --protocol 二选一。" + proxyInfo, "socks5 --tag office --address proxy.example.org --port 1080 --dry-run"},
	{"outbound add socks5", proxyArgs, "新增 SOCKS5 代理。" + proxyInfo, "--tag office --address proxy.example.org --port 1080 --user alice --password-file /secure/proxy --dry-run"},
	{"outbound add http", proxyArgs, "新增 HTTP 代理。" + proxyInfo, "--tag office --address proxy.example.org --port 8080 --dry-run"},
	{"outbound modify", "<标签> [--address 主机] [--port 端口] [--user 用户 --password-file 文件或- | --no-auth]", "仅支持本工具创建的单服务器 HTTP/SOCKS5 出站。至少修改一项。未指定项保持原值。用户名密码必须一起更换，--no-auth 删除认证，与凭据互斥。" + passwordInfo, "office --address new.example.org --port 1081 --dry-run\noffice --no-auth --dry-run"},
	{"outbound delete", "<标签> --yes", "删除出站前检查并迁移绑定。非交互必须传 --yes，依赖该出站的流量可能受影响。", "office --yes"},
	{"outbound assign", "<入站> <出站标签|direct>", "设置入站默认出站。direct 表示直连。先用 outbound list 核对标签。", "blog office"},
	{"outbound inbound list", "", "查看各入站的默认出站及规则状态。", ""},
	{"outbound inbound set", "<入站> <出站>", "与 outbound assign 等效，设置指定入站的默认路由。", "blog office"},
	{"outbound inbound unset", "<入站>", "解除该入站的默认出站绑定。用 outbound inbound list 核实。", "blog"},
	{"outbound rule list", "[入站]", "查看域名分流规则，省略入站列出全部。", "blog"},
	{"outbound rule add", "<入站> <suffix|exact> <域名列表> <出站>", "新增入站域名分流。" + domains, "blog suffix example.org,example.net office"},
	{"outbound rule delete", "<入站> <suffix|exact> <域名>", "精确指定匹配方式和单个域名后直接删除。模板规则应修改模板或解绑。" + domains, "blog suffix example.org"},
	{"outbound user list", "<入站>", "查看指定入站的用户路由和继承状态。", "blog"},
	{"outbound user set", "<入站> <用户> <出站>", "设置该用户独立的默认出站。使用 client list 和 outbound list 查找名称。", "blog alice office"},
	{"outbound user unset", "<入站> <用户>", "取消用户默认出站。要一并清理用户独立分流，使用 outbound user restore。", "blog alice"},
	{"outbound user restore", "<入站> <用户> [--yes]", "移除该用户的独立路由设置并恢复继承入站规则。" + confirm, "blog alice --yes"},
	{"outbound user rule list", "<入站> <用户>", "列出该用户的独立域名规则。", "blog alice"},
	{"outbound user rule add", "<入站> <用户> <suffix|exact> <域名列表> <出站>", "仅为指定用户增加域名规则。" + domains, "blog alice exact docs.example.org office"},
	{"outbound user rule delete", "<入站> <用户> <suffix|exact> <域名列表>", "删除用户独立规则。匹配方式应与创建时一致。" + domains, "blog alice exact docs.example.org"},
	{"outbound template list", "", "列出可复用的域名模板。用 show 查看内容。", "--json"},
	{"outbound template show", "<名称>", "查看模板内的域名和匹配方式。", "docs --json"},
	{"outbound template create", "<名称>", "创建空模板。先用 template add 添加域名，再用 template apply 绑定到入站。", "docs"},
	{"outbound template delete", "<名称> --yes", "删除模板及其全部绑定，影响所有引用者。必须传 --yes。", "docs --yes"},
	{"outbound template add", "<名称> <suffix|exact> <域名列表>", "添加域名并同步引用该模板的规则。" + domains, "docs suffix example.org,example.net"},
	{"outbound template remove", "<名称> <suffix|exact> <域名列表>", "移除模板域名，同时影响已绑定的入站和用户。" + domains, "docs suffix example.net"},
	{"outbound template apply", "<入站> <模板> <出站>", "绑定已有模板，将该入站的匹配流量转到指定出站。", "blog docs office"},
	{"outbound template update", "<入站> <模板> <出站>", "更改该入站已有模板绑定的出站，保留模板内容。", "blog docs office2"},
	{"outbound template unbind", "<入站> <模板>", "移除入站与模板的绑定，保留模板供其他入站使用。", "blog docs"},
	{"outbound template user-apply", "<入站> <用户> <模板> <出站>", "为指定用户绑定模板并指定匹配流量的出站。", "blog alice docs office"},
	{"outbound template user-unbind", "<入站> <用户> <模板>", "移除指定用户的模板绑定，保留模板。", "blog alice docs"},
	{"outbound template bindings", "<入站> [用户]", "省略用户查入站绑定，传入用户查该用户的模板和出站。", "blog --json\nblog alice --json"},

	{"config check", "", "校验当前配置，失败时先修复再重启。", "--json"},
	{"config show", "", "输出当前配置，可能包含用户密码和密钥，请勿写入公开日志。", ""},
	{"config edit", "", "交互专用。用 EDITOR 指定的编辑器（默认 vi）编辑临时副本，保存后校验。操作前先备份。", ""},
	{"backup", "[文件.tar.gz]", "打包配置、托管证书等敏感资料。默认在备份目录生成带时间戳的文件。指定已有路径会覆盖，请保护备份文件。", "\n/root/xrayctl-before.tar.gz"},
	{"restore", "<文件.tar.gz> [--yes]", "从可信备份恢复，会覆盖当前配置和托管证书。先另外备份当前状态，自动化必须明确给出文件路径。" + confirm, "/root/xrayctl-before.tar.gz --yes"},
	{"cert list", "", "列出托管证书及标识。绑定入站时使用 --cert 标识。", ""},
	{"cert issue", "<域名或IP> <邮箱> --verify http|cloudflare|webroot [--webroot 目录] [--yes]", "通过 Let's Encrypt 签发证书。http 需端口 80 可用且能从公网访问。webroot 必须传 --webroot 指定现有站点根目录，其他方式不可带该参数。cloudflare 仅用于域名，需预先设置 DNS 凭据。手工 TXT 请使用无参数向导。强制重签已有证书才加 --yes，注意签发频率限制。", "example.org admin@example.org --verify http\nexample.org admin@example.org --verify cloudflare\nwww.example.org admin@example.org --verify webroot --webroot /var/www/html"},
	{"cert import", "<标识> <证书路径> <私钥路径>", "将匹配的本地 PEM 证书链和私钥导入托管目录。非交互传全三个参数，妥善保护私钥。", "managed /secure/fullchain.pem /secure/key.pem --non-interactive"},
	{"cert delete", "<标识> [--yes]", "删除托管证书。先给使用它的入站更换证书。" + confirm, "managed --yes"},
	{"cert renew", "<标识>", "检查指定托管证书，按需续期。需具备对应签发方式的验证条件。", "managed"},
	{"cert renew-auto", "", "检查所有开启自动续期的证书，仅在需要时续期。", ""},
	{"cert cloudflare", "", "交互管理 Cloudflare DNS 凭据。脚本请使用 status、set 或 delete。", ""},
	{"cert cloudflare status", "", "查看是否已配置及依赖此凭据的证书，不输出密钥。", "--json"},
	{"cert cloudflare set", "<邮箱> --key-stdin", "保存 Cloudflare 账号邮箱和 Global API Key。用管道或文件重定向传入单行密钥，勿把密钥写在命令行。覆盖前先检查依赖证书。", "admin@example.org --key-stdin < /secure/cloudflare-global-key"},
	{"cert cloudflare delete", "--yes", "移除已保存的凭据，可能影响 DNS 验证及自动续期。先执行 status，必须加 --yes。", "--yes"},
	{"bbr", "", "交互设置宿主机 TCP 拥塞控制。脚本请指定 status、enable 或 disable。", ""},
	{"bbr status", "", "查看系统的 BBR 状态。", ""},
	{"bbr enable", "", "在宿主机开启 BBR，需内核支持和系统权限，会影响整机 TCP 连接。", ""},
	{"bbr disable", "", "关闭宿主机 BBR，影响整机 TCP 拥塞控制。操作后用 bbr status 复查。", ""},
	{"obfs status", "", "查看受管 HTTP 混淆组件的运行状态，等同于 xrayctl obfs。", ""},
	{"obfs logs", "[行数] [标签]", "查看组件日志。默认 100 行，行数为正整数。按入站筛选时先填写行数。", "100 ss"},
	{"obfs install", "", "安装或检查 HTTP 混淆组件，入站仍需单独配置 --obfs。", ""},
	{"obfs update", "", "与 install 使用同一安装检查流程，确保组件可用。", ""},
	{"obfs start", "", "启动受管的 HTTP 混淆服务。", ""},
	{"obfs stop", "", "停止受管的 HTTP 混淆服务，相关客户端可能断开。", ""},
	{"obfs restart", "", "重启受管 HTTP 混淆服务，可能短暂中断访问。", ""},
	{"obfs uninstall", "[--yes]", "卸载 HTTP 混淆组件。先关闭依赖入站的混淆。" + confirm, "--yes"},
}
