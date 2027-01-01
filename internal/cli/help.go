package cli

import (
	"fmt"
	"slices"
	"strings"
)

type helpEntry struct {
	path, args, detail, example string
}

const guide = `xrayctl - Xray Linux 管理脚本
直接运行 xrayctl 打开菜单。使用 xrayctl help <命令路径> 或 xrayctl <命令路径> --help 查看详情。
  xrayctl inbound add naive --help
  xrayctl help traffic user usage
  xrayctl help all    输出完整离线手册，包括全部示例
<参数> 必填，[参数] 可选，| 表示任选一个。示例中的名称、IP、域名和路径请替换成本机实际值。
用法按非交互方式列出，命令路径不含实际参数值。管理配置和服务通常需要 root 权限。
自动化建议先查 xrayctl inbound list --json 和 xrayctl client list <标签> --json，写入前备份，写入后复查。
--non-interactive 禁止向导，缺少必需参数时报错。--json 同时禁止交互，返回 ok、code、dryRun、output、error，部分查询另有 data。
--dry-run 仅用于标明支持预检的命令。--yes 仅用于标明支持确认的操作。请检查退出码，避免将凭据、链接、订阅和配置写入日志。`

func supportsPreview(key string) bool {
	switch key {
	case "inbound transport", "inbound website", "inbound modify", "inbound cert", "inbound bandwidth", "inbound hopping", "inbound add", "client add", "outbound add", "outbound modify":
		return true
	}
	return false
}

func (h helpEntry) preview() bool {
	return supportsPreview(h.path) || strings.HasPrefix(h.path, "inbound add ") || strings.HasPrefix(h.path, "outbound add ")
}

func (h helpEntry) usage() string {
	s := strings.TrimSpace("xrayctl " + h.path + " " + h.args)
	if h.preview() {
		s += " [--dry-run]"
	}
	return s
}

func (a *App) ShowHelp() {
	fmt.Fprintln(a.Term.Out, guide)
	group := ""
	for _, h := range manual {
		g, _, _ := strings.Cut(h.path, " ")
		if group != g && strings.Contains(h.path, " ") {
			fmt.Fprintln(a.Term.Out)
		}
		group = g
		fmt.Fprintln(a.Term.Out, "  "+h.usage())
	}
	fmt.Fprintln(a.Term.Out, "\n支持协议:", a.Protocols.DisplayList())
}

func helpRequested(argv []string) bool {
	first := true
	for _, arg := range argv {
		switch arg {
		case "--help", "-h":
			return true
		case "--json", "--dry-run", "--non-interactive":
			continue
		case "help":
			if first {
				return true
			}
		}
		first = false
	}
	return false
}

func (a *App) commandHelp(argv []string) int {
	var words []string
	for _, arg := range argv {
		switch arg {
		case "--help", "-h", "--json", "--dry-run", "--non-interactive":
			continue
		}
		words = append(words, arg)
	}
	if len(words) > 0 && words[0] == "help" && (len(words) > 1 || !slices.Contains(argv, "--help") && !slices.Contains(argv, "-h")) {
		words = words[1:]
	}
	if len(words) == 0 {
		a.ShowHelp()
		return 0
	}
	query := strings.Join(words, " ")
	for _, alias := range helpAliases {
		if query == alias[0] || strings.HasPrefix(query, alias[0]+" ") {
			query = alias[1] + strings.TrimPrefix(query, alias[0])
			break
		}
	}
	out := a.Term.Out
	all := query == "all"
	if all {
		fmt.Fprintln(out, guide)
	}
	found := false
	for _, h := range manual {
		if all || h.path == query {
			found = true
			fmt.Fprintf(out, "\n用法  %s\n%s\n", h.usage(), h.detail)
			for _, alias := range helpAliases {
				if alias[1] == h.path {
					fmt.Fprintln(out, "别名  xrayctl "+alias[0])
				}
			}
			if h.preview() {
				fmt.Fprintln(out, "--dry-run  仅校验已有环境中的候选配置，不提交、不验证远端连通性。自动生成的值在正式执行时可能变化。")
			}
			fmt.Fprintln(out, "示例")
			for _, args := range strings.Split(h.example, "\n") {
				fmt.Fprintln(out, "  "+strings.TrimSpace("xrayctl "+h.path+" "+args))
			}
		}
	}
	if all {
		return 0
	}
	children := false
	for _, h := range manual {
		if strings.HasPrefix(h.path, query+" ") {
			if !children {
				fmt.Fprintln(out, "\n子命令（在命令路径后加 --help 查看详情和示例）")
			}
			children = true
			fmt.Fprintln(out, "  "+h.usage())
		}
	}
	if !found && !children {
		a.Term.Error("未找到该帮助主题。请用 xrayctl help 查看命令路径，不要带实际标签或参数值。")
		return 2
	}
	fmt.Fprintln(out, "\n自动化可加 --json（含 --non-interactive），检查退出码与 ok。交互专用操作除外。")
	return 0
}

var helpAliases = [][2]string{
	{"-v", "version"}, {"--version", "version"}, {"links", "link"}, {"share", "link"}, {"sub", "subscription"}, {"subscribe", "subscription"},
	{"traffic start", "traffic enable"}, {"traffic stop", "traffic disable"}, {"traffic collect", "traffic refresh"}, {"traffic user delete", "traffic user remove"},
	{"inbound edit", "inbound modify"}, {"inbound stream", "inbound transport"}, {"inbound camouflage", "inbound website"}, {"inbound remove", "inbound delete"},
	{"inbound add hysteria2", "inbound add hy2"}, {"inbound add hysteria", "inbound add hy2"}, {"inbound add shadowsocks", "inbound add ss2022"}, {"inbound add socks", "inbound add socks5"}, {"outbound add socks", "outbound add socks5"},
	{"client reset", "client rotate"}, {"client remove", "client delete"}, {"outbound set", "outbound assign"}, {"outbound remove", "outbound delete"},
	{"outbound inbound remove", "outbound inbound unset"}, {"outbound rule remove", "outbound rule delete"}, {"outbound user inherit", "outbound user restore"}, {"outbound user rule remove", "outbound user rule delete"},
	{"config test", "config check"}, {"cert remove", "cert delete"}, {"obfs remove", "obfs uninstall"},
}
