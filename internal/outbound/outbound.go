package outbound

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

// Manager implements outbound proxies, local sendThrough bindings, IPv6-prefer
// IPv4 fallback, inbound/user routing rules, and the Domain Template Library.
// It is 100% inbound-protocol-agnostic (uses ONLY protocol.Registry).
type Manager struct {
	Store     *state.Store
	Term      *ui.Terminal
	Protocols *protocol.Registry

	SelectInbound func() (string, error)
	LabelExists   func(tag, label string) bool
	XrayInstalled func() bool
}

// New creates an outbound Manager.
func New(store *state.Store, term *ui.Terminal, protoReg *protocol.Registry) *Manager {
	if protoReg == nil {
		protoReg = store.Protocols
	}
	return &Manager{
		Store:     store,
		Term:      term,
		Protocols: protoReg,
	}
}

// FreedomTagForIP converts an IP address into a managed freedom outbound tag.
func FreedomTagForIP(ip string) string {
	r := strings.NewReplacer(".", "-", ":", "-")
	return "local-" + r.Replace(ip)
}

// Prefer6Tag computes the wrapper outbound tag for IPv6-prefer + IPv4 fallback.
func Prefer6Tag(v6, v4Target string) string {
	target := v4Target
	if strings.HasPrefix(target, "出站：") {
		target = "proxy-" + strings.TrimPrefix(target, "出站：")
	}
	return fmt.Sprintf("local-prefer6-%s-via-%s", strings.ReplaceAll(v6, ":", "-"), target)
}

// Exists reports whether an outbound tag exists in config.json.
func (m *Manager) Exists(tag string) bool {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return false
	}
	_, out := jsonx.FindOutbound(cfg, tag)
	return out != nil
}

// InboundExists reports whether an inbound tag exists in config.json.
func (m *Manager) InboundExists(tag string) bool {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return false
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	return inb != nil
}

// ResolveReference resolves an exact outbound tag or a local sendThrough IP.
func (m *Manager) ResolveReference(cfg map[string]any, ref string) (string, error) {
	if _, out := jsonx.FindOutbound(cfg, ref); out != nil {
		return ref, nil
	}
	if !validate.IPLiteral(ref) {
		return "", fmt.Errorf("找不到出站：%s", ref)
	}
	seen := map[string]bool{}
	var matches []string
	for _, raw := range jsonx.Slice(cfg, "outbounds") {
		out, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if jsonx.String(out, "protocol") == "freedom" && out["xrayctlPrefer6"] == nil {
			st := jsonx.String(out, "sendThrough")
			if st != "" && strings.EqualFold(st, ref) {
				tag := jsonx.String(out, "tag")
				if !seen[tag] {
					seen[tag] = true
					matches = append(matches, tag)
				}
			}
		}
	}
	if len(matches) > 1 {
		return "", fmt.Errorf("IP %s 对应多个出站，请使用明确的出站标签。", ref)
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return "", fmt.Errorf("找不到出站：%s", ref)
}

// DisplayName formats managed local-* and local-prefer6-* tags for UI display.
func DisplayName(cfg map[string]any, tag string) string {
	ips := map[string]string{}
	for _, raw := range jsonx.Slice(cfg, "outbounds") {
		if out, ok := raw.(map[string]any); ok {
			t := jsonx.String(out, "tag")
			st := jsonx.String(out, "sendThrough")
			if strings.HasPrefix(t, "local-") && st != "" {
				ips[t] = st
			}
		}
	}
	if strings.HasPrefix(tag, "local-prefer6-") && strings.Contains(tag, "-via-") {
		trimmed := strings.TrimPrefix(tag, "local-prefer6-")
		parts := strings.SplitN(trimmed, "-via-", 2)
		v6 := ips["local-"+parts[0]]
		if v6 == "" {
			v6 = parts[0]
		}
		v4 := strings.TrimPrefix(parts[1], "proxy-")
		return v6 + " → " + v4
	}
	if ip := ips[tag]; ip != "" {
		return ip
	}
	return tag
}

// StagePrefer6Outbound inserts the IPv6 freedom outbound and IPv4 fallback wrapper.
func StagePrefer6Outbound(cfg map[string]any, v6, v4 string) error {
	if !strings.Contains(v6, ":") || !validate.IPLiteral(v6) {
		return fmt.Errorf("invalid IPv6 fallback source: %s", v6)
	}
	proxy := ""
	if strings.HasPrefix(v4, "出站：") {
		proxy = strings.TrimPrefix(v4, "出站：")
		if !validate.Tag(proxy) {
			return fmt.Errorf("invalid fallback proxy tag: %s", proxy)
		}
		found := false
		for _, raw := range jsonx.Slice(cfg, "outbounds") {
			if o, ok := raw.(map[string]any); ok && jsonx.String(o, "tag") == proxy {
				p := jsonx.String(o, "protocol")
				if p == "socks" || p == "http" {
					found = true
					break
				}
			}
		}
		if !found {
			return errors.New("回退代理不存在")
		}
	} else if !validate.IPv4(v4) {
		return fmt.Errorf("invalid IPv4 fallback address: %s", v4)
	}

	sixTag := FreedomTagForIP(v6)
	wrapTag := Prefer6Tag(v6, v4)
	sixOut := map[string]any{
		"tag":         sixTag,
		"protocol":    "freedom",
		"sendThrough": v6,
		"settings":    map[string]any{"domainStrategy": "UseIP"},
	}
	wrapOut := map[string]any{
		"tag":            wrapTag,
		"protocol":       "freedom",
		"settings":       map[string]any{"domainStrategy": "ForceIPv4"},
		"xrayctlPrefer6": sixTag,
	}
	if proxy == "" {
		wrapOut["sendThrough"] = v4
	} else {
		wrapOut["streamSettings"] = map[string]any{
			"sockopt": map[string]any{"dialerProxy": proxy},
		}
	}
	outbounds := jsonx.Slice(cfg, "outbounds")
	for _, desired := range []map[string]any{sixOut, wrapOut} {
		dt := jsonx.String(desired, "tag")
		_, existing := jsonx.FindOutbound(cfg, dt)
		if existing == nil {
			outbounds = append(outbounds, desired)
			cfg["outbounds"] = outbounds
		} else if !jsonx.Equal(existing, desired) {
			return errors.New("回退出站标签冲突：" + dt)
		}
	}
	return nil
}

// StageLocalOutbound stages a freedom/sendThrough outbound or prefer6 pair into cfg.
func (m *Manager) StageLocalOutbound(cfg map[string]any, ip string) error {
	if ip == "" {
		return nil
	}
	if strings.Contains(ip, " → ") {
		parts := strings.SplitN(ip, " → ", 2)
		return StagePrefer6Outbound(cfg, parts[0], parts[1])
	}
	tag := FreedomTagForIP(ip)
	if _, existing := jsonx.FindOutbound(cfg, tag); existing != nil {
		if jsonx.String(existing, "protocol") != "freedom" || jsonx.String(existing, "sendThrough") != ip {
			return fmt.Errorf("本机出站标签 %s 已被其他出站使用，拒绝覆盖。", tag)
		}
		existing["sendThrough"] = ip
		return nil
	}
	cfg["outbounds"] = append(jsonx.Slice(cfg, "outbounds"), map[string]any{
		"tag":         tag,
		"protocol":    "freedom",
		"sendThrough": ip,
		"settings":    map[string]any{"domainStrategy": "UseIP"},
	})
	return nil
}

// SyncPrefer6 rebuilds derived `xrayctl-v6:*` rules adjacent to prefer6 domain rules
// and toggles routing.domainStrategy = "IPOnDemand" while preserving xrayctlPreviousStrategy.
func SyncPrefer6(cfg map[string]any) error {
	hasPrefer := false
	for _, raw := range jsonx.Slice(cfg, "outbounds") {
		if o, ok := raw.(map[string]any); ok && o["xrayctlPrefer6"] != nil {
			hasPrefer = true
			break
		}
	}
	routing := jsonx.Map(cfg, "routing")
	if !hasPrefer && cfg["xrayctlPreviousStrategy"] == nil {
		for _, raw := range jsonx.Slice(routing, "rules") {
			if r, ok := raw.(map[string]any); ok && strings.HasPrefix(jsonx.String(r, "ruleTag"), "xrayctl-v6:") {
				hasPrefer = true
				break
			}
		}
	}
	if !hasPrefer {
		return nil
	}

	outs := map[string]map[string]any{}
	for _, raw := range jsonx.Slice(cfg, "outbounds") {
		if o, ok := raw.(map[string]any); ok {
			outs[jsonx.String(o, "tag")] = o
		}
	}
	routing = jsonx.EnsureMap(cfg, "routing")
	var rebuilt []any
	derivedCount := 0
	for _, raw := range jsonx.Slice(routing, "rules") {
		r, ok := raw.(map[string]any)
		if !ok {
			rebuilt = append(rebuilt, raw)
			continue
		}
		if strings.HasPrefix(jsonx.String(r, "ruleTag"), "xrayctl-v6:") {
			continue
		}
		outObj := outs[jsonx.String(r, "outboundTag")]
		sixTag := jsonx.String(outObj, "xrayctlPrefer6")
		rt := jsonx.String(r, "ruleTag")
		preferTarget := len(jsonx.Slice(r, "domain")) > 0 ||
			strings.HasPrefix(rt, "xrayctl-outbound:") ||
			strings.HasPrefix(rt, "xrayctl-user-outbound:")
		if sixTag != "" && preferTarget {
			sixObj := outs[sixTag]
			if sixObj == nil || jsonx.String(sixObj, "protocol") != "freedom" || !strings.Contains(jsonx.String(sixObj, "sendThrough"), ":") {
				return errors.New("IPv6 出站缺失或已更改")
			}
			v6Rule := jsonx.Clone(r)
			delete(v6Rule, "template")
			v6Rule["ruleTag"] = "xrayctl-v6:" + jsonx.String(r, "ruleTag")
			v6Rule["ip"] = []any{"::/0"}
			v6Rule["outboundTag"] = sixTag
			rebuilt = append(rebuilt, v6Rule, r)
			derivedCount++
		} else {
			rebuilt = append(rebuilt, r)
		}
	}
	if rebuilt == nil {
		rebuilt = []any{}
	}
	routing["rules"] = rebuilt

	if derivedCount > 0 {
		if _, hasPrev := cfg["xrayctlPreviousStrategy"]; !hasPrev {
			cfg["xrayctlPreviousStrategy"] = routing["domainStrategy"]
		}
		routing["domainStrategy"] = "IPOnDemand"
	} else if prev, hasPrev := cfg["xrayctlPreviousStrategy"]; hasPrev {
		if jsonx.String(routing, "domainStrategy") == "IPOnDemand" {
			if prev == nil {
				delete(routing, "domainStrategy")
			} else {
				routing["domainStrategy"] = prev
			}
		}
		delete(cfg, "xrayctlPreviousStrategy")
	}
	return nil
}

// InboundDefault returns the configured default outbound for inboundTag.
func InboundDefault(cfg map[string]any, inboundTag string) string {
	wantRule := "xrayctl-outbound:" + inboundTag
	for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
		r, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		inbTags := jsonx.StringSlice(r, "inboundTag")
		if jsonx.String(r, "ruleTag") == wantRule && len(inbTags) == 1 && inbTags[0] == inboundTag {
			return jsonx.String(r, "outboundTag")
		}
	}
	if outs := jsonx.Slice(cfg, "outbounds"); len(outs) > 0 {
		if o, ok := outs[0].(map[string]any); ok {
			if t := jsonx.String(o, "tag"); t != "" {
				return t
			}
		}
	}
	return "未设置"
}

// ListOverview prints outbound proxies and per-inbound default bindings.
func (m *Manager) ListOverview() error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	m.Term.Heading("出站概览")
	return m.ListOverviewBody()
}

// ListOverviewBody prints outbound overview sections without a top Heading.
func (m *Manager) ListOverviewBody() error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	m.Term.Section("代理出站 (SOCKS5 / HTTP)")
	foundProxy := false
	for _, raw := range jsonx.Slice(cfg, "outbounds") {
		o, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		p := jsonx.String(o, "protocol")
		if p != "socks" && p != "http" {
			continue
		}
		foundProxy = true
		settings := jsonx.Map(o, "settings")
		addr := jsonx.String(settings, "address")
		port, _ := jsonx.Int(settings, "port")
		auth := "noauth"
		if jsonx.String(settings, "user") != "" {
			auth = "password"
		}
		_, _ = fmt.Fprintf(m.Term.Out, "  %s  %s  %s:%d  %s\n",
			ui.ClipCell(jsonx.String(o, "tag"), 18), ui.PadRight(p, 6), addr, port, auth)
	}
	if !foundProxy {
		_, _ = fmt.Fprintln(m.Term.Out, "  ○ 暂无手动添加的代理出站")
	}

	m.Term.Section("入站默认出站")
	inbounds := jsonx.Slice(cfg, "inbounds")
	if len(inbounds) == 0 {
		_, _ = fmt.Fprintln(m.Term.Out, "  ○ 暂无入站节点")
		return nil
	}
	for _, raw := range inbounds {
		if inb, ok := raw.(map[string]any); ok {
			tag := jsonx.String(inb, "tag")
			def := InboundDefault(cfg, tag)
			_, _ = fmt.Fprintf(m.Term.Out, "  %s  →  %s\n", ui.ClipCell(tag, 18), DisplayName(cfg, def))
		}
	}
	return nil
}

// InboundTags returns tags of all registered-protocol inbounds.
func (m *Manager) InboundTags() []string {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return nil
	}
	var tags []string
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		if inb, ok := raw.(map[string]any); ok && m.Protocols.IsKnown(jsonx.String(inb, "protocol")) {
			tags = append(tags, jsonx.String(inb, "tag"))
		}
	}
	return tags
}

// ListInboundOutboundStatus outputs TSV summary rows for all registered inbounds.
func (m *Manager) ListInboundOutboundStatus() error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	m.Term.Heading("入站出站状态")
	_, _ = fmt.Fprintln(m.Term.Out, "入站\t默认出站\t公共域名规则\t用户数")
	rules := jsonx.Slice(jsonx.Map(cfg, "routing"), "rules")
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := raw.(map[string]any)
		if !ok || !m.Protocols.IsKnown(jsonx.String(inb, "protocol")) {
			continue
		}
		tag := jsonx.String(inb, "tag")
		def := InboundDefault(cfg, tag)
		routeDisp := DisplayName(cfg, def)
		pubCount := 0
		for _, rr := range rules {
			r, ok := rr.(map[string]any)
			if !ok {
				continue
			}
			inbTags := jsonx.StringSlice(r, "inboundTag")
			if len(inbTags) == 1 && inbTags[0] == tag && strings.HasPrefix(jsonx.String(r, "ruleTag"), "xrayctl-domain:") {
				pubCount++
			}
		}
		userCount := len(m.Protocols.ExtractUsers(inb))
		_, _ = fmt.Fprintf(m.Term.Out, "%s\t%s\t%d\t%d\n", tag, routeDisp, pubCount, userCount)
	}
	return nil
}

// ShowDetails prints JSON details of a manually added SOCKS/HTTP proxy outbound.
func (m *Manager) ShowDetails(tag string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	var tags []string
	for _, raw := range jsonx.Slice(cfg, "outbounds") {
		if o, ok := raw.(map[string]any); ok {
			p := jsonx.String(o, "protocol")
			if p == "socks" || p == "http" {
				tags = append(tags, jsonx.String(o, "tag"))
			}
		}
	}
	if len(tags) == 0 {
		m.Term.Info("还没有手动添加的代理出站。")
		return nil
	}
	if tag == "" {
		if len(tags) == 1 {
			tag = tags[0]
		} else {
			idx, err := m.Term.Choose("选择要查看的代理出站", tags...)
			if err != nil {
				return err
			}
			tag = tags[idx-1]
		}
	}
	_, out := jsonx.FindOutbound(cfg, tag)
	if out == nil || (jsonx.String(out, "protocol") != "socks" && jsonx.String(out, "protocol") != "http") {
		return fmt.Errorf("找不到手动添加的代理出站：%s", tag)
	}
	m.Term.Heading("出站详情")
	m.Term.KV("出站标签", tag, 10)
	_, _ = fmt.Fprintln(m.Term.Out)
	data, _ := jsonx.MarshalPretty(out)
	_, err = m.Term.Out.Write(data)
	return err
}

// Add interactively creates a SOCKS5 or HTTP outbound proxy.
func (m *Manager) Add() error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	choice, err := m.Term.Select("protocol", "选择出站协议", []string{"socks", "http"}, "SOCKS5", "HTTP")
	if err != nil {
		return err
	}
	protoID := "socks"
	if choice == 2 {
		protoID = "http"
	}
	var tag string
	defTag := protoID + "-out-" + protocol.RandomHex(2)
	for {
		tag, err = m.Term.Field("tag").PromptValidated("出站标签", defTag, validate.Tag, "标签只能包含字母、数字、点、下划线和横线。")
		if err != nil {
			return err
		}
		if m.Exists(tag) || m.InboundExists(tag) {
			m.Term.Warn("标签已存在，请重新输入。")
			continue
		}
		break
	}
	addr, err := m.Term.Field("address").PromptValidated("代理服务器地址", "", validate.ProxyAddress, "地址不能为空或包含空格，请重新输入。")
	if err != nil {
		return err
	}
	portStr, err := m.Term.Field("port").PromptValidated("代理服务器端口", "", validate.Port, "端口必须是 1-65535，请重新输入。")
	if err != nil {
		return err
	}
	port, _ := validate.ParsePort(portStr)
	authChoice, err := m.Term.Select("auth", "认证方式", []string{"none", "password"}, "无认证", "用户名密码")
	if err != nil {
		return err
	}
	settings := map[string]any{"address": addr, "port": port}
	if authChoice == 2 {
		user, err := m.Term.Field("user").PromptValue("用户名", "")
		if err != nil {
			return err
		}
		pass, err := m.Term.PromptSecret("密码", "")
		if err != nil {
			return err
		}
		settings["user"] = user
		settings["pass"] = pass
		settings["level"] = 0
	}
	outObj := map[string]any{"tag": tag, "protocol": protoID, "settings": settings}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	cand := jsonx.Clone(cfg)
	cand["outbounds"] = append(jsonx.Slice(cand, "outbounds"), outObj)
	cand, err = m.Store.PrepareCandidateWithUserStats(cand)
	if err != nil {
		return err
	}
	err = m.Store.Commit(cand, nil)
	if err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("出站 %s 已添加。", tag))
	return nil
}

// SelectOutbound prompts outbound selection (direct, proxies, local IPs with optional IPv4 fallback, then blocked).
func (m *Manager) SelectOutbound(includeDirect, includeLocal, includeBlocked bool, inheritInbound, scope string) (tag string, localIP string, err error) {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return "", "", err
	}
	var tags, labels, addrs, fallbackIPs, fallbackLabels []string
	if inheritInbound != "" {
		inh := InboundDefault(cfg, inheritInbound)
		tags = append(tags, "@inherit")
		labels = append(labels, "跟随入站（"+DisplayName(cfg, inh)+"）")
		addrs = append(addrs, "")
	}
	if includeDirect {
		tags = append(tags, "direct")
		labels = append(labels, "direct")
		addrs = append(addrs, "")
	}
	occupied := map[string]string{}
	for _, raw := range jsonx.Slice(cfg, "outbounds") {
		o, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		t := jsonx.String(o, "tag")
		p := jsonx.String(o, "protocol")
		if strings.HasPrefix(t, "local-") {
			if p == "freedom" {
				occupied[t] = jsonx.String(o, "sendThrough")
			} else {
				occupied[t] = ""
			}
		}
		if (p == "socks" || p == "http") && t != "direct" && t != "blocked" {
			tags = append(tags, t)
			labels = append(labels, t)
			addrs = append(addrs, "")
			if scope == "domain" {
				fallbackIPs = append(fallbackIPs, "出站："+t)
				fallbackLabels = append(fallbackLabels, t)
			}
		}
	}
	if includeLocal {
		seen := map[string]bool{}
		for _, lip := range platform.DetectLocalIPs("") {
			lt := FreedomTagForIP(lip.IP)
			if occ, exists := occupied[lt]; exists && occ != lip.IP {
				m.Term.Warn(fmt.Sprintf("本机 IP %s 的出站标签已被占用，跳过该地址。", lip.IP))
				continue
			}
			if seen[lt] {
				continue
			}
			seen[lt] = true
			if scope == "domain" && !lip.IsV6 {
				fallbackIPs = append(fallbackIPs, lip.IP)
				fallbackLabels = append(fallbackLabels, lip.IP)
			}
			tags = append(tags, lt)
			lbl := lip.Label
			if sp := strings.IndexByte(lbl, ' '); sp > 0 {
				lbl = lbl[:sp]
			}
			labels = append(labels, lbl)
			addrs = append(addrs, lip.IP)
		}
	}
	if _, blocked := jsonx.FindOutbound(cfg, "blocked"); includeBlocked && blocked != nil {
		tags = append(tags, "blocked")
		labels = append(labels, "blocked")
		addrs = append(addrs, "")
	}
	if len(tags) == 0 {
		return "", "", errors.New("没有可选出站。")
	}
	chosenIdx := 0
	if len(tags) > 1 {
		idx, err := m.Term.Choose("选择出站", labels...)
		if err != nil {
			return "", "", err
		}
		chosenIdx = idx - 1
	}
	chosen := tags[chosenIdx]
	ip := addrs[chosenIdx]
	if ip != "" && strings.Contains(ip, ":") && len(fallbackIPs) > 0 {
		opts := append(append([]string{}, fallbackLabels...), "不回退")
		fbIdx, err := m.Term.Choose("是否选择 IPv4 回退（启用全局按需 DNS 解析）", opts...)
		if err != nil {
			return "", "", err
		}
		if fbIdx <= len(fallbackIPs) {
			fb := fallbackIPs[fbIdx-1]
			chosen = Prefer6Tag(ip, fb)
			ip = ip + " → " + fb
		}
	}
	return chosen, ip, nil
}

// AssignOutbound sets the default outbound rule for an inbound.
func (m *Manager) AssignOutbound(inboundTag, outboundRef string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	var err error
	if inboundTag == "" && m.SelectInbound != nil {
		inboundTag, err = m.SelectInbound()
		if err != nil {
			return err
		}
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, inb := jsonx.FindInbound(cfg, inboundTag)
	if inb == nil {
		return fmt.Errorf("找不到入站：%s", inboundTag)
	}
	if err := m.Protocols.ValidateInbound(inb); err != nil {
		return errors.New("该入站使用已停止支持的协议或传输；仅允许查看或删除。")
	}
	localIP := ""
	if outboundRef == "" {
		outboundRef, localIP, err = m.SelectOutbound(true, true, false, "", "")
		if err != nil {
			return err
		}
	}
	if localIP == "" {
		if resolved, rerr := m.ResolveReference(cfg, outboundRef); rerr == nil {
			outboundRef = resolved
		} else if outboundRef != "direct" {
			return fmt.Errorf("找不到出站：%s", outboundRef)
		}
	}
	ruleTag := "xrayctl-outbound:" + inboundTag
	if err := checkInboundDefaultScope(cfg, inboundTag, ruleTag); err != nil {
		return err
	}
	cand := jsonx.Clone(cfg)
	routing := jsonx.EnsureMap(cand, "routing")
	if routing["domainStrategy"] == nil {
		routing["domainStrategy"] = "IPIfNonMatch"
	}
	rules := jsonx.Slice(routing, "rules")
	found := false
	var nextRules []any
	for _, raw := range rules {
		r, ok := raw.(map[string]any)
		if !ok || jsonx.String(r, "ruleTag") != ruleTag {
			nextRules = append(nextRules, raw)
			continue
		}
		if !found {
			found = true
			r["outboundTag"] = outboundRef
			nextRules = append(nextRules, r)
		}
	}
	if !found {
		nextRules = append(nextRules, map[string]any{
			"type":        "field",
			"inboundTag":  []any{inboundTag},
			"outboundTag": outboundRef,
			"ruleTag":     ruleTag,
		})
	}
	routing["rules"] = nextRules
	if err := m.StageLocalOutbound(cand, localIP); err != nil {
		return err
	}
	cand, err = m.Store.PrepareCandidateWithUserStats(cand)
	if err != nil {
		return err
	}
	err = m.Store.Commit(cand, nil)
	if err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("入站 %s 已使用出站 %s。", inboundTag, DisplayName(cand, outboundRef)))
	return nil
}

// RemoveInboundDefaultOutbound deletes the managed default rule for inboundTag.
func (m *Manager) RemoveInboundDefaultOutbound(inboundTag string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	var err error
	if inboundTag == "" && m.SelectInbound != nil {
		inboundTag, err = m.SelectInbound()
		if err != nil {
			return err
		}
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	if _, inb := jsonx.FindInbound(cfg, inboundTag); inb == nil {
		return fmt.Errorf("找不到入站：%s", inboundTag)
	}
	ruleTag := "xrayctl-outbound:" + inboundTag
	if err := checkInboundDefaultScope(cfg, inboundTag, ruleTag); err != nil {
		return err
	}
	cand := jsonx.Clone(cfg)
	routing := jsonx.EnsureMap(cand, "routing")
	var kept []any
	for _, raw := range jsonx.Slice(routing, "rules") {
		if r, ok := raw.(map[string]any); ok && jsonx.String(r, "ruleTag") == ruleTag {
			continue
		}
		kept = append(kept, raw)
	}
	if kept == nil {
		kept = []any{}
	}
	routing["rules"] = kept
	cand, err = m.Store.PrepareCandidateWithUserStats(cand)
	if err != nil {
		return err
	}
	if err := m.Store.Commit(cand, nil); err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("已取消入站 %s 的默认出站；未设置用户默认出站的用户将使用 Xray 原生默认出站。", inboundTag))
	return nil
}

func checkInboundDefaultScope(cfg map[string]any, inboundTag, ruleTag string) error {
	for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
		r, ok := raw.(map[string]any)
		if !ok || jsonx.String(r, "ruleTag") != ruleTag {
			continue
		}
		inbTags := jsonx.StringSlice(r, "inboundTag")
		if len(inbTags) != 1 || inbTags[0] != inboundTag {
			return errors.New("入站默认规则的保留标签已被用于其他匹配条件，未修改路由。")
		}
		for k := range r {
			switch k {
			case "type", "ruleTag", "inboundTag", "outboundTag":
			default:
				return errors.New("入站默认规则的保留标签已被用于其他匹配条件，未修改路由。")
			}
		}
	}
	return nil
}

// Delete removes an outbound if safe (no custom rule or active prefer6/dialerProxy references).
func (m *Manager) Delete(tag string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	if err := m.Store.EnsureMeta(); err != nil {
		return err
	}
	var err error
	if tag == "" {
		tag, _, err = m.SelectOutbound(false, false, false, "", "")
		if err != nil {
			return err
		}
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	if _, out := jsonx.FindOutbound(cfg, tag); out == nil {
		return fmt.Errorf("找不到出站：%s", tag)
	}
	if tag == "direct" || tag == "blocked" {
		m.Term.Warn(tag + " 出站不能删除。")
		return nil
	}
	meta := m.Store.ReadMetaOrEmpty()
	var defRefs, domRefs, uDefRefs, uDomRefs, customRefs, tplRefs int
	for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
		r, ok := raw.(map[string]any)
		if !ok || jsonx.String(r, "outboundTag") != tag {
			continue
		}
		rt := jsonx.String(r, "ruleTag")
		switch {
		case strings.HasPrefix(rt, "xrayctl-outbound:"):
			defRefs++
		case strings.HasPrefix(rt, "xrayctl-domain:"):
			domRefs++
		case strings.HasPrefix(rt, "xrayctl-user-outbound:"):
			uDefRefs++
		case strings.HasPrefix(rt, "xrayctl-user-domain:"):
			uDomRefs++
		default:
			customRefs++
		}
	}
	dt := jsonx.Map(meta, "domainTemplates")
	for _, k := range []string{"userBindings", "bindings"} {
		for _, raw := range jsonx.Slice(dt, k) {
			if b, ok := raw.(map[string]any); ok && jsonx.String(b, "outbound") == tag {
				tplRefs++
			}
		}
	}
	if customRefs > 0 {
		return errors.New("该出站仍被自定义路由规则引用，请先在完整配置中处理。")
	}

	wrapperSet := map[string]bool{}
	for _, raw := range jsonx.Slice(cfg, "outbounds") {
		o, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if o["xrayctlPrefer6"] != nil && jsonx.String(jsonx.MapAt(o, "streamSettings", "sockopt"), "dialerProxy") == tag {
			wrapperSet[jsonx.String(o, "tag")] = true
		}
	}
	if len(wrapperSet) > 0 {
		inUse := false
		for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
			if r, ok := raw.(map[string]any); ok && wrapperSet[jsonx.String(r, "outboundTag")] {
				inUse = true
			}
		}
		for _, k := range []string{"userBindings", "bindings"} {
			for _, raw := range jsonx.Slice(dt, k) {
				if b, ok := raw.(map[string]any); ok && wrapperSet[jsonx.String(b, "outbound")] {
					inUse = true
				}
			}
		}
		if inUse {
			return errors.New("该代理仍用于 IPv4 回退，请先修改对应域名规则或模板。")
		}
	}
	for _, raw := range jsonx.Slice(cfg, "outbounds") {
		o, ok := raw.(map[string]any)
		if !ok || jsonx.String(o, "tag") == tag || o["xrayctlPrefer6"] != nil {
			continue
		}
		if jsonx.String(jsonx.Map(o, "proxySettings"), "tag") == tag ||
			jsonx.String(jsonx.MapAt(o, "streamSettings", "sockopt"), "dialerProxy") == tag {
			return errors.New("该出站仍被其他出站用作代理或拨号链路，请先修改依赖它的出站。")
		}
	}
	if defRefs+domRefs+uDefRefs+uDomRefs+tplRefs > 0 {
		m.Term.Warn(fmt.Sprintf("出站 %s 仍被引用：入站默认 %d，旧入站域名规则 %d，用户默认 %d，用户域名 %d，用户模板 %d。",
			tag, defRefs, domRefs, uDefRefs, uDomRefs, tplRefs))
		ok, err := m.Term.Confirm(fmt.Sprintf("继续删除出站 %s？", tag), true)
		if err != nil {
			return err
		}
		if !ok {
			m.Term.Info("已取消。")
			return nil
		}
	} else {
		ok, err := m.Term.Confirm(fmt.Sprintf("删除出站 %s？", tag), true)
		if err != nil {
			return err
		}
		if !ok {
			m.Term.Info("已取消。")
			return nil
		}
	}
	cand := jsonx.Clone(cfg)
	var keptOuts []any
	for _, raw := range jsonx.Slice(cand, "outbounds") {
		o, ok := raw.(map[string]any)
		if ok && (jsonx.String(o, "tag") == tag || wrapperSet[jsonx.String(o, "tag")]) {
			continue
		}
		keptOuts = append(keptOuts, raw)
	}
	cand["outbounds"] = keptOuts
	routing := jsonx.EnsureMap(cand, "routing")
	var keptRules []any
	for _, raw := range jsonx.Slice(routing, "rules") {
		if r, ok := raw.(map[string]any); ok && jsonx.String(r, "outboundTag") == tag {
			continue
		}
		keptRules = append(keptRules, raw)
	}
	routing["rules"] = keptRules

	if tplRefs > 0 {
		metaCand := jsonx.Clone(meta)
		mdt := jsonx.EnsureMap(metaCand, "domainTemplates")
		mdt["userBindings"] = dropBindingsByOutbound(jsonx.Slice(mdt, "userBindings"), tag)
		mdt["bindings"] = dropBindingsByOutbound(jsonx.Slice(mdt, "bindings"), tag)
		if err := m.rebuildAllTemplateBindings(cand, metaCand); err != nil {
			return err
		}
		err = m.Store.CommitCandidateWithMetadata(cand, metaCand)
	} else {
		cand, err = m.Store.PrepareCandidateWithUserStats(cand)
		if err == nil {
			err = m.Store.Commit(cand, nil)
		}
	}
	if err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("出站 %s 已删除。", tag))
	return nil
}

func dropBindingsByOutbound(items []any, outboundTag string) []any {
	out := make([]any, 0, len(items))
	for _, raw := range items {
		if m, ok := raw.(map[string]any); ok && jsonx.String(m, "outbound") == outboundTag {
			continue
		}
		out = append(out, raw)
	}
	return out
}

// ModifyProxy preserves the tag so references and existing routing remain valid.
func (m *Manager) ModifyProxy(tag, address, port, user, password string, clearAuth bool) error {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, o := jsonx.FindOutbound(cfg, tag)
	if p := jsonx.String(o, "protocol"); p != "http" && p != "socks" {
		return errors.New("仅支持已配置的 HTTP/SOCKS 代理出站")
	}
	s := jsonx.Map(o, "settings")
	if jsonx.String(s, "address") == "" || s["servers"] != nil {
		return errors.New("不支持旧式多服务器配置")
	}
	if address != "" {
		if !validate.ProxyAddress(address) {
			return errors.New("代理服务器地址无效")
		}
		s["address"] = address
	}
	if port != "" {
		if !validate.Port(port) {
			return errors.New("端口无效")
		}
		s["port"], _ = strconv.Atoi(port)
	}
	if clearAuth {
		if user != "" || password != "" {
			return errors.New("删除认证与设置认证不能同时指定")
		}
		delete(s, "user")
		delete(s, "pass")
		delete(s, "level")
	} else if user != "" || password != "" {
		if user == "" || password == "" {
			return errors.New("用户名和密码必须同时提供")
		}
		s["user"], s["pass"], s["level"] = user, password, 0
	}
	return m.Store.Commit(cfg, nil)
}

// AddLocal makes a local route selectable by tag from all routing commands.
func (m *Manager) AddLocal(ip, fallback string) error {
	local := map[string]bool{}
	for _, addr := range platform.DetectLocalIPs("outbound") {
		local[addr.IP] = true
	}
	if !local[ip] {
		return errors.New("请选择本机可用的出站地址")
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	tag := FreedomTagForIP(ip)
	if fallback != "" {
		if !validate.IPLiteral(fallback) {
			fallback = "出站：" + fallback
		} else if !local[fallback] || strings.Contains(fallback, ":") {
			return errors.New("回退地址必须是本机 IPv4")
		}
		tag = Prefer6Tag(ip, fallback)
		if err = StagePrefer6Outbound(cfg, ip, fallback); err != nil {
			return err
		}
	} else if err = m.StageLocalOutbound(cfg, ip); err != nil {
		return err
	}
	if err = m.Store.Commit(cfg, nil); err != nil {
		return err
	}
	m.Term.Info("本机出站标签：" + tag)
	return nil
}
