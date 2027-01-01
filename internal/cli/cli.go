package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/cert"
	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/inbound"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/outbound"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/anytls"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/builtin"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/hysteria2"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/naive"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/shadowsocks"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/tsubasa"
	"github.com/QiuXiaoye1112/xrayctl/internal/service"
	"github.com/QiuXiaoye1112/xrayctl/internal/share"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/traffic"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
	"github.com/QiuXiaoye1112/xrayctl/internal/uninstall"
)

// App wires all managers, protocol registry, and extension registry together.
type App struct {
	Paths     *config.Paths
	Term      *ui.Terminal
	Platform  *platform.Manager
	Protocols *protocol.Registry
	Ext       *extension.Registry

	Store     *state.Store
	Obfs      *shadowsocks.Manager
	Hy2       *hysteria2.Manager
	Inbound   *inbound.Manager
	Share     *share.Generator
	Traffic   *traffic.Manager
	Outbound  *outbound.Manager
	Cert      *cert.Manager
	Service   *service.Manager
	Uninstall *uninstall.Manager
}

// NewApp creates a fully wired xrayctl application instance.
func NewApp(paths *config.Paths, plat *platform.Manager, term *ui.Terminal) *App {
	if paths == nil {
		paths = config.LoadFromEnv()
	}
	if term == nil {
		term = ui.NewDefault()
	}
	if plat == nil {
		plat = platform.New(paths, platform.ExecRunner{})
	}
	protoReg := builtin.NewRegistry()
	extReg := extension.NewRegistry()

	store := state.New(paths, plat, term, protoReg, extReg)
	obfsMgr := shadowsocks.New(paths, plat, store, term)
	hy2Mgr := hysteria2.New(paths, plat, store, term, protoReg, extReg)
	extReg.Register(obfsMgr)
	extReg.Register(hy2Mgr)
	extReg.Register(anytls.NewManager(store))
	extReg.Register(naive.NewManager(store))
	extReg.Register(tsubasa.NewManager(store))

	inbMgr := inbound.New(paths, plat, store, term, protoReg, extReg)
	shareGen := share.New(paths, store, inbMgr, term, protoReg)
	trafficMgr := traffic.New(paths, plat, store, term, protoReg)
	outMgr := outbound.New(store, term, protoReg)
	certMgr := cert.New(paths, plat, store, term, protoReg)
	svcMgr := service.New(paths, plat, store, term, protoReg, extReg)
	uninstallMgr := uninstall.New(paths, plat, store, term, extReg)

	// Wire Store callbacks.
	store.SetupRuntimeAccess = svcMgr.SetupRuntimeAccess
	store.RestartService = svcMgr.RestartService
	store.IsServiceActive = func() bool { return plat.ServiceIsActive(paths.ServiceName) }
	store.SyncPrefer6 = outbound.SyncPrefer6
	store.TrafficManagedConfig = trafficMgr.ManagedConfig
	store.TrafficHasClients = trafficMgr.HasClients
	store.TrafficChooseAddress = trafficMgr.ChooseAddress
	store.TrafficPrepareConfig = trafficMgr.PrepareConfig
	store.TrafficAcquireLock = trafficMgr.AcquireLock
	store.TrafficCollectLocked = trafficMgr.CollectLocked
	store.TrafficMigrateRenamed = trafficMgr.MigrateRenamed
	store.TrafficRuntimeEnsure = trafficMgr.RuntimeEnsure
	store.TrafficRuntimeStop = trafficMgr.RuntimeStop
	store.TrafficIsEnabled = trafficMgr.IsEnabled
	store.TrafficCollectBestEff = func() { _ = trafficMgr.Collect() }

	// Wire extension callbacks.
	obfsMgr.InstallQuickCommand = svcMgr.InstallQuickCommand
	obfsMgr.SuggestPortExcl = inbMgr.SuggestAvailablePort
	hy2Mgr.InstallQuickCommand = svcMgr.InstallQuickCommand

	// Wire Inbound callbacks.
	inbMgr.PromptTLSCert = certMgr.PromptTLSCertificate
	inbMgr.UpdateTLSCert = certMgr.UpdateTLSInboundCertificate
	inbMgr.PromptHy2Hopping = hy2Mgr.PromptHopping
	inbMgr.EnsureObfsInstalled = obfsMgr.EnsureInstalled
	inbMgr.SetupObfsService = func(tag string) error { return obfsMgr.ServiceSetup(tag, true) }
	inbMgr.StopObfsService = obfsMgr.ServiceStop
	inbMgr.RemoveObfsService = obfsMgr.ServiceRemove
	inbMgr.IsObfsActive = obfsMgr.ServiceIsActive
	inbMgr.PrintLinks = shareGen.PrintLinks
	inbMgr.ScopedAccounts = trafficMgr.ScopedAccounts
	inbMgr.AfterConfigChange = trafficMgr.AfterConfigChange
	inbMgr.ForgetClientTraffic = trafficMgr.ForgetClient
	inbMgr.TrafficRenameCheck = trafficMgr.CheckRenameCollision
	inbMgr.TrafficRenameLock = trafficMgr.AcquireLock

	// Wire Share callbacks.
	shareGen.HopRangeForTag = hy2Mgr.HopRangeForTag

	// Wire Traffic callbacks.
	trafficMgr.SelectInbound = func() (string, error) { return inbMgr.SelectInbound(inbound.FilterSupported) }
	trafficMgr.SelectClient = inbMgr.SelectClient
	trafficMgr.LabelExists = inbMgr.ClientLabelExists
	trafficMgr.InstallQuick = svcMgr.InstallQuickCommand

	// Wire Outbound callbacks.
	outMgr.SelectInbound = func() (string, error) { return inbMgr.SelectInbound(inbound.FilterSupported) }
	outMgr.LabelExists = inbMgr.ClientLabelExists
	outMgr.XrayInstalled = store.XrayInstalled

	// Wire Cert callbacks.
	certMgr.RestartService = svcMgr.RestartService
	certMgr.IsServiceActive = func() bool { return plat.ServiceIsActive(paths.ServiceName) }
	certMgr.CollectTraffic = func() { _ = trafficMgr.Collect() }
	certMgr.TrafficManagedCheck = trafficMgr.ManagedConfig

	// Wire Service callbacks.
	svcMgr.CertCount = certMgr.Count
	svcMgr.SyncRenewalTimer = certMgr.SyncRenewalTimer
	svcMgr.TrafficLimitCount = trafficMgr.UserLimitCount
	svcMgr.TrafficManaged = trafficMgr.ManagedConfig
	svcMgr.TrafficIsEnabled = trafficMgr.IsEnabled
	svcMgr.TrafficCollect = trafficMgr.Collect
	svcMgr.TrafficCollectLock = trafficMgr.CollectLocked
	svcMgr.TrafficAcquireLock = trafficMgr.AcquireLock
	svcMgr.TrafficEnsure = trafficMgr.RuntimeEnsure
	svcMgr.TrafficCleanupLeg = trafficMgr.CleanupLegacyRules
	svcMgr.TrafficRefreshWP = trafficMgr.RefreshSystemdWritePaths
	svcMgr.TrafficChooseAddr = trafficMgr.ChooseAddress
	svcMgr.TrafficPrepareCfg = trafficMgr.PrepareConfig
	svcMgr.TrafficScoped = trafficMgr.ScopedAccounts
	svcMgr.OutboundDisplay = outbound.DisplayName
	svcMgr.OutboundDefault = outbound.InboundDefault
	svcMgr.HopRangeForTag = hy2Mgr.HopRangeForTag

	// Wire Uninstall callbacks.
	uninstallMgr.TrafficRemoveAll = trafficMgr.RemoveAll
	uninstallMgr.DisableBBR = svcMgr.DisableBBR
	uninstallMgr.IsCertbotVenv = certMgr.IsCertbotVenv
	uninstallMgr.RunCertbotDelete = certMgr.DeleteCertbotCert

	return &App{
		Paths:     paths,
		Term:      term,
		Platform:  plat,
		Protocols: protoReg,
		Ext:       extReg,
		Store:     store,
		Obfs:      obfsMgr,
		Hy2:       hy2Mgr,
		Inbound:   inbMgr,
		Share:     shareGen,
		Traffic:   trafficMgr,
		Outbound:  outMgr,
		Cert:      certMgr,
		Service:   svcMgr,
		Uninstall: uninstallMgr,
	}
}

// ShowHelp prints the CLI usage matching the baseline contract, with the protocol list
// populated dynamically from the registry.
func (a *App) ShowHelp() {
	_, _ = fmt.Fprintf(a.Term.Out, `xrayctl - Xray Linux 管理脚本

用法:
  xrayctl                         打开交互菜单
  xrayctl install [版本]              安装/修复 Xray
  xrayctl status                  查看状态
  xrayctl start|stop|restart      服务控制
  xrayctl logs [行数]             查看服务日志和 Xray 错误日志
  xrayctl traffic user enable
  xrayctl traffic user show
  xrayctl traffic user set <入站> <用户> <GB> <重置日> [HH:MM]
  xrayctl traffic user remove <入站> <用户> [--yes]
  xrayctl traffic user reset <入站> <用户> [--yes]
  xrayctl inbound list            列出入站
  xrayctl inbound add             交互新增入站
  xrayctl inbound show <标签>     查看入站 JSON
  xrayctl inbound rename <旧标签> <新标签>
  xrayctl inbound modify <标签>   修改监听端口/地址
  xrayctl inbound transport <标签> 修改传输与安全方式
  xrayctl inbound delete <标签> [--yes]
  xrayctl outbound list
  xrayctl outbound show <标签>
  xrayctl outbound local <本机IP> [回退IPv4或代理标签]
  xrayctl outbound template show <名称>
  xrayctl outbound add
  xrayctl outbound assign <入站> <出站标签|direct>
  xrayctl outbound inbound list
  xrayctl outbound user list <入站>
  xrayctl outbound user set <入站> <用户> <出站>
  xrayctl outbound user unset <入站> <用户>
  xrayctl outbound user rule list <入站> <用户>
  xrayctl outbound user rule add <入站> <用户> <suffix|exact> <域名[,域名...]> <出站>
  xrayctl outbound user rule delete <入站> <用户> <suffix|exact> <域名[,域名...]>
  xrayctl outbound user restore <入站> <用户> [--yes]
  xrayctl outbound delete <出站标签>
  xrayctl outbound rule list [入站]
  xrayctl outbound rule add <入站> <suffix|exact> <域名[,域名...]> <出站>
  xrayctl outbound rule delete [入站] [suffix|exact] [域名]
  xrayctl client list [标签]
  xrayctl client add [标签]
  xrayctl client rename [标签] [旧名称] [新名称]
  xrayctl client rotate [标签] [用户] [--yes]
  xrayctl client delete [标签] [用户] [--yes]
  xrayctl link [标签] [用户]      输出分享链接
  xrayctl subscription [标签]     输出 Base64 订阅内容
  xrayctl config check|show|edit
  xrayctl backup [文件.tar.gz]
  xrayctl restore [文件.tar.gz] [--yes]
  xrayctl cert list                 列出托管证书
  xrayctl cert issue [域名] [邮箱]   Let's Encrypt 自动签发
  xrayctl cert import [标识] [证书] [私钥]  导入已有证书
  xrayctl cert delete <标识> [--yes] 删除托管证书
  xrayctl cert renew-auto            检查并按需续期已启用自动续期的证书
  xrayctl cert renew <标识>          检查并按需续期单个证书
  xrayctl cert cloudflare            管理 Cloudflare DNS 凭据
  xrayctl bbr                        启用/关闭 BBR（交互式）
  xrayctl obfs [status|logs|install|uninstall] 管理 HTTP 混淆组件
  xrayctl enable|disable
  xrayctl traffic refresh|enable
  xrayctl traffic user show [入站]
  xrayctl traffic user usage <入站> <用户> <本周期已用GB> --yes
  xrayctl traffic default-reset <重置日> <HH:MM>
  xrayctl inbound add <协议> [监听参数] [协议参数]
  xrayctl inbound modify <标签> [--port 端口] [--address 本机IP]
  xrayctl inbound transport <标签> [协议参数] [--yes]
  xrayctl inbound cert <标签> <托管标识> [--sni 域名]
  xrayctl inbound cert <标签> --cert-file 证书 --key-file 私钥 [--sni 域名]
  xrayctl inbound website <标签> show|builtin|URL（别名 camouflage）
  xrayctl inbound hopping <HY2标签> <起始端口-结束端口|off>
  xrayctl inbound bandwidth <HY2标签> <上行Mbps> <下行Mbps>（0 不限）
  xrayctl client add <标签> <用户名> [--password-file 文件或-]
  xrayctl outbound add <socks5|http> --tag 标签 --address 地址 --port 端口 [--user 用户 --password-file 文件或-]
  xrayctl outbound modify <标签> [--address 地址] [--port 端口] [--user 用户 --password-file 文件或- | --no-auth]
  xrayctl outbound delete <标签> --yes
  xrayctl outbound inbound set <入站> <出站>
  xrayctl outbound inbound unset <入站>
  xrayctl outbound template list
  xrayctl outbound template create <名称>
  xrayctl outbound template delete <名称> --yes
  xrayctl outbound template add|remove <名称> <suffix|exact> <域名列表>
  xrayctl outbound template apply|update <入站> <模板> <出站>
  xrayctl outbound template unbind <入站> <模板>
  xrayctl outbound template user-apply <入站> <用户> <模板> <出站>
  xrayctl outbound template user-unbind <入站> <用户> <模板>
  xrayctl outbound template bindings <入站> [用户]
  xrayctl cert issue <域名或IP> <邮箱> --verify http|cloudflare|webroot [--webroot 目录] [--yes]
  xrayctl cert cloudflare status
  xrayctl cert cloudflare set <邮箱> --key-stdin
  xrayctl cert cloudflare delete --yes
  xrayctl bbr status|enable|disable
  xrayctl obfs start|stop|restart|update
  xrayctl obfs uninstall [--yes]
  xrayctl version
%s

支持协议: %s
支持传输: RAW、XHTTP、WebSocket、QUIC (Hysteria2)；支持 TLS 和 REALITY。
`, optionsHelp, a.Protocols.DisplayList())
}

// Dispatch executes a CLI command and returns the process exit code.
func (a *App) dispatch(args []string) int {
	cmd := "menu"
	if len(args) > 0 {
		cmd = args[0]
		args = args[1:]
	}
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	fail := func(err error) int {
		if err == nil {
			return 0
		}
		if errors.Is(err, state.ErrPreview) {
			a.Term.Info("预检通过，未写入配置。")
			return 0
		}
		if errors.Is(err, ui.ErrCancelled) && a.Term.Batch == nil {
			return 0
		}
		if ui.IsReported(err) {
			return 1
		}
		a.Term.Error(err.Error())
		return 1
	}

	// Servers and the interactive menu lock individual operations. Service
	// helpers started synchronously by a transaction must not lock recursively.
	switch cmd {
	case "menu", "help", "-h", "--help", "version", "-v", "--version", "logs",
		"internal-anytls-serve", "internal-naive-serve", "internal-tsubasa-serve", "internal-obfs-serve", "internal-hy2-hop-restore", "internal-hy2-hop-clear", "internal-traffic-watch":
	default:
		lock, err := a.managementLock()
		if err != nil {
			return fail(err)
		}
		defer lock.Release()
	}
	if ok, err := a.extra(cmd, args); ok {
		return fail(err)
	}
	switch cmd {
	case "menu":
		a.MainMenu()
		return 0
	case "help", "-h", "--help":
		a.ShowHelp()
		return 0
	case "version", "-v", "--version":
		_, _ = fmt.Fprintln(a.Term.Out, config.VersionString())
		return 0
	case "install":
		return fail(a.Service.InstallOrUpdateXray(arg(0)))
	case "status":
		if a.Paths.Testing || os.Geteuid() == 0 {
			_ = a.Traffic.RuntimeEnsure()
		}
		a.Service.ShowStatus()
		return 0
	case "start", "stop", "restart", "enable", "disable":
		return fail(a.Service.ServiceAction(cmd))
	case "logs":
		lines := 100
		if arg(0) != "" {
			n, err := strconv.Atoi(arg(0))
			if err != nil || n <= 0 {
				a.Term.Error("日志行数必须是正整数。")
				return 1
			}
			lines = n
		}
		return fail(a.Service.ShowLogs(lines))
	case "traffic":
		return a.dispatchTraffic(args, fail)
	case "inbound":
		return a.dispatchInbound(args, fail)
	case "outbound":
		return a.dispatchOutbound(args, fail)
	case "client":
		return a.dispatchClient(args, fail)
	case "link", "links", "share":
		if err := a.Store.EnsureConfig(); err != nil {
			return fail(err)
		}
		return fail(a.Share.PrintLinks(arg(0), arg(1)))
	case "subscription", "subscribe", "sub":
		if err := a.Store.EnsureConfig(); err != nil {
			return fail(err)
		}
		return fail(a.Share.PrintSubscription(arg(0)))
	case "config":
		return a.dispatchConfig(args, fail)
	case "backup":
		return fail(a.Store.BackupAll(arg(0)))
	case "restore":
		return fail(a.Store.RestoreBackup(arg(0), arg(1) == "--yes"))
	case "cert":
		return a.dispatchCert(args, fail)
	case "bbr":
		return fail(a.Service.ManageBBR())
	case "obfs":
		return a.dispatchObfs(args, fail)
	case "internal-tsubasa-serve":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return fail(tsubasa.Run(ctx, a.Store, arg(0)))
	case "internal-anytls-serve":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return fail(anytls.Run(ctx, a.Store, arg(0)))
	case "internal-naive-serve":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return fail(naive.Run(ctx, a.Store, arg(0)))
	case "internal-obfs-serve":
		return a.runInternalObfsServe(args)
	case "internal-hy2-hop-restore":
		return fail(a.Hy2.RestoreAll())
	case "internal-hy2-hop-clear":
		return fail(a.Hy2.ClearRules())
	case "internal-script-update":
		return fail(a.Service.UpdateScriptResources())
	case "internal-traffic-collect":
		return fail(a.Traffic.Collect())
	case "internal-traffic-ensure":
		return fail(a.Traffic.RuntimeEnsure())
	case "internal-traffic-watch":
		return a.runInternalTrafficWatch()
	default:
		a.Term.Error("未知命令：" + cmd)
		a.ShowHelp()
		return 2
	}
}

func (a *App) dispatchTraffic(args []string, fail func(error) int) int {
	sub := "user"
	if len(args) > 0 {
		sub = args[0]
	}
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch sub {
	case "enable", "start":
		return fail(a.Traffic.Enable(true))
	case "disable", "stop":
		a.Term.Info("流量统计默认开启，不支持关闭。")
		return 0
	case "collect", "refresh":
		return fail(a.Traffic.Refresh())
	case "user":
		action := "show"
		if len(args) > 1 {
			action = args[1]
		}
		switch action {
		case "show":
			return fail(a.Traffic.ShowUsers(arg(2)))
		case "enable":
			return fail(a.Traffic.Enable(true))
		case "set":
			return fail(a.Traffic.SetUserLimit(arg(2), arg(3), arg(4), arg(5), arg(6)))
		case "remove", "delete":
			return fail(a.Traffic.RemoveUserLimit(arg(2), arg(3), arg(4) == "--yes"))
		case "reset":
			return fail(a.Traffic.ResetUser(arg(2), arg(3), arg(4) == "--yes"))
		default:
			a.Term.Error("未知 traffic user 子命令：" + action)
			return 1
		}
	default:
		a.Term.Error("未知 traffic 子命令：" + sub)
		return 1
	}
}

func (a *App) dispatchInbound(args []string, fail func(error) int) int {
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch sub {
	case "list":
		if err := a.Store.EnsureConfig(); err != nil {
			return fail(err)
		}
		return fail(a.Inbound.List())
	case "add":
		return fail(a.Inbound.Add())
	case "show":
		if arg(1) == "" {
			a.Term.Error("请提供入站标签。")
			return 1
		}
		if err := a.Store.EnsureConfig(); err != nil {
			return fail(err)
		}
		return fail(a.Inbound.Show(arg(1)))
	case "rename":
		return fail(a.Inbound.Rename(arg(1), arg(2)))
	case "modify", "edit":
		return fail(a.Inbound.ModifyClientAddress(arg(1), "basic"))
	case "transport", "stream":
		return fail(a.Inbound.ModifyTransport(arg(1)))
	case "delete", "remove":
		return fail(a.Inbound.Delete(arg(1), arg(2) == "--yes"))
	default:
		a.Term.Error("未知 inbound 子命令：" + sub)
		return 1
	}
}

func (a *App) dispatchOutbound(args []string, fail func(error) int) int {
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch sub {
	case "list":
		return fail(a.Outbound.ListOverview())
	case "add":
		return fail(a.Outbound.Add())
	case "assign", "set":
		return fail(a.Outbound.AssignOutbound(arg(1), arg(2)))
	case "delete", "remove":
		return fail(a.Outbound.Delete(arg(1)))
	case "rule":
		action := "list"
		if len(args) > 1 {
			action = args[1]
		}
		switch action {
		case "list":
			return fail(a.Outbound.ListDomainRules(arg(2), false))
		case "add":
			return fail(a.Outbound.AddDomainRule(arg(2), arg(3), arg(4), arg(5), false))
		case "delete", "remove":
			return fail(a.Outbound.DeleteDomainRule(arg(2), arg(3), arg(4), false))
		default:
			a.Term.Error("未知 outbound rule 子命令：" + action)
			return 1
		}
	case "inbound":
		action := "list"
		if len(args) > 1 {
			action = args[1]
		}
		switch action {
		case "list":
			return fail(a.Outbound.ListInboundOutboundStatus())
		case "set":
			return fail(a.Outbound.AssignOutbound(arg(2), arg(3)))
		case "unset", "remove":
			return fail(a.Outbound.RemoveInboundDefaultOutbound(arg(2)))
		default:
			a.Term.Error("未知 outbound inbound 子命令：" + action)
			return 1
		}
	case "user":
		action := "list"
		if len(args) > 1 {
			action = args[1]
		}
		switch action {
		case "list":
			return fail(a.Outbound.UserList(arg(2)))
		case "set":
			return fail(a.Outbound.UserDefaultSet(arg(2), arg(3), arg(4)))
		case "unset":
			return fail(a.Outbound.UserDefaultUnset(arg(2), arg(3)))
		case "restore", "inherit":
			if len(args) > 5 {
				a.Term.Error("用法：xrayctl outbound user restore <入站> <用户> [--yes]")
				return 1
			}
			flagArg := arg(4)
			if flagArg != "" && flagArg != "--yes" {
				a.Term.Error("不支持的恢复继承参数：" + flagArg + "；可使用 --yes。")
				return 1
			}
			return fail(a.Outbound.UserRestore(arg(2), arg(3), flagArg == "--yes"))
		case "rule":
			rAction := "list"
			if len(args) > 2 {
				rAction = args[2]
			}
			switch rAction {
			case "list":
				return fail(a.Outbound.UserDomainList(arg(3), arg(4)))
			case "add":
				return fail(a.Outbound.UserDomainAdd(arg(3), arg(4), arg(5), arg(6), arg(7), ""))
			case "delete", "remove":
				return fail(a.Outbound.UserDomainDelete(arg(3), arg(4), arg(5), arg(6)))
			default:
				a.Term.Error("未知 outbound user rule 子命令：" + rAction)
				return 1
			}
		default:
			a.Term.Error("未知 outbound user 子命令：" + action)
			return 1
		}
	default:
		a.Term.Error("未知 outbound 子命令：" + sub)
		return 1
	}
}

func (a *App) dispatchClient(args []string, fail func(error) int) int {
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch sub {
	case "list":
		if err := a.Store.EnsureConfig(); err != nil {
			return fail(err)
		}
		return fail(a.Inbound.ListClients(arg(1)))
	case "add":
		return fail(a.Inbound.AddClient(arg(1)))
	case "rename":
		return fail(a.Inbound.RenameClient(arg(1), arg(2), arg(3)))
	case "rotate", "reset":
		if len(args) > 4 {
			a.Term.Error("用法：xrayctl client rotate [入站] [用户] [--yes]")
			return 1
		}
		flagArg := arg(3)
		if flagArg != "" && flagArg != "--yes" {
			a.Term.Error("不支持的凭据轮换参数：" + flagArg + "；可使用 --yes。")
			return 1
		}
		return fail(a.Inbound.RotateClientCredential(arg(1), arg(2), flagArg == "--yes"))
	case "delete", "remove":
		return fail(a.Inbound.DeleteClient(arg(1), arg(2), arg(3) == "--yes"))
	default:
		a.Term.Error("未知 client 子命令：" + sub)
		return 1
	}
}

func (a *App) dispatchConfig(args []string, fail func(error) int) int {
	sub := "check"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "check", "test":
		if err := a.Store.EnsureConfig(); err != nil {
			return fail(err)
		}
		cfg, err := a.Store.ReadConfig()
		if err != nil {
			return fail(err)
		}
		if err := a.Store.ValidateCandidate(cfg); err != nil {
			return fail(err)
		}
		a.Term.Info("配置检查通过。")
		return 0
	case "show":
		if err := a.Store.EnsureConfig(); err != nil {
			return fail(err)
		}
		cfg, err := a.Store.ReadConfig()
		if err != nil {
			return fail(err)
		}
		data, err := a.Protocols.MarshalConfig(cfg)
		if err != nil {
			return fail(err)
		}
		_, _ = a.Term.Out.Write(data)
		return 0
	case "edit":
		return fail(a.editConfig())
	default:
		a.Term.Error("未知 config 子命令：" + sub)
		return 1
	}
}

func (a *App) editConfig() error {
	if err := a.Store.EnsureConfig(); err != nil {
		return err
	}
	raw, err := os.ReadFile(a.Paths.ConfigFile)
	if err != nil {
		return err
	}
	tmp, err := a.Store.TempJSONFile()
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp) }()
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	cmd := exec.Command(editor, tmp)
	cmd.Stdin = os.Stdin
	cmd.Stdout = a.Term.Out
	cmd.Stderr = a.Term.Err
	if err := cmd.Run(); err != nil {
		return err
	}
	edited, err := os.ReadFile(tmp)
	if err != nil {
		return err
	}
	if string(edited) == string(raw) {
		a.Term.Info("配置未更改。")
		return nil
	}
	candidate, err := jsonx.ReadObject(tmp)
	if err != nil {
		return fmt.Errorf("JSON 解析失败：%w", err)
	}
	if err := a.Protocols.DecodeConfig(candidate); err != nil {
		return err
	}
	if err := a.Store.Commit(candidate, &state.MetaMutator{Name: "apply_candidate"}); err != nil {
		return err
	}
	a.Traffic.AfterConfigChange("", "")
	a.Term.Info("配置已应用。")
	return nil
}

func (a *App) dispatchCert(args []string, fail func(error) int) int {
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch sub {
	case "list":
		return fail(a.Cert.List())
	case "issue":
		return fail(a.Cert.Issue(arg(1), arg(2)))
	case "import":
		return fail(a.Cert.Import(arg(1), arg(2), arg(3)))
	case "delete", "remove":
		return fail(a.Cert.Delete(arg(1), arg(2) == "--yes"))
	case "renew-auto":
		return fail(a.Cert.RenewAll())
	case "renew":
		status, err := a.Cert.RenewOne(arg(1))
		if err != nil {
			return fail(err)
		}
		if status != "" {
			a.Term.Info(status)
		}
		return 0
	case "cloudflare":
		a.CloudflareMenu()
		return 0
	default:
		a.Term.Error("未知 cert 子命令：" + sub)
		return 1
	}
}

func (a *App) dispatchObfs(args []string, fail func(error) int) int {
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch sub {
	case "status":
		a.Obfs.ShowStatus()
		return 0
	case "logs":
		lines := 100
		if arg(1) != "" {
			n, err := strconv.Atoi(arg(1))
			if err != nil || n <= 0 {
				a.Term.Error("日志行数必须是正整数。")
				return 1
			}
			lines = n
		}
		return fail(a.Obfs.ShowLogsForTag(lines, arg(2)))
	case "install", "update":
		return fail(a.Obfs.EnsureInstalled())
	case "uninstall", "remove":
		return fail(a.Obfs.UninstallComponent(arg(1) == "--yes"))
	case "restart", "start", "stop":
		if err := a.Obfs.SyncAction(sub); err != nil {
			return fail(err)
		}
		a.Term.Info("obfs-server 服务操作完成：" + sub)
		return 0
	default:
		a.Term.Error("未知 obfs 子命令：" + sub)
		return 1
	}
}

func (a *App) runInternalObfsServe(args []string) int {
	fs := flag.NewFlagSet("internal-obfs-serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	listen := fs.String("s", "", "listen IP address")
	port := fs.Int("p", 0, "listen port")
	backendPort := fs.Int("backend-port", 0, "local backend port")
	if err := fs.Parse(args); err != nil {
		a.Term.Error("参数无效：" + err.Error())
		return 2
	}
	if *port < 1 || *port > 65535 || *backendPort < 1 || *backendPort > 65535 {
		a.Term.Error("internal-obfs-serve 需要有效的 -p 和 --backend-port。")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := shadowsocks.ListenAndServe(ctx, *listen, *port, *backendPort, shadowsocks.RelayConfig{}); err != nil {
		a.Term.Error(err.Error())
		return 1
	}
	return 0
}

func (a *App) runInternalTrafficWatch() int {
	if !a.Paths.Testing && os.Geteuid() != 0 {
		a.Term.Error("internal-traffic-watch 需要 root 权限。")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	interval := time.Duration(a.Paths.TrafficCollectSecs) * time.Second
	if interval <= 0 {
		interval = 10 * time.Second
	}
	for a.Traffic.IsEnabled() {
		_ = a.withManagementLock(a.Traffic.Collect)
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = a.withManagementLock(a.Traffic.Collect)
			return 0
		case <-timer.C:
		}
	}
	return 0
}
