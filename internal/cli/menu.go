package cli

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/inbound"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/outbound"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/traffic"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

func (a *App) reportErr(err error) {
	if err != nil && !errors.Is(err, ui.ErrCancelled) && !ui.IsReported(err) {
		a.Term.Error(err.Error())
	}
}

func (a *App) reportAndPause(err error) {
	if err == nil || errors.Is(err, ui.ErrCancelled) {
		return
	}
	a.reportErr(err)
	a.Term.Pause()
}

func (a *App) runAction(fn func() error) bool {
	if err := a.withManagementLock(fn); err != nil {
		a.reportErr(err)
		return false
	}
	return true
}

func (a *App) runMenuAction(fn func() error) {
	err := a.withManagementLock(fn)
	if errors.Is(err, ui.ErrCancelled) {
		return
	}
	a.reportErr(err)
	a.Term.Pause()
}

func (a *App) readMenuChoice(max int) (int, bool) {
	for {
		line, err := a.Term.ReadLine("  请选择: ")
		if err != nil {
			return 0, false
		}
		line = strings.TrimSpace(line)
		if line == "" {
			return -1, true
		}
		n, err := strconv.Atoi(line)
		if err == nil && n >= 0 && n <= max {
			return n, true
		}
		a.Term.Warn("无效选项。")
	}
}

// MainMenu renders the top-level interactive console.
func (a *App) MainMenu() {
	for {
		a.Term.ClearScreen()
		a.Term.Page("xrayctl · Xray Linux 管理控制台  v" + config.Version)
		a.Service.ShowMainSummary()
		a.Service.ShowMainInbounds()
		a.Term.MenuGroup("代理与路由")
		a.Term.MenuItem(1, "入站管理")
		a.Term.MenuItem(2, "出站管理")
		a.Term.MenuGroup("安全与证书")
		a.Term.MenuItem(3, "TLS 证书")
		a.Term.MenuGroup("流量与配额")
		a.Term.MenuItem(4, "流量限制")
		a.Term.MenuGroup("系统与运维")
		a.Term.MenuItem(5, "服务管理")
		a.Term.MenuItem(6, "卸载")
		a.Term.MenuFooter("退出")
		choice, ok := a.readMenuChoice(6)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			a.InboundMenu()
		case 2:
			a.OutboundMenu()
		case 3:
			a.CertMenu()
		case 4:
			a.TrafficLimitMenu()
		case 5:
			a.ServiceMenu()
		case 6:
			a.Term.ClearScreen()
			a.runMenuAction(a.Uninstall.Run)
		}
	}
}

// InboundMenu lists and manages inbounds.
func (a *App) InboundMenu() {
	for {
		a.Term.ClearScreen()
		a.Term.Page("入站管理")
		_ = a.Inbound.List()
		_, _ = fmt.Fprintln(a.Term.Out)
		a.Term.KV("配置文件", a.Paths.ConfigFile, 10)
		a.Term.MenuGroup("节点管理")
		a.Term.MenuItem(1, "新增入站")
		a.Term.MenuItem(2, "管理已有入站")
		a.Term.MenuGroup("交付与清理")
		a.Term.MenuItem(3, "全部分享链接")
		a.Term.MenuItem(4, "删除入站")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(4)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			a.runMenuAction(a.Inbound.Add)
		case 2:
			tag, err := a.Inbound.SelectInbound(inbound.FilterAll)
			if err == nil && tag != "" {
				a.ManageInboundMenu(tag)
			} else if err != nil {
				a.reportAndPause(err)
			}
		case 3:
			a.runMenuAction(a.Share.PrintAllLinks)
		case 4:
			a.runMenuAction(func() error { return a.Inbound.Delete("", false) })
		}
	}
}

func (a *App) lookupInbound(tag string) (map[string]any, protocol.Protocol, error) {
	cfg, err := a.Store.ReadConfig()
	if err != nil {
		return nil, nil, err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return nil, nil, fmt.Errorf("入站不存在：%s", tag)
	}
	protoID := jsonx.String(inb, "protocol")
	p, ok := a.Protocols.Get(protoID)
	if !ok {
		return inb, nil, fmt.Errorf("不支持的入站协议：%s", protoID)
	}
	return inb, p, nil
}

// ManageInboundMenu renders a single capability-driven menu for every registered protocol.
func (a *App) ManageInboundMenu(tag string) {
	current := tag
	for a.Inbound.Exists(current) {
		a.Term.ClearScreen()
		inb, p, err := a.lookupInbound(current)
		if err != nil {
			a.Term.Warn(err.Error())
			a.Term.Pause()
			return
		}
		if err := p.ValidateInbound(inb); err != nil {
			a.Term.Warn(err.Error())
			a.Term.Pause()
			return
		}
		caps := p.Capabilities()
		a.Term.Page("入站 · " + current)
		a.Service.ShowNodeSummary(current)

		hasUsers := caps.UserModel != protocol.UserModelNone && p.IsUserEligible(inb)
		if caps.UserModel == protocol.UserModelAccounts {
			authLabel := "noauth"
			if hasUsers {
				authLabel = "password"
			}
			a.Term.KV("认证方式", authLabel, 10)
		}
		hasTLS := caps.SupportsStream && protocol.UsesTLS(inb)
		shareLabel := caps.ClientConfigLabel
		if shareLabel == "" {
			shareLabel = "分享信息"
		}

		type action struct {
			group string
			label string
			run   func()
		}
		var actions []action
		if hasUsers {
			actions = append(actions,
				action{group: "交付与用户", label: shareLabel, run: func() {
					a.runMenuAction(func() error { return a.Share.PrintLinks(current, "") })
				}},
				action{group: "交付与用户", label: "用户管理", run: func() {
					a.ClientMenu(current)
				}},
				action{group: "配置与诊断", label: "修改入站信息", run: func() {
					a.ModifyInboundMenu(&current, p)
				}},
			)
		} else {
			actions = append(actions,
				action{group: "交付与配置", label: shareLabel, run: func() {
					a.runMenuAction(func() error { return a.Share.PrintLinks(current, "") })
				}},
				action{group: "交付与配置", label: "修改入站信息", run: func() {
					a.ModifyInboundMenu(&current, p)
				}},
			)
		}
		if hasTLS {
			actions = append(actions, action{group: "配置与诊断", label: "证书管理", run: func() {
				a.ManageInboundCertMenu(current)
			}})
		}
		jsonGroup := "配置与诊断"
		if !hasUsers {
			jsonGroup = "交付与配置"
		}
		actions = append(actions, action{group: jsonGroup, label: "查看 JSON", run: func() {
			a.runMenuAction(func() error { return a.Inbound.Show(current) })
		}})

		lastGroup := ""
		for i, act := range actions {
			if act.group != lastGroup {
				a.Term.MenuGroup(act.group)
				lastGroup = act.group
			}
			a.Term.MenuItem(i+1, act.label)
		}
		a.Term.MenuFooter("返回")

		choice, ok := a.readMenuChoice(len(actions))
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		actions[choice-1].run()
	}
}

// ModifyInboundMenu displays sequentially numbered core actions plus protocol-contributed
// header rows, menu items, and actions (preserving each item's Num as its internal action ID).
func (a *App) ModifyInboundMenu(parentTag *string, p protocol.Protocol) {
	current := *parentTag
	for a.Inbound.Exists(current) {
		a.Term.ClearScreen()
		cfg, err := a.Store.ReadConfig()
		if err != nil {
			a.reportAndPause(err)
			return
		}
		_, inb := jsonx.FindInbound(cfg, current)
		if inb == nil {
			return
		}
		a.Term.Page("修改入站信息 · " + current)
		mctx := &protocol.MenuActionContext{
			Tag:                current,
			RunModifyTransport: a.Inbound.ModifyTransport,
			RunHy2HopConfigure: func(tag string) error { return a.Hy2.ConfigureHopping(tag, false) },
			RunHy2ModifyBW:     a.Hy2.ModifyBandwidth,
			HopRangeForTag:     a.Hy2.HopRangeForTag,
		}
		for _, row := range p.ModifyMenuHeader(mctx, inb) {
			a.Term.KV(row.Key, row.Value, 12)
		}

		type action struct {
			group string
			label string
			run   func()
		}
		actions := []action{
			{group: "基础与网络", label: "修改入站名称", run: func() {
				newTag, err := a.Inbound.PromptRenamedTag(current)
				if err != nil {
					return
				}
				if a.runAction(func() error { return a.Inbound.Rename(current, newTag) }) {
					if newTag != current && !a.Inbound.Exists(current) && a.Inbound.Exists(newTag) {
						current = newTag
						*parentTag = newTag
					}
				}
				a.Term.Pause()
			}},
		}
		if !protocol.UsesTLS(inb) {
			actions = append(actions, action{group: "基础与网络", label: "修改客户端连接地址", run: func() {
				a.runMenuAction(func() error { return a.Inbound.ModifyClientAddress(current, "address") })
			}})
		}
		actions = append(actions, action{group: "基础与网络", label: "修改监听端口", run: func() {
			a.runMenuAction(func() error { return a.Inbound.ModifyClientAddress(current, "port") })
		}})

		items := p.ModifyMenuItems(current)
		if len(items) == 0 && p.Capabilities().SupportsTransportEdit {
			items = []protocol.ExtraMenuItem{{Group: "传输与安全", Num: 3, Label: "修改传输/安全"}}
		}
		for _, it := range items {
			itemNum := it.Num
			group := it.Group
			if group == "" {
				group = "扩展设置"
			}
			actions = append(actions, action{group: group, label: it.Label, run: func() {
				a.runMenuAction(func() error {
					if it.Edit != nil {
						// Re-read under the management lock to preserve intervening edits.
						latest, err := a.Store.ReadConfig()
						if err != nil {
							return err
						}
						_, node := jsonx.FindInbound(latest, current)
						if node == nil || jsonx.String(node, "protocol") != jsonx.String(inb, "protocol") {
							return errors.New("入站已变更，请重新选择")
						}
						changed, err := it.Edit(a.Term, node)
						if err != nil || !changed {
							return err
						}
						return a.Store.Commit(latest, nil)
					}
					handled, err := p.ModifyMenuAction(mctx, itemNum)
					if handled {
						return err
					}
					if itemNum == 3 && p.Capabilities().SupportsTransportEdit {
						return a.Inbound.ModifyTransport(current)
					}
					return nil
				})
			}})
		}

		lastGroup := ""
		for i, act := range actions {
			if act.group != lastGroup {
				a.Term.MenuGroup(act.group)
				lastGroup = act.group
			}
			a.Term.MenuItem(i+1, act.label)
		}
		a.Term.MenuFooter("返回")

		choice, ok := a.readMenuChoice(len(actions))
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		actions[choice-1].run()
	}
}

// ClientMenu manages authenticated users for an inbound.
func (a *App) ClientMenu(tag string) {
	for a.Inbound.Exists(tag) {
		a.Term.ClearScreen()
		a.Term.Page("用户管理 · " + tag)
		_ = a.Inbound.ListClientsBody(tag)
		a.Term.MenuGroup("凭据操作")
		a.Term.MenuItem(1, "添加用户")
		a.Term.MenuItem(2, "重命名用户")
		a.Term.MenuItem(3, "更换 UUID/密码")
		a.Term.MenuItem(4, "删除用户")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(4)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			a.runMenuAction(func() error { return a.Inbound.AddClient(tag) })
		case 2:
			a.runMenuAction(func() error { return a.Inbound.RenameClient(tag, "", "") })
		case 3:
			a.runMenuAction(func() error { return a.Inbound.RotateClientCredential(tag, "", false) })
		case 4:
			a.runMenuAction(func() error { return a.Inbound.DeleteClient(tag, "", false) })
		}
	}
}

// OutboundMenu manages outbounds, routing rules, and domain templates.
func (a *App) OutboundMenu() {
	for {
		a.Term.ClearScreen()
		a.Term.Page("出站管理")
		_ = a.Outbound.ListOverviewBody()
		a.Term.MenuGroup("操作")
		a.Term.MenuItem(1, "设置入站出站")
		a.Term.MenuItem(2, "用户域名模板库")
		a.Term.MenuItem(3, "添加代理出站 (SOCKS5/HTTP)")
		a.Term.MenuItem(4, "查看出站详情")
		a.Term.MenuItem(5, "删除出站")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(5)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			a.InboundOutboundMenu()
		case 2:
			a.TemplateLibraryMenu()
		case 3:
			a.runMenuAction(a.Outbound.Add)
		case 4:
			a.runMenuAction(func() error { return a.Outbound.ShowDetails("") })
		case 5:
			a.runMenuAction(func() error { return a.Outbound.Delete("") })
		}
	}
}

// InboundOutboundMenu picks an inbound to configure routing policies.
func (a *App) InboundOutboundMenu() {
	if err := a.withManagementLock(a.Store.EnsureConfig); err != nil {
		a.reportErr(err)
		a.Term.Pause()
		return
	}
	tags := a.Outbound.InboundTags()
	if len(tags) == 0 {
		a.Term.Info("还没有可管理的入站。")
		a.Term.Pause()
		return
	}
	if len(tags) == 1 {
		a.InboundOutboundDetailMenu(tags[0])
		return
	}
	idx, err := a.Term.Choose("选择入站", tags...)
	if err != nil {
		return
	}
	a.InboundOutboundDetailMenu(tags[idx-1])
}

func (a *App) renderTemplateBindings(inboundTag, identity, indent string) {
	cfg, err := a.Store.ReadConfig()
	if err != nil {
		_, _ = fmt.Fprintln(a.Term.Out, indent+a.Term.Badge("muted", "无"))
		return
	}
	var pairs [][2]string
	if identity == "" {
		pairs = a.Outbound.InboundTemplateBindings(inboundTag)
	} else {
		pairs = a.Outbound.UserTemplateBindings(inboundTag, identity)
	}
	if len(pairs) == 0 {
		_, _ = fmt.Fprintln(a.Term.Out, indent+a.Term.Badge("muted", "无"))
		return
	}
	for _, p := range pairs {
		_, _ = fmt.Fprintf(a.Term.Out, "%s%s → %s\n", indent, p[0], outbound.DisplayName(cfg, p[1]))
	}
}

// InboundOutboundDetailMenu shows public and per-user routing overview for an inbound.
func (a *App) InboundOutboundDetailMenu(tag string) {
	for a.Inbound.Exists(tag) {
		cfg, err := a.Store.ReadConfig()
		if err != nil {
			a.reportAndPause(err)
			return
		}
		a.Term.ClearScreen()
		a.Term.Page("出站管理 · " + tag)
		a.Term.Section("入站公共策略")
		fallback := outbound.DisplayName(cfg, outbound.InboundDefault(cfg, tag))
		publicCount := 0
		for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
			r, _ := raw.(map[string]any)
			tags := jsonx.StringSlice(r, "inboundTag")
			if len(tags) == 1 && tags[0] == tag && strings.HasPrefix(jsonx.String(r, "ruleTag"), "xrayctl-domain:") && jsonx.String(r, "template") == "" {
				publicCount++
			}
		}
		a.Term.KV("默认出站", fallback, 10)
		a.Term.KV("分流规则", fmt.Sprintf("%d 条", publicCount), 10)
		a.Term.Section("公共模板")
		a.renderTemplateBindings(tag, "", "  ")
		a.Term.Section("用户策略")
		labels := a.Outbound.UserLabels(tag)
		if len(labels) == 0 {
			_, _ = fmt.Fprintln(a.Term.Out, "  "+a.Term.Badge("muted", "暂无认证用户"))
		} else {
			for i, label := range labels {
				if i > 0 {
					_, _ = fmt.Fprintln(a.Term.Out)
				}
				_, _ = fmt.Fprintf(a.Term.Out, "  ▸ %s\n", label)
				id, idErr := a.Outbound.UserIdentity(cfg, tag, label)
				if idErr != nil || id == "" {
					_, _ = fmt.Fprintln(a.Term.Out, "    默认出站：未知\n    分流规则：未知\n    已用模板：")
					_, _ = fmt.Fprintln(a.Term.Out, "      "+a.Term.Badge("muted", "无"))
					continue
				}
				def := a.Outbound.UserDefault(cfg, tag, id)
				dispDef := "跟随入站（" + fallback + "）"
				if def != "" {
					dispDef = outbound.DisplayName(cfg, def)
				}
				uCount := len(outbound.UserDomainRules(cfg, tag, id, true))
				_, _ = fmt.Fprintf(a.Term.Out, "    默认出站：%s\n    分流规则：%d 条\n    已用模板：\n", dispDef, uCount)
				a.renderTemplateBindings(tag, id, "      ")
			}
		}
		a.Term.MenuGroup("出站策略操作")
		a.Term.MenuItem(1, "设置默认出站")
		a.Term.MenuItem(2, "公共域名分流")
		a.Term.MenuItem(3, "用户出站管理")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(3)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			a.runMenuAction(func() error { return a.Outbound.AssignOutbound(tag, "") })
		case 2:
			a.DomainRuleDetailMenu(tag)
		case 3:
			a.inboundUserOutboundPicker(tag)
		}
	}
}

func (a *App) inboundUserOutboundPicker(tag string) {
	labels := a.Outbound.UserLabels(tag)
	if len(labels) == 0 {
		a.Term.Info("该入站没有可识别的认证用户。")
		a.Term.Pause()
		return
	}
	if len(labels) == 1 {
		a.UserOutboundDetailMenu(tag, labels[0])
		return
	}
	idx, err := a.Term.Choose("选择用户", labels...)
	if err != nil {
		return
	}
	a.UserOutboundDetailMenu(tag, labels[idx-1])
}

// UserOutboundDetailMenu manages a single user's default outbound, templates, and domain rules.
func (a *App) UserOutboundDetailMenu(tag, label string) {
	for {
		cfg, err := a.Store.ReadConfig()
		if err != nil {
			a.reportAndPause(err)
			return
		}
		id, err := a.Outbound.UserIdentity(cfg, tag, label)
		if err != nil {
			a.reportAndPause(err)
			return
		}
		a.Term.ClearScreen()
		def := a.Outbound.UserDefault(cfg, tag, id)
		dispDef := "跟随入站（" + outbound.DisplayName(cfg, outbound.InboundDefault(cfg, tag)) + "）"
		if def != "" {
			dispDef = outbound.DisplayName(cfg, def)
		}
		a.Term.Page("用户出站管理 · " + label)
		a.Term.KV("默认出站", dispDef, 10)
		a.Term.Section("已应用模板")
		a.renderTemplateBindings(tag, id, "  ")
		a.Term.Section("直接域名规则")
		a.Outbound.PrintUserDomainRules(cfg, tag, id, true)
		a.Term.MenuGroup("用户分流配置")
		a.Term.MenuItem(1, "设置默认出站")
		a.Term.MenuItem(2, "管理模板")
		a.Term.MenuItem(3, "添加规则")
		a.Term.MenuItem(4, "删除规则")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(4)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			a.runMenuAction(func() error { return a.Outbound.UserDefaultSet(tag, label, "") })
		case 2:
			a.UserTemplateMenu(tag, label, id)
		case 3:
			a.userDomainAddMenu(tag, label)
		case 4:
			a.userDomainDeleteMenu(tag, label, id)
		}
	}
}

func (a *App) userDomainAddMenu(tag, label string) {
	idx, err := a.Term.Choose("匹配方式", "域名及所有子域名", "仅精确域名")
	if err != nil {
		return
	}
	match := "suffix"
	if idx == 2 {
		match = "exact"
	}
	domains, err := a.Outbound.PromptDomainList()
	if err != nil {
		return
	}
	outTag, localIP, err := a.Outbound.SelectOutbound(true, true, true, "", "domain")
	if err != nil {
		a.reportAndPause(err)
		return
	}
	a.runMenuAction(func() error { return a.Outbound.UserDomainAdd(tag, label, match, domains, outTag, localIP) })
}

func (a *App) userDomainDeleteMenu(tag, label, identity string) {
	cfg, err := a.Store.ReadConfig()
	if err != nil {
		a.reportErr(err)
		a.Term.Pause()
		return
	}
	items := outbound.UserDomainRules(cfg, tag, identity, true)
	display := make([]string, len(items))
	for i, rule := range items {
		display[i] = fmt.Sprintf("%s（%s → %s）", rule.Domain, rule.MatchLabel(), outbound.DisplayName(cfg, rule.Outbound))
	}
	if len(items) == 0 {
		a.Term.Info("还没有可删除的直接域名规则。")
		a.Term.Pause()
		return
	}
	choice := 0
	if len(items) > 1 {
		idx, err := a.Term.Choose("选择要删除的域名规则", display...)
		if err != nil {
			return
		}
		choice = idx - 1
	}
	del := items[choice]
	_, _ = fmt.Fprintf(a.Term.Out, "\n  将要删除：%s\n", display[choice])
	ok, err := a.Term.Confirm("确认删除？", true)
	if err != nil {
		return
	}
	if !ok {
		a.Term.Info("已取消。")
		a.Term.Pause()
		return
	}
	a.runMenuAction(func() error { return a.Outbound.UserDomainDelete(tag, label, del.Match, del.Domain) })
}

// UserTemplateMenu manages template bindings for one user.
func (a *App) UserTemplateMenu(tag, label, identity string) {
	for {
		a.Term.ClearScreen()
		a.Term.Page("用户模板 · " + label)
		a.Term.Section("已应用模板")
		a.renderTemplateBindings(tag, identity, "  ")
		a.Term.MenuGroup("模板操作")
		a.Term.MenuItem(1, "应用模板")
		a.Term.MenuItem(2, "移除模板")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(2)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			name, err := a.selectDomainTemplate()
			if err != nil {
				a.reportAndPause(err)
				continue
			}
			outTag, localIP, err := a.Outbound.SelectOutbound(true, true, true, "", "domain")
			if err != nil {
				a.reportAndPause(err)
				continue
			}
			a.runMenuAction(func() error { return a.Outbound.ApplyUserTemplate(tag, label, name, outTag, localIP) })
		case 2:
			pairs := a.Outbound.UserTemplateBindings(tag, identity)
			if len(pairs) == 0 {
				a.Term.Info("该用户没有已应用模板。")
				a.Term.Pause()
				continue
			}
			names := make([]string, 0, len(pairs))
			for _, p := range pairs {
				names = append(names, p[0])
			}
			name := names[0]
			if len(names) > 1 {
				idx, err := a.Term.Choose("选择要移除的模板", names...)
				if err != nil {
					continue
				}
				name = names[idx-1]
			}
			yes, err := a.Term.Confirm(fmt.Sprintf("从用户 %s 移除模板 %s？", label, name), true)
			if err != nil {
				continue
			}
			if !yes {
				a.Term.Info("已取消。")
				a.Term.Pause()
				continue
			}
			a.runMenuAction(func() error { return a.Outbound.RemoveUserTemplate(tag, label, name) })
		}
	}
}

// DomainRuleDetailMenu manages public domain rules and templates on an inbound.
func (a *App) DomainRuleDetailMenu(tag string) {
	for a.Inbound.Exists(tag) {
		a.Term.ClearScreen()
		a.Term.Page("域名分流 · " + tag)
		a.Term.Section("已应用模板")
		a.renderTemplateBindings(tag, "", "  ")
		a.Term.Section("直接域名规则")
		_ = a.Outbound.ListDomainRulesBody(tag, true)
		a.Term.MenuGroup("分流规则操作")
		a.Term.MenuItem(1, "管理模板")
		a.Term.MenuItem(2, "添加规则")
		a.Term.MenuItem(3, "删除规则")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(3)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			a.InboundTemplateManageMenu(tag)
		case 2:
			a.runMenuAction(func() error { return a.Outbound.AddDomainRule(tag, "", "", "", true) })
		case 3:
			a.runMenuAction(func() error { return a.Outbound.DeleteDomainRule(tag, "", "", true) })
		}
	}
}

func (a *App) selectDomainTemplate() (string, error) {
	list := a.Outbound.ListTemplates()
	if len(list) == 0 {
		return "", errors.New("还没有模板。")
	}
	names := make([]string, 0, len(list))
	for _, t := range list {
		names = append(names, t.Name)
	}
	if len(names) == 1 {
		return names[0], nil
	}
	idx, err := a.Term.Choose("选择模板", names...)
	if err != nil {
		return "", err
	}
	return names[idx-1], nil
}

func (a *App) selectInboundTemplate(tag string) (string, error) {
	pairs := a.Outbound.InboundTemplateBindings(tag)
	if len(pairs) == 0 {
		return "", errors.New("当前入站还没有应用模板。")
	}
	names := make([]string, 0, len(pairs))
	for _, p := range pairs {
		names = append(names, p[0])
	}
	if len(names) == 1 {
		return names[0], nil
	}
	idx, err := a.Term.Choose("选择模板", names...)
	if err != nil {
		return "", err
	}
	return names[idx-1], nil
}

// InboundTemplateManageMenu adds, removes, or updates templates bound to an inbound.
func (a *App) InboundTemplateManageMenu(tag string) {
	for a.Inbound.Exists(tag) {
		a.Term.ClearScreen()
		a.Term.Page("入站模板 · " + tag)
		a.Term.Section("已应用模板")
		a.renderTemplateBindings(tag, "", "  ")
		a.Term.MenuGroup("模板操作")
		a.Term.MenuItem(1, "添加模板")
		a.Term.MenuItem(2, "移除模板")
		a.Term.MenuItem(3, "修改出站")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(3)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			name, err := a.selectDomainTemplate()
			if err != nil {
				a.reportAndPause(err)
				continue
			}
			outTag, localIP, err := a.Outbound.SelectOutbound(true, true, true, "", "domain")
			if err != nil {
				a.reportAndPause(err)
				continue
			}
			a.runMenuAction(func() error { return a.Outbound.ApplyInboundTemplate(tag, name, outTag, localIP) })
		case 2:
			name, err := a.selectInboundTemplate(tag)
			if err != nil {
				a.reportAndPause(err)
				continue
			}
			yes, err := a.Term.Confirm(fmt.Sprintf("从入站 %s 移除模板 %s？", tag, name), true)
			if err != nil {
				continue
			}
			if !yes {
				a.Term.Info("已取消。")
				a.Term.Pause()
				continue
			}
			a.runMenuAction(func() error { return a.Outbound.RemoveInboundTemplate(tag, name) })
		case 3:
			name, err := a.selectInboundTemplate(tag)
			if err != nil {
				a.reportAndPause(err)
				continue
			}
			outTag, localIP, err := a.Outbound.SelectOutbound(true, true, true, "", "domain")
			if err != nil {
				a.reportAndPause(err)
				continue
			}
			a.runMenuAction(func() error { return a.Outbound.UpdateInboundTemplateOutbound(tag, name, outTag, localIP) })
		}
	}
}

// TemplateLibraryMenu manages reusable domain templates.
func (a *App) TemplateLibraryMenu() {
	for {
		a.Term.ClearScreen()
		a.Term.Page("模板库")
		a.Term.Section("现有模板")
		templates := a.Outbound.ListTemplates()
		if len(templates) == 0 {
			_, _ = fmt.Fprintln(a.Term.Out, "  "+a.Term.Badge("muted", "暂无模板"))
		} else {
			for _, t := range templates {
				_, _ = fmt.Fprintf(a.Term.Out, "  %s  精确 %d 个，子域名 %d 个\n", ui.ClipCell(t.Name, 18), t.Exact, t.Suffix)
			}
		}
		a.Term.MenuGroup("模板库管理")
		a.Term.MenuItem(1, "新建模板")
		a.Term.MenuItem(2, "管理模板")
		a.Term.MenuItem(3, "删除模板")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(3)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			a.runMenuAction(func() error { return a.Outbound.CreateTemplate("") })
		case 2:
			name, err := a.selectDomainTemplate()
			if err != nil {
				a.reportAndPause(err)
				continue
			}
			a.TemplateManageMenu(name)
		case 3:
			name, err := a.selectDomainTemplate()
			if err != nil {
				a.reportAndPause(err)
				continue
			}
			a.runMenuAction(func() error { return a.Outbound.DeleteTemplate(name) })
		}
	}
}

// TemplateManageMenu edits domains inside a single template.
func (a *App) TemplateManageMenu(name string) {
	for a.Outbound.TemplateExists(name) {
		meta := a.Store.ReadMetaOrEmpty()
		var exact, suffix []string
		for _, raw := range jsonx.Slice(jsonx.Map(meta, "domainTemplates"), "templates") {
			t, _ := raw.(map[string]any)
			if jsonx.String(t, "name") == name {
				exact = jsonx.StringSlice(t, "exact")
				suffix = jsonx.StringSlice(t, "suffix")
				break
			}
		}
		a.Term.ClearScreen()
		a.Term.Page("模板 · " + name)
		a.Term.Section("精确域名")
		if len(exact) == 0 {
			_, _ = fmt.Fprintln(a.Term.Out, "  "+a.Term.Badge("muted", "无"))
		} else {
			for _, d := range exact {
				_, _ = fmt.Fprintln(a.Term.Out, "  "+d)
			}
		}
		a.Term.Section("子域名")
		if len(suffix) == 0 {
			_, _ = fmt.Fprintln(a.Term.Out, "  "+a.Term.Badge("muted", "无"))
		} else {
			for _, d := range suffix {
				_, _ = fmt.Fprintln(a.Term.Out, "  "+d)
			}
		}
		a.Term.MenuGroup("模板内容操作")
		a.Term.MenuItem(1, "添加域名")
		a.Term.MenuItem(2, "删除域名")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(2)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			idx, err := a.Term.Choose("域名类型", "精确域名", "域名及所有子域名")
			if err != nil {
				continue
			}
			match := "exact"
			if idx == 2 {
				match = "suffix"
			}
			domains, err := a.Outbound.PromptDomainList()
			if err != nil {
				continue
			}
			a.runMenuAction(func() error { return a.Outbound.AddTemplateDomains(name, match, domains) })
		case 2:
			idx, err := a.Term.Choose("域名类型", "精确域名", "域名及所有子域名")
			if err != nil {
				continue
			}
			match, list := "exact", exact
			if idx == 2 {
				match, list = "suffix", suffix
			}
			if a.deleteTemplateDomainsMenu(name, match, list) {
				a.Term.Pause()
			}
		}
	}
}

func (a *App) deleteTemplateDomainsMenu(name, match string, domains []string) bool {
	typeLabel := "精确域名"
	if match == "suffix" {
		typeLabel = "子域名"
	}
	if len(domains) == 0 {
		a.Term.Warn("当前模板没有" + typeLabel + "。")
		a.Term.Pause()
		return false
	}
	a.Term.Section(typeLabel)
	for i, d := range domains {
		a.Term.MenuItem(i+1, d)
	}
	var selected []int
	for {
		raw, err := a.Term.ReadLine("  请选择要删除的域名（支持 1,3,2，直接回车取消）: ")
		if err != nil {
			return false
		}
		raw = strings.ReplaceAll(raw, " ", "")
		raw = strings.ReplaceAll(raw, "\t", "")
		if raw == "" {
			return false
		}
		seen := map[int]bool{}
		selected = nil
		valid := true
		for _, tok := range strings.Split(raw, ",") {
			n, err := strconv.Atoi(tok)
			if err != nil || n < 1 || n > len(domains) || seen[n] {
				valid = false
				break
			}
			seen[n] = true
			selected = append(selected, n)
		}
		if valid && len(selected) > 0 {
			break
		}
		a.Term.Warn("请输入有效且不重复的序号，例如 1,3,2。")
	}
	a.Term.Section("将要删除")
	picked := make([]string, 0, len(selected))
	for _, n := range selected {
		d := domains[n-1]
		picked = append(picked, d)
		_, _ = fmt.Fprintln(a.Term.Out, "    • "+d)
	}
	ok, err := a.Term.Confirm(fmt.Sprintf("确认从模板 %s 删除这些域名？", name), true)
	if err != nil {
		return false
	}
	if !ok {
		a.Term.Info("已取消。")
		return true
	}
	a.runAction(func() error { return a.Outbound.DeleteTemplateDomains(name, match, strings.Join(picked, ",")) })
	return true
}

// CertMenu manages TLS certificates and Cloudflare DNS credentials.
func (a *App) CertMenu() {
	for {
		a.Term.ClearScreen()
		a.Term.Page("TLS 证书")
		cfBadge := a.Term.Badge("muted", "未配置")
		if a.Cert.LoadCloudflareCredentials() {
			cfBadge = a.Term.Badge("ok", "已配置")
		}
		a.Term.CardOpen("证书概览")
		a.Term.CardKV("托管证书", fmt.Sprintf("%d 张", a.Cert.Count()), 14)
		a.Term.CardKV("Cloudflare", cfBadge, 14)
		a.Term.CardClose()
		a.Term.MenuGroup("签发、导入与查看")
		a.Term.MenuItem(1, "Let's Encrypt 自动签发")
		a.Term.MenuItem(2, "导入已有证书")
		a.Term.MenuItem(3, "查看托管证书")
		a.Term.MenuItem(4, "删除托管证书")
		a.Term.MenuGroup("DNS 验证")
		a.Term.MenuItem(5, "Cloudflare 凭据")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(5)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			a.runMenuAction(func() error { return a.Cert.Issue("", "") })
		case 2:
			a.runMenuAction(func() error { return a.Cert.Import("", "", "") })
		case 3:
			a.runMenuAction(a.Cert.List)
		case 4:
			a.runMenuAction(func() error { return a.Cert.Delete("", false) })
		case 5:
			a.CloudflareMenu()
		}
	}
}

// CloudflareMenu manages Cloudflare DNS-01 credentials.
func (a *App) CloudflareMenu() {
	for {
		a.Term.ClearScreen()
		a.Term.Page("Cloudflare DNS 凭据")
		if a.Cert.LoadCloudflareCredentials() {
			a.Term.KV("状态", a.Term.Badge("ok", "已配置"), 12)
			a.Term.KV("邮箱", a.Cert.CloudflareEmail(), 12)
			deps := a.Cert.CloudflareDependentCerts()
			if len(deps) > 0 {
				a.Term.KV("关联证书", strings.Join(deps, ", "), 12)
			}
		} else {
			a.Term.KV("状态", a.Term.Badge("muted", "未配置"), 12)
		}
		a.Term.MenuGroup("操作")
		a.Term.MenuItem(1, "配置/更新凭据")
		a.Term.MenuItem(2, "删除凭据")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(2)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			a.runMenuAction(a.Cert.SaveCloudflareCredentials)
		case 2:
			a.runMenuAction(a.Cert.DeleteCloudflareCredentials)
		}
	}
}

// ManageInboundCertMenu replaces or inspects the TLS certificate bound to one inbound.
func (a *App) ManageInboundCertMenu(tag string) {
	for a.Inbound.Exists(tag) {
		a.Term.ClearScreen()
		a.Term.Page("证书管理 · " + tag)
		cfg, err := a.Store.ReadConfig()
		if err != nil {
			a.reportAndPause(err)
			return
		}
		_, inb := jsonx.FindInbound(cfg, tag)
		tlsMap := jsonx.MapAt(inb, "streamSettings", "tlsSettings")
		sni := jsonx.String(tlsMap, "serverName")
		var certFile, keyFile string
		if certs := jsonx.Slice(tlsMap, "certificates"); len(certs) > 0 {
			c0, _ := certs[0].(map[string]any)
			certFile = jsonx.String(c0, "certificateFile")
			keyFile = jsonx.String(c0, "keyFile")
		}
		a.Term.KV("SNI", sni, 10)
		a.Term.KV("证书", certFile, 10)
		a.Term.KV("私钥", keyFile, 10)
		a.Term.MenuGroup("操作")
		a.Term.MenuItem(1, "更换 TLS 证书")
		a.Term.MenuItem(2, "查看全部托管证书")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(2)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			a.runMenuAction(func() error {
				c, k, s, err := a.Cert.PromptTLSCertificate()
				if err != nil {
					return err
				}
				return a.Cert.UpdateTLSInboundCertificate(tag, c, k, s)
			})
		case 2:
			a.runMenuAction(a.Cert.List)
		}
	}
}

// TrafficLimitMenu displays user traffic usage and manages per-user quotas.
func (a *App) TrafficLimitMenu() {
	refreshErr := ""
	for {
		a.Term.ClearScreen()
		a.Term.Page("流量限制")
		if refreshErr != "" {
			a.Term.Warn("流量刷新未完成：" + refreshErr)
		}
		if doc, err := jsonx.ReadObject(a.Paths.TrafficFile); err == nil {
			if last := jsonx.String(doc, "userLastCollectedAt"); last != "" {
				a.Term.KV("上次用户流量采集", last, 16)
			}
			day, clock := traffic.DefaultPeriod(doc)
			a.Term.KV("默认每月重置时间", fmt.Sprintf("每月 %d 日 %s", day, clock[:5]), 16)
		}
		_ = a.Traffic.ShowUsersBody("")
		a.Term.MenuGroup("配额管理")
		a.Term.MenuItem(1, "刷新流量")
		a.Term.MenuItem(2, "管理用户额度")
		a.Term.MenuItem(3, "设置默认流量重置时间")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(3)
		if !ok || choice == 0 {
			return
		}
		refreshErr = ""
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			a.Term.Info("正在刷新流量…")
			if err := a.withManagementLock(a.Traffic.Refresh); err != nil {
				refreshErr = err.Error()
			}
		case 2:
			a.TrafficUserMenu()
		case 3:
			a.runMenuAction(a.Traffic.EditDefaultPeriod)
		}
	}
}

// TrafficUserMenu manages quotas for authenticated users inside one inbound.
func (a *App) TrafficUserMenu() {
	tag, err := a.Inbound.SelectInbound(inbound.FilterSupported)
	if err != nil {
		a.reportAndPause(err)
		return
	}
	cfg, err := a.Store.ReadConfig()
	if err != nil {
		a.reportErr(err)
		a.Term.Pause()
		return
	}
	items := a.Traffic.Inventory(cfg)
	var hasAny bool
	for _, it := range items {
		if it.Tag == tag {
			hasAny = true
			break
		}
	}
	if !hasAny {
		a.Term.Warn("该入站没有可统计的认证用户。")
		a.Term.Pause()
		return
	}
	if !a.Traffic.ManagedConfig() {
		a.Term.Info("用户流量统计尚未就绪，请选择「刷新流量」初始化。")
		a.Term.Pause()
		return
	}
	for {
		cfg, err = a.Store.ReadConfig()
		if err != nil {
			a.reportAndPause(err)
			return
		}
		stateDoc, err := jsonx.ReadObject(a.Paths.TrafficFile)
		if err != nil {
			a.Term.Info("用户流量统计尚未就绪，请选择「刷新流量」初始化。")
			a.Term.Pause()
			return
		}
		defaultDay, defaultClock := traffic.DefaultPeriod(stateDoc)
		periodStart := traffic.PeriodStart(a.Traffic.Now(), defaultDay, defaultClock)
		inv := a.Traffic.Inventory(cfg)
		labelCounts := map[string]int{}
		var tagItems []traffic.InventoryItem
		for _, it := range inv {
			if it.Tag == tag {
				tagItems = append(tagItems, it)
				labelCounts[it.Label]++
			}
		}
		if len(tagItems) == 0 {
			a.Term.Warn("该入站没有可统计的认证用户。")
			a.Term.Pause()
			return
		}
		usersMap := jsonx.MapAt(stateDoc, "inbounds", tag, "users")
		a.Term.ClearScreen()
		a.Term.Page("流量额度 · " + tag)
		seen := map[string]bool{}
		var labels []string
		for _, it := range tagItems {
			if seen[it.Label] {
				continue
			}
			seen[it.Label] = true
			labels = append(labels, it.Label)
			u := jsonx.Map(usersMap, it.ID)
			lim := jsonx.Map(u, "limit")
			used, _ := jsonx.Int64(lim, "usedBytes")
			quota, _ := jsonx.Int64(lim, "quotaBytes")
			enabled := jsonx.Bool(lim, "enabled")
			conflict := it.Ambiguous || labelCounts[it.Label] > 1
			_, _ = fmt.Fprintf(a.Term.Out, "  用户：%s\n", it.Label)
			if conflict {
				_, _ = fmt.Fprint(a.Term.Out, "  流量：统计冲突\n  状态：身份冲突\n\n")
			} else if enabled && quota > 0 {
				status := "正常"
				if used >= quota {
					status = "超额"
				}
				day, ok := jsonx.Int(lim, "anchorDay")
				if !ok || day == 0 {
					day, _ = jsonx.Int(lim, "resetDay")
				}
				clock := jsonx.String(lim, "anchorTime")
				if len(clock) >= 5 {
					clock = clock[:5]
				}
				_, _ = fmt.Fprintf(a.Term.Out, "  流量：%s / %s\n  重置：每月 %d 日 %s\n", ui.FormatBytes(used), ui.FormatBytes(quota), day, clock)
				start := jsonx.String(lim, "cycleStart")
				end := jsonx.String(lim, "cycleEnd")
				if len(start) >= 16 && len(end) >= 16 {
					_, _ = fmt.Fprintf(a.Term.Out, "  周期：%s月%s日 %s ～ %s月%s日 %s\n",
						strings.TrimLeft(start[5:7], "0"), strings.TrimLeft(start[8:10], "0"), start[11:16],
						strings.TrimLeft(end[5:7], "0"), strings.TrimLeft(end[8:10], "0"), end[11:16])
				}
				_, _ = fmt.Fprintf(a.Term.Out, "  状态：%s\n", status)
			} else {
				cycleUsed, _ := jsonx.Int64(jsonx.Map(u, "cycles"), periodStart)
				_, _ = fmt.Fprintf(a.Term.Out, "  流量：%s / ∞\n  重置：每月 %d 日 %s\n  状态：正常\n", ui.FormatBytes(cycleUsed), defaultDay, defaultClock[:5])
			}
			a.Term.Rule(2)
		}
		a.Term.MenuGroup("用户额度操作")
		a.Term.MenuItem(1, "设置/修改额度")
		a.Term.MenuItem(2, "重置用户流量")
		a.Term.MenuItem(3, "取消用户额度")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(3)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		label := labels[0]
		if len(labels) > 1 {
			idx, err := a.Term.Choose("选择用户", labels...)
			if err != nil {
				return
			}
			label = labels[idx-1]
		}
		switch choice {
		case 1:
			a.runMenuAction(func() error { return a.Traffic.SetUserLimit(tag, label, "", "", "") })
		case 2:
			a.runMenuAction(func() error { return a.Traffic.ResetUser(tag, label, false) })
		case 3:
			a.runMenuAction(func() error { return a.Traffic.RemoveUserLimit(tag, label, false) })
		}
	}
}

// ServiceMenu controls the Xray service, BBR, logs, and registered extension status.
func (a *App) ServiceMenu() {
	for {
		a.Term.ClearScreen()
		a.Term.Page("服务管理")
		a.Term.CardOpen("运行环境")
		a.Term.CardKV("Xray 核心", a.Service.XrayVersionSummary(), 12)
		a.Term.CardKV("服务状态", a.Term.StateBadge(a.Service.ServiceStateSummary()), 12)
		a.Term.CardKV("开机自启", a.Term.StateBadge(a.Service.StartupStateSummary()), 12)
		for _, ext := range a.Ext.All() {
			for _, row := range ext.StatusCardRows() {
				a.Term.CardKV(row.Key, row.Value, 12)
			}
		}
		a.Term.CardKV("TCP BBR", a.Term.StateBadge(a.Service.BBRStateSummary()), 12)
		a.Term.CardClose()
		a.Term.MenuGroup("服务控制")
		a.Term.MenuItem(1, "启动/停止")
		a.Term.MenuItem(2, "重启服务")
		a.Term.MenuItem(3, "开关开机自启")
		a.Term.MenuGroup("诊断与内核")
		a.Term.MenuItem(4, "查看日志")
		a.Term.MenuItem(5, "BBR启用/关闭")
		a.Term.MenuItem(6, "HTTP 混淆 (simple-obfs)")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(6)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			a.runMenuAction(func() error {
				if a.Platform.ServiceIsActive(a.Paths.ServiceName) {
					return a.Service.ServiceAction("stop")
				}
				return a.Service.ServiceAction("start")
			})
		case 2:
			a.runMenuAction(func() error { return a.Service.ServiceAction("restart") })
		case 3:
			a.runMenuAction(func() error {
				if a.Platform.ServiceIsEnabled(a.Paths.ServiceName) {
					if err := a.Platform.ServiceDisable(a.Paths.ServiceName); err != nil {
						return err
					}
					a.Term.Info("开机自启已关闭；当前服务运行状态未改变。")
					return nil
				}
				if err := a.Platform.ServiceEnable(a.Paths.ServiceName); err != nil {
					return err
				}
				a.Term.Info("开机自启已开启。")
				return nil
			})
		case 4:
			a.runMenuAction(func() error { return a.Service.ShowLogs(100) })
		case 5:
			a.runMenuAction(a.Service.ManageBBR)
		case 6:
			a.ObfsMenu()
		}
	}
}

// ObfsMenu manages the HTTP obfuscation extension.
func (a *App) ObfsMenu() {
	for {
		a.Term.ClearScreen()
		a.Term.Page("HTTP 混淆 (simple-obfs)")
		a.Obfs.ShowStatusBody()
		a.Term.MenuGroup("插件与服务操作")
		a.Term.MenuItem(1, "安装/更新 HTTP 混淆组件")
		a.Term.MenuItem(2, "重启混淆服务")
		a.Term.MenuItem(3, "查看混淆日志")
		a.Term.MenuItem(4, "卸载 HTTP 混淆组件")
		a.Term.MenuFooter("返回")
		choice, ok := a.readMenuChoice(4)
		if !ok || choice == 0 {
			return
		}
		if choice < 0 {
			continue
		}
		switch choice {
		case 1:
			a.runMenuAction(func() error {
				if err := a.Obfs.EnsureInstalled(); err != nil {
					return err
				}
				a.Term.Info("HTTP 混淆组件已就绪（内置 Go 中继）。")
				return nil
			})
		case 2:
			a.runMenuAction(func() error {
				if err := a.Obfs.SyncAction("restart"); err != nil {
					return err
				}
				a.Term.Info("HTTP 混淆服务已重启。")
				return nil
			})
		case 3:
			a.runMenuAction(func() error { return a.Obfs.ShowLogsForTag(100, "") })
		case 4:
			a.runMenuAction(func() error { return a.Obfs.UninstallComponent(false) })
		}
	}
}
