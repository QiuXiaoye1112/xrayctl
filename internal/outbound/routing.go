package outbound

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

// TemplateSummary describes a domain template's rule counts.
type TemplateSummary struct {
	Name   string
	Exact  int
	Suffix int
}

// UserIdentity resolves a user's Xray routing identity strictly via Protocol.ExtractUsers.
func (m *Manager) UserIdentity(cfg map[string]any, inboundTag, label string) (string, error) {
	_, inb := jsonx.FindInbound(cfg, inboundTag)
	if inb == nil {
		return "", fmt.Errorf("找不到入站：%s", inboundTag)
	}
	protoID := jsonx.String(inb, "protocol")
	if m.Protocols.ActiveUserModel(inb) == protocol.UserModelNone {
		msg := protoID + " 入站不支持用户级出站规则。"
		if p, ok := m.Protocols.Get(protoID); ok && p.Capabilities().RouteIneligibleMsg != "" {
			msg = p.Capabilities().RouteIneligibleMsg
		}
		return "", errors.New(msg)
	}
	users := m.Protocols.ExtractUsers(inb)
	resolved := ""
	for _, u := range users {
		if u.Label == label {
			resolved = u.ID
			break
		}
	}
	if resolved == "" {
		msg := fmt.Sprintf("找不到入站 %s 的用户 %s。", inboundTag, label)
		if m.Protocols.ActiveUserModel(inb) == protocol.UserModelClients {
			msg = "该用户没有 Xray email 身份，无法安全添加用户路由。"
		}
		return "", errors.New(msg)
	}
	count := 0
	for _, u := range users {
		if u.ID == resolved {
			count++
		}
	}
	if count != 1 {
		return "", errors.New("该入站中的用户身份不唯一，拒绝创建可能同时匹配多个用户的规则。")
	}
	return resolved, nil
}

// UserLabels returns display labels for all eligible users on inboundTag.
func (m *Manager) UserLabels(inboundTag string) []string {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return nil
	}
	_, inb := jsonx.FindInbound(cfg, inboundTag)
	if inb == nil {
		return nil
	}
	var out []string
	for _, u := range m.Protocols.ExtractUsers(inb) {
		if u.Label != "" {
			out = append(out, u.Label)
		}
	}
	return out
}

// NormalizeDomainList parses and validates a comma-separated domain list.
func (m *Manager) NormalizeDomainList(raw string) ([]string, error) {
	if raw == "" || strings.HasPrefix(raw, ",") || strings.HasSuffix(raw, ",") || strings.Contains(raw, ",,") {
		return nil, errors.New("域名列表中不能有空项，请使用英文逗号分隔。")
	}
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		d := strings.ToLower(strings.TrimSpace(part))
		if d == "" {
			return nil, errors.New("域名列表中不能有空项，请使用英文逗号分隔。")
		}
		if strings.HasPrefix(d, "*.") {
			return nil, fmt.Errorf("请输入 %s，并选择“域名及所有子域名”。", strings.TrimPrefix(d, "*."))
		}
		if !validate.Domain(d) {
			return nil, errors.New("域名格式无效，请输入类似 openai.com 的域名。")
		}
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out, nil
}

func isUserRule(r map[string]any, prefix, scope, id string) bool {
	if !strings.HasPrefix(jsonx.String(r, "ruleTag"), prefix) {
		return false
	}
	inbTags := jsonx.StringSlice(r, "inboundTag")
	if len(inbTags) != 1 || inbTags[0] != scope || id == "" {
		return false
	}
	for _, u := range jsonx.StringSlice(r, "user") {
		if u == id {
			return true
		}
	}
	return false
}

func replaceUserTerm(r map[string]any, oldID, newID string) bool {
	seen := map[string]bool{}
	var next []any
	for _, u := range jsonx.StringSlice(r, "user") {
		v := u
		if u == oldID {
			if newID == "" {
				continue
			}
			v = newID
		}
		if !seen[v] {
			seen[v] = true
			next = append(next, v)
		}
	}
	if len(next) == 0 {
		return false
	}
	r["user"] = next
	return true
}

func domainRuleValue(match, domain string) string {
	if match == "suffix" {
		return "domain:" + domain
	}
	return "full:" + domain
}

func parseDomainEntry(val string) (match, domain string) {
	switch {
	case strings.HasPrefix(val, "full:"):
		return "exact", strings.TrimPrefix(val, "full:")
	case strings.HasPrefix(val, "domain:"):
		return "suffix", strings.TrimPrefix(val, "domain:")
	default:
		return "", val
	}
}

func specificityKey(domainExpr string) (negDepth int, isSuffix int, name string) {
	match, d := parseDomainEntry(domainExpr)
	name = d
	depth := len(strings.Split(d, "."))
	if match == "suffix" {
		return -depth, 1, name
	}
	return -depth, 0, name
}

func lessDomainSpecificity(a, b string) bool {
	ad, as, an := specificityKey(a)
	bd, bs, bn := specificityKey(b)
	if ad != bd {
		return ad < bd
	}
	if as != bs {
		return as < bs
	}
	return an < bn
}

// UserRulesSafe verifies no unknown/misordered routing rules affect inboundTag.
func (m *Manager) UserRulesSafe(cfg map[string]any, inboundTag string) error {
	rules := jsonx.Slice(jsonx.Map(cfg, "routing"), "rules")
	var pubIdx, fbIdx, protIdx []int
	for i, raw := range rules {
		r, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		tag := jsonx.String(r, "ruleTag")
		inbTags := jsonx.StringSlice(r, "inboundTag")
		singleThis := len(inbTags) == 1 && inbTags[0] == inboundTag
		scoped := r["inboundTag"] == nil
		if !scoped {
			for _, t := range inbTags {
				if t == inboundTag {
					scoped = true
					break
				}
			}
		}
		isBlockedDefault := jsonx.String(r, "outboundTag") == "blocked" &&
			(sliceEq(jsonx.StringSlice(r, "ip"), []string{"geoip:private"}) ||
				sliceEq(jsonx.StringSlice(r, "protocol"), []string{"bittorrent"}))
		knownManaged := (singleThis && (strings.HasPrefix(tag, "xrayctl-user-limit:") ||
			strings.HasPrefix(tag, "xrayctl-user-outbound:") ||
			strings.HasPrefix(tag, "xrayctl-user-domain:") ||
			strings.HasPrefix(tag, "xrayctl-domain:") ||
			strings.HasPrefix(tag, "xrayctl-v6:") ||
			tag == "xrayctl-outbound:"+inboundTag)) ||
			strings.HasPrefix(tag, "xrayctl-security:") ||
			isBlockedDefault
		if !knownManaged && scoped {
			return errors.New("该入站存在无法安全调整的自定义路由或托管规则顺序；为保留现有语义，拒绝修改用户路由。")
		}
		if singleThis && strings.HasPrefix(tag, "xrayctl-domain:") {
			pubIdx = append(pubIdx, i)
		}
		if singleThis && tag == "xrayctl-outbound:"+inboundTag {
			fbIdx = append(fbIdx, i)
		}
		if (singleThis && strings.HasPrefix(tag, "xrayctl-user-limit:")) ||
			strings.HasPrefix(tag, "xrayctl-security:") || isBlockedDefault {
			protIdx = append(protIdx, i)
		}
	}
	if len(pubIdx) > 0 && len(fbIdx) > 0 {
		for _, p := range pubIdx {
			if p >= fbIdx[0] {
				return errors.New("该入站存在无法安全调整的自定义路由或托管规则顺序；为保留现有语义，拒绝修改用户路由。")
			}
		}
	}
	boundary := len(rules)
	if len(pubIdx) > 0 && pubIdx[0] < boundary {
		boundary = pubIdx[0]
	}
	if len(fbIdx) > 0 && fbIdx[0] < boundary {
		boundary = fbIdx[0]
	}
	for _, p := range protIdx {
		if p >= boundary {
			return errors.New("该入站存在无法安全调整的自定义路由或托管规则顺序；为保留现有语义，拒绝修改用户路由。")
		}
	}
	return nil
}

func sliceEq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// RebuildUserRules orders per-user domain rules (by specificity) before public domain rules,
// and user default rules before the inbound fallback rule.
func RebuildUserRules(cfg map[string]any, inboundTag string) {
	routing := jsonx.EnsureMap(cfg, "routing")
	if routing["domainStrategy"] == nil {
		routing["domainStrategy"] = "IPIfNonMatch"
	}
	var personal, userDefaults, base []any
	for _, raw := range jsonx.Slice(routing, "rules") {
		r, ok := raw.(map[string]any)
		if !ok {
			base = append(base, raw)
			continue
		}
		rt := jsonx.String(r, "ruleTag")
		inbTags := jsonx.StringSlice(r, "inboundTag")
		singleThis := len(inbTags) == 1 && inbTags[0] == inboundTag
		switch {
		case singleThis && strings.HasPrefix(rt, "xrayctl-user-domain:"):
			personal = append(personal, raw)
		case singleThis && strings.HasPrefix(rt, "xrayctl-user-outbound:"):
			userDefaults = append(userDefaults, raw)
		default:
			base = append(base, raw)
		}
	}
	sort.SliceStable(personal, func(i, j int) bool {
		di := firstDomain(personal[i].(map[string]any))
		dj := firstDomain(personal[j].(map[string]any))
		return lessDomainSpecificity(di, dj)
	})
	publicAt := len(base)
	defaultAt := len(base)
	for i, raw := range base {
		r, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		rt := jsonx.String(r, "ruleTag")
		inbTags := jsonx.StringSlice(r, "inboundTag")
		isPub := len(inbTags) == 1 && inbTags[0] == inboundTag && strings.HasPrefix(rt, "xrayctl-domain:")
		isDef := rt == "xrayctl-outbound:"+inboundTag
		if (isPub || isDef) && i < publicAt {
			publicAt = i
		}
		if isDef && i < defaultAt {
			defaultAt = i
		}
	}
	ordered := make([]any, 0, len(base)+len(personal)+len(userDefaults))
	ordered = append(ordered, base[:publicAt]...)
	ordered = append(ordered, personal...)
	ordered = append(ordered, base[publicAt:defaultAt]...)
	ordered = append(ordered, userDefaults...)
	ordered = append(ordered, base[defaultAt:]...)
	routing["rules"] = ordered
}

func firstDomain(r map[string]any) string {
	ds := jsonx.StringSlice(r, "domain")
	if len(ds) > 0 {
		return ds[0]
	}
	return ""
}

// --- Public domain rules ---

// AddDomainRule adds public domain rules to an inbound preserving specificity ordering.
func (m *Manager) AddDomainRule(inboundTag, match, domainsRaw, outboundRef string, promptDetails bool) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	var err error
	localIP := ""
	if inboundTag == "" && !promptDetails && m.SelectInbound != nil {
		inboundTag, err = m.SelectInbound()
		if err != nil {
			return err
		}
		promptDetails = true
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
	if promptDetails || (match == "" && domainsRaw == "" && outboundRef == "") {
		mc, err := m.Term.Choose("匹配方式", "域名及所有子域名", "仅精确域名")
		if err != nil {
			return err
		}
		if mc == 1 {
			match = "suffix"
		} else {
			match = "exact"
		}
		domainsRaw, err = m.PromptDomainList()
		if err != nil {
			return err
		}
		outboundRef, localIP, err = m.SelectOutbound(true, true, true, "", "domain")
		if err != nil {
			return err
		}
	} else {
		if match != "suffix" && match != "exact" {
			return errors.New("匹配方式只能是 suffix 或 exact。")
		}
		if !m.Exists(outboundRef) && outboundRef != "direct" {
			return fmt.Errorf("找不到出站：%s", outboundRef)
		}
	}
	domains, err := m.NormalizeDomainList(domainsRaw)
	if err != nil {
		return err
	}
	cand := jsonx.Clone(cfg)
	var added int
	for _, d := range domains {
		expr := domainRuleValue(match, d)
		dup := false
		for _, raw := range jsonx.Slice(jsonx.Map(cand, "routing"), "rules") {
			r, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			inbTags := jsonx.StringSlice(r, "inboundTag")
			if strings.HasPrefix(jsonx.String(r, "ruleTag"), "xrayctl-domain:") &&
				len(inbTags) == 1 && inbTags[0] == inboundTag && firstDomain(r) == expr {
				dup = true
				break
			}
		}
		if dup {
			m.Term.Warn(fmt.Sprintf("已跳过已有域名规则：%s %s %s。", inboundTag, match, d))
			continue
		}
		ruleTag := uniqueRuleTag(cand, "xrayctl-domain:", 4)
		newRule := map[string]any{
			"type":        "field",
			"inboundTag":  []any{inboundTag},
			"domain":      []any{expr},
			"outboundTag": outboundRef,
			"ruleTag":     ruleTag,
		}
		insertDomainRule(cand, inboundTag, match, d, newRule)
		added++
	}
	if added == 0 {
		return nil
	}
	if err := m.StageLocalOutbound(cand, localIP); err != nil {
		return err
	}
	cand, err = m.Store.PrepareCandidateWithUserStats(cand)
	if err != nil {
		return err
	}
	if err := m.Store.Commit(cand, nil); err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("已添加域名规则：%s %s（%d 条） -> %s。", inboundTag, match, added, outboundRef))
	return nil
}

func uniqueRuleTag(cfg map[string]any, prefix string, hexBytes int) string {
	existing := map[string]bool{}
	for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
		if r, ok := raw.(map[string]any); ok {
			existing[jsonx.String(r, "ruleTag")] = true
		}
	}
	for {
		tag := prefix + protocol.RandomHex(hexBytes)
		if !existing[tag] {
			return tag
		}
	}
}

func insertDomainRule(cfg map[string]any, inboundTag, match, domain string, newRule map[string]any) {
	routing := jsonx.EnsureMap(cfg, "routing")
	if routing["domainStrategy"] == nil {
		routing["domainStrategy"] = "IPIfNonMatch"
	}
	rules := jsonx.Slice(routing, "rules")
	priorityIdx := -1
	defaultIdx := -1
	lastDomIdx := -1
	for i, raw := range rules {
		r, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		rt := jsonx.String(r, "ruleTag")
		inbTags := jsonx.StringSlice(r, "inboundTag")
		singleThis := len(inbTags) == 1 && inbTags[0] == inboundTag
		isManagedDom := singleThis && strings.HasPrefix(rt, "xrayctl-domain:")
		if isManagedDom {
			lastDomIdx = i
			expr := firstDomain(r)
			if strings.HasPrefix(expr, "domain:") {
				if match == "exact" && priorityIdx == -1 {
					priorityIdx = i
				} else if match == "suffix" && priorityIdx == -1 {
					existingName := strings.TrimPrefix(expr, "domain:")
					ed := len(strings.Split(existingName, "."))
					nd := len(strings.Split(domain, "."))
					if ed < nd || (ed == nd && len(existingName) < len(domain)) {
						priorityIdx = i
					}
				}
			}
		}
		if defaultIdx == -1 && (rt == "xrayctl-outbound:"+inboundTag || (singleThis && strings.HasPrefix(rt, "xrayctl-user-outbound:"))) {
			defaultIdx = i
		}
	}
	insertAt := len(rules)
	switch {
	case priorityIdx >= 0 && defaultIdx >= 0:
		if priorityIdx < defaultIdx {
			insertAt = priorityIdx
		} else {
			insertAt = defaultIdx
		}
	case priorityIdx >= 0:
		insertAt = priorityIdx
	case defaultIdx >= 0:
		insertAt = defaultIdx
	case lastDomIdx >= 0:
		insertAt = lastDomIdx + 1
	}
	out := make([]any, 0, len(rules)+1)
	out = append(out, rules[:insertAt]...)
	out = append(out, newRule)
	out = append(out, rules[insertAt:]...)
	routing["rules"] = out
}

// ListDomainRules lists public domain rules (optionally filtered to one inbound).
func (m *Manager) ListDomainRules(inboundTag string, hideTemplates bool) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	m.Term.Heading("域名分流规则")
	return m.ListDomainRulesBody(inboundTag, hideTemplates)
}

// ListDomainRulesBody lists public domain rules without printing a top Heading.
func (m *Manager) ListDomainRulesBody(inboundTag string, hideTemplates bool) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	found := false
	for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
		r, ok := raw.(map[string]any)
		if !ok || !strings.HasPrefix(jsonx.String(r, "ruleTag"), "xrayctl-domain:") {
			continue
		}
		if hideTemplates && jsonx.String(r, "template") != "" {
			continue
		}
		inbTags := jsonx.StringSlice(r, "inboundTag")
		rInb := "?"
		if len(inbTags) > 0 {
			rInb = inbTags[0]
		}
		if inboundTag != "" && rInb != inboundTag {
			continue
		}
		match, d := parseDomainEntry(firstDomain(r))
		label := "精确"
		if match == "suffix" {
			label = "子域名"
		}
		_, _ = fmt.Fprintf(m.Term.Out, "  %s  %s  %s → %s\n",
			ui.ClipCell(rInb, 14), ui.PadRight(label, 6), ui.PadRight(d, 24), DisplayName(cfg, jsonx.String(r, "outboundTag")))
		found = true
	}
	if !found {
		_, _ = fmt.Fprintln(m.Term.Out, "  "+m.Term.Badge("muted", "暂无直接域名规则"))
	}
	return nil
}

// DeleteDomainRule deletes direct public domain rules from an inbound.
func (m *Manager) DeleteDomainRule(inboundTag, match, domain string, directOnly bool) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	if match != "" || domain != "" {
		if inboundTag == "" || match == "" || domain == "" {
			return errors.New("用法：xrayctl outbound rule delete [入站] [suffix|exact] [域名]")
		}
		if match != "suffix" && match != "exact" {
			return errors.New("匹配方式只能是 suffix 或 exact。")
		}
		expr := domainRuleValue(match, strings.ToLower(strings.TrimSpace(domain)))
		cand := jsonx.Clone(cfg)
		routing := jsonx.EnsureMap(cand, "routing")
		var kept []any
		removed := 0
		templateOwned := false
		for _, raw := range jsonx.Slice(routing, "rules") {
			r, ok := raw.(map[string]any)
			if !ok {
				kept = append(kept, raw)
				continue
			}
			inbTags := jsonx.StringSlice(r, "inboundTag")
			if strings.HasPrefix(jsonx.String(r, "ruleTag"), "xrayctl-domain:") &&
				len(inbTags) == 1 && inbTags[0] == inboundTag && firstDomain(r) == expr {
				if jsonx.String(r, "template") != "" {
					templateOwned = true
					kept = append(kept, raw)
					continue
				}
				removed++
				continue
			}
			kept = append(kept, raw)
		}
		if removed == 0 {
			if templateOwned {
				return errors.New("该域名规则由模板管理，请在“管理模板”中调整模板或移除模板。")
			}
			return fmt.Errorf("找不到域名规则：%s %s %s", inboundTag, match, domain)
		}
		routing["rules"] = kept
		cand, err = m.Store.PrepareCandidateWithUserStats(cand)
		if err != nil {
			return err
		}
		if err := m.Store.Commit(cand, nil); err != nil {
			return err
		}
		m.Term.Info(fmt.Sprintf("已删除域名规则：%s %s %s。", inboundTag, match, domain))
		return nil
	}

	type entry struct{ match, domain, out string }
	var items []entry
	for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
		r, ok := raw.(map[string]any)
		if !ok || !strings.HasPrefix(jsonx.String(r, "ruleTag"), "xrayctl-domain:") {
			continue
		}
		if directOnly && jsonx.String(r, "template") != "" {
			continue
		}
		inbTags := jsonx.StringSlice(r, "inboundTag")
		if inboundTag != "" && (len(inbTags) != 1 || inbTags[0] != inboundTag) {
			continue
		}
		mt, dm := parseDomainEntry(firstDomain(r))
		items = append(items, entry{match: mt, domain: dm, out: jsonx.String(r, "outboundTag")})
	}
	if len(items) == 0 {
		m.Term.Warn("没有可删除的域名分流规则。")
		return nil
	}
	labels := make([]string, len(items))
	for i, it := range items {
		ml := "精确"
		if it.match == "suffix" {
			ml = "子域名"
		}
		labels[i] = fmt.Sprintf("%s（%s → %s）", it.domain, ml, DisplayName(cfg, it.out))
	}
	chosenIdx := 0
	if len(items) > 1 {
		idx, err := m.Term.Choose("选择要删除的规则", labels...)
		if err != nil {
			return err
		}
		chosenIdx = idx - 1
	}
	chosen := items[chosenIdx]
	ok, err := m.Term.Confirm(fmt.Sprintf("确认删除 %s？", labels[chosenIdx]), true)
	if err != nil {
		return err
	}
	if !ok {
		m.Term.Info("已取消。")
		return nil
	}
	return m.DeleteDomainRule(inboundTag, chosen.match, chosen.domain, directOnly)
}

// --- User-level outbound routing ---

// UserList displays per-user routing overview for inboundTag.
func (m *Manager) UserList(inboundTag string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, inb := jsonx.FindInbound(cfg, inboundTag)
	if inb == nil {
		return fmt.Errorf("找不到入站：%s", inboundTag)
	}
	fallback := DisplayName(cfg, InboundDefault(cfg, inboundTag))
	_, _ = fmt.Fprintf(m.Term.Out, "入站：%s | 入站默认：%s\n", inboundTag, fallback)
	users := m.Protocols.ExtractUsers(inb)
	idCount := map[string]int{}
	nameCount := map[string]int{}
	for _, u := range users {
		idCount[u.ID]++
		nameCount[u.Label]++
	}
	rules := jsonx.Slice(jsonx.Map(cfg, "routing"), "rules")
	for _, u := range users {
		if u.Label == "" {
			continue
		}
		if u.ID == "" {
			m.Term.Warn("该用户没有 Xray email 身份，无法安全添加用户路由。")
			continue
		}
		if idCount[u.ID] != 1 || nameCount[u.Label] != 1 {
			m.Term.Warn("该入站中的用户身份不唯一，拒绝创建可能同时匹配多个用户的规则。")
			continue
		}
		userOut := ""
		domCount := 0
		for _, raw := range rules {
			r, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if isUserRule(r, "xrayctl-user-domain:", inboundTag, u.ID) {
				domCount++
			} else if userOut == "" && isUserRule(r, "xrayctl-user-outbound:", inboundTag, u.ID) {
				userOut = jsonx.String(r, "outboundTag")
			}
		}
		inh := "是"
		outDisp := "继承入站"
		if userOut != "" {
			inh = "否"
			outDisp = DisplayName(cfg, userOut)
		}
		_, _ = fmt.Fprintf(m.Term.Out, "%s\t%s\t%s\t%d\n", u.Label, outDisp, inh, domCount)
	}
	return nil
}

// UserDefaultSet sets a user's default outbound (or "@inherit" to unset).
func (m *Manager) UserDefaultSet(inboundTag, label, outboundRef string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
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
	identity, err := m.UserIdentity(cfg, inboundTag, label)
	if err != nil {
		return err
	}
	localIP := ""
	if outboundRef == "" {
		outboundRef, localIP, err = m.SelectOutbound(true, true, false, inboundTag, "")
		if err != nil {
			return err
		}
	}
	if outboundRef == "@inherit" {
		return m.UserDefaultUnset(inboundTag, label)
	}
	if localIP == "" {
		if resolved, rerr := m.ResolveReference(cfg, outboundRef); rerr == nil {
			outboundRef = resolved
		} else if outboundRef != "direct" {
			return fmt.Errorf("找不到出站：%s", outboundRef)
		}
	}
	if err := m.UserRulesSafe(cfg, inboundTag); err != nil {
		return err
	}
	cand := jsonx.Clone(cfg)
	routing := jsonx.EnsureMap(cand, "routing")
	var kept []any
	for _, raw := range jsonx.Slice(routing, "rules") {
		r, ok := raw.(map[string]any)
		if ok && isUserRule(r, "xrayctl-user-outbound:", inboundTag, identity) {
			if replaceUserTerm(r, identity, "") {
				kept = append(kept, r)
			}
			continue
		}
		kept = append(kept, raw)
	}
	ruleTag := uniqueRuleTag(cand, "xrayctl-user-outbound:", 12)
	kept = append(kept, map[string]any{
		"type":        "field",
		"inboundTag":  []any{inboundTag},
		"user":        []any{identity},
		"outboundTag": outboundRef,
		"ruleTag":     ruleTag,
	})
	routing["rules"] = kept
	if err := m.StageLocalOutbound(cand, localIP); err != nil {
		return err
	}
	RebuildUserRules(cand, inboundTag)
	if jsonx.Equal(cfg, cand) {
		m.Term.Info(fmt.Sprintf("用户 %s 的默认出站已是 %s。", label, DisplayName(cand, outboundRef)))
		return nil
	}
	cand, err = m.Store.PrepareCandidateWithUserStats(cand)
	if err != nil {
		return err
	}
	err = m.Store.Commit(cand, nil)
	if err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("已设置用户 %s 默认出站为 %s。", label, DisplayName(cand, outboundRef)))
	return nil
}

// UserDefaultUnset removes a user's independent default outbound.
func (m *Manager) UserDefaultUnset(inboundTag, label string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	identity, err := m.UserIdentity(cfg, inboundTag, label)
	if err != nil {
		return err
	}
	cand := jsonx.Clone(cfg)
	routing := jsonx.EnsureMap(cand, "routing")
	var kept []any
	for _, raw := range jsonx.Slice(routing, "rules") {
		r, ok := raw.(map[string]any)
		if ok && isUserRule(r, "xrayctl-user-outbound:", inboundTag, identity) {
			if replaceUserTerm(r, identity, "") {
				kept = append(kept, r)
			}
			continue
		}
		kept = append(kept, raw)
	}
	routing["rules"] = kept
	if jsonx.Equal(cfg, cand) {
		m.Term.Info(fmt.Sprintf("%s / %s 没有独立默认出站。", inboundTag, label))
		return nil
	}
	cand, err = m.Store.PrepareCandidateWithUserStats(cand)
	if err != nil {
		return err
	}
	if err := m.Store.Commit(cand, nil); err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("已取消 %s / %s 的独立默认出站。", inboundTag, label))
	return nil
}

// UserDefault returns a user's configured default outbound tag (or "").
func (m *Manager) UserDefault(cfg map[string]any, inboundTag, identity string) string {
	for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
		if r, ok := raw.(map[string]any); ok && isUserRule(r, "xrayctl-user-outbound:", inboundTag, identity) {
			return jsonx.String(r, "outboundTag")
		}
	}
	return ""
}

// UserDomainAdd adds personal domain routing rules for a user.
func (m *Manager) UserDomainAdd(inboundTag, label, match, domainsRaw, outboundRef, localIP string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	if match != "suffix" && match != "exact" {
		return errors.New("匹配方式只能是 suffix 或 exact。")
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	identity, err := m.UserIdentity(cfg, inboundTag, label)
	if err != nil {
		return err
	}
	if outboundRef == "" {
		return errors.New("未指定目标出站。")
	}
	if localIP == "" && !m.Exists(outboundRef) && outboundRef != "direct" && outboundRef != "blocked" {
		return fmt.Errorf("找不到出站：%s", outboundRef)
	}
	domains, err := m.NormalizeDomainList(domainsRaw)
	if err != nil {
		return err
	}
	if err := m.UserRulesSafe(cfg, inboundTag); err != nil {
		return err
	}
	cand := jsonx.Clone(cfg)
	routing := jsonx.EnsureMap(cand, "routing")
	rules := jsonx.Slice(routing, "rules")
	added := 0
	for _, d := range domains {
		expr := domainRuleValue(match, d)
		dup := false
		for _, raw := range rules {
			if r, ok := raw.(map[string]any); ok && isUserRule(r, "xrayctl-user-domain:", inboundTag, identity) && firstDomain(r) == expr {
				dup = true
				break
			}
		}
		if dup {
			m.Term.Warn("已跳过该用户已有规则：" + d)
			continue
		}
		rt := uniqueRuleTag(cand, "xrayctl-user-domain:", 12)
		rules = append(rules, map[string]any{
			"type":        "field",
			"inboundTag":  []any{inboundTag},
			"user":        []any{identity},
			"domain":      []any{expr},
			"outboundTag": outboundRef,
			"ruleTag":     rt,
		})
		routing["rules"] = rules
		added++
	}
	if added == 0 {
		return nil
	}
	if err := m.StageLocalOutbound(cand, localIP); err != nil {
		return err
	}
	RebuildUserRules(cand, inboundTag)
	cand, err = m.Store.PrepareCandidateWithUserStats(cand)
	if err != nil {
		return err
	}
	if err := m.Store.Commit(cand, nil); err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("已更新 %s / %s 的专属域名分流。", inboundTag, label))
	return nil
}

// UserDomainRule is the displayable part of one managed user rule.
type UserDomainRule struct {
	Match, Domain, Outbound, Template string
}

func (rule UserDomainRule) MatchLabel() string {
	if rule.Match == "suffix" {
		return "域名及子域名"
	}
	return "精确域名"
}

// UserDomainRules uses the same scope as UserDomainDelete. Generated rule tags
// are opaque and do not necessarily contain an inbound name or user identity.
func UserDomainRules(cfg map[string]any, inboundTag, identity string, directOnly bool) []UserDomainRule {
	var items []UserDomainRule
	for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
		r, _ := raw.(map[string]any)
		if !isUserRule(r, "xrayctl-user-domain:", inboundTag, identity) {
			continue
		}
		tpl := jsonx.String(r, "template")
		if directOnly && tpl != "" {
			continue
		}
		mt, dm := parseDomainEntry(firstDomain(r))
		if mt == "" || dm == "" {
			continue
		}
		items = append(items, UserDomainRule{Match: mt, Domain: dm, Outbound: jsonx.String(r, "outboundTag"), Template: tpl})
	}
	return items
}

// UserDomainList prints the complete user rule list, including template sources.
func (m *Manager) UserDomainList(inboundTag, label string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	identity, err := m.UserIdentity(cfg, inboundTag, label)
	if err != nil {
		return err
	}
	m.PrintUserDomainRules(cfg, inboundTag, identity, false)
	return nil
}

// PrintUserDomainRules uses the same configuration snapshot as the menu.
func (m *Manager) PrintUserDomainRules(cfg map[string]any, inboundTag, identity string, directOnly bool) {
	items := UserDomainRules(cfg, inboundTag, identity, directOnly)
	if len(items) == 0 {
		empty := "暂无域名分流规则"
		if directOnly {
			empty = "暂无直接域名规则"
		}
		_, _ = fmt.Fprintln(m.Term.Out, "  "+m.Term.Badge("muted", empty))
		return
	}
	for _, item := range items {
		source := ""
		if item.Template != "" {
			source = "（模板：" + item.Template + "）"
		}
		_, _ = fmt.Fprintf(m.Term.Out, "  %s  %s → %s%s\n", ui.PadRight(item.MatchLabel(), 12), ui.PadRight(item.Domain, 24), DisplayName(cfg, item.Outbound), source)
	}
}

// UserDomainDelete removes personal (non-template) domain rules for a user.
func (m *Manager) UserDomainDelete(inboundTag, label, match, domainsRaw string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	if match != "suffix" && match != "exact" {
		return errors.New("匹配方式只能是 suffix 或 exact。")
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	identity, err := m.UserIdentity(cfg, inboundTag, label)
	if err != nil {
		return err
	}
	domains, err := m.NormalizeDomainList(domainsRaw)
	if err != nil {
		return err
	}
	targets := map[string]bool{}
	for _, d := range domains {
		targets[domainRuleValue(match, d)] = true
	}
	for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
		if r, ok := raw.(map[string]any); ok && isUserRule(r, "xrayctl-user-domain:", inboundTag, identity) && jsonx.String(r, "template") != "" && targets[firstDomain(r)] {
			return errors.New("所选域名属于用户模板，请在模板库修改域名；变更会同步到应用该模板的用户。")
		}
	}
	cand := jsonx.Clone(cfg)
	routing := jsonx.EnsureMap(cand, "routing")
	var kept []any
	for _, raw := range jsonx.Slice(routing, "rules") {
		r, ok := raw.(map[string]any)
		if ok && isUserRule(r, "xrayctl-user-domain:", inboundTag, identity) && targets[firstDomain(r)] {
			if replaceUserTerm(r, identity, "") {
				kept = append(kept, r)
			}
			continue
		}
		kept = append(kept, raw)
	}
	routing["rules"] = kept
	meta := m.Store.ReadMetaOrEmpty()
	if err := m.rebuildUserTemplateConfig(cand, meta); err != nil {
		return err
	}
	if jsonx.Equal(cfg, cand) {
		m.Term.Info(fmt.Sprintf("%s / %s 的域名规则没有变化。", inboundTag, label))
		return nil
	}
	cand, err = m.Store.PrepareCandidateWithUserStats(cand)
	if err != nil {
		return err
	}
	if err := m.Store.Commit(cand, nil); err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("已删除 %s / %s 指定类型的匹配域名规则。", inboundTag, label))
	return nil
}

// UserRestore removes all user-specific default, domain, and template rules so the user inherits inbound routing.
func (m *Manager) UserRestore(inboundTag, label string, assumeYes bool) error {
	if !m.Term.IsTTY && !assumeYes {
		return errors.New("非交互恢复继承必须显式添加 --yes；未修改用户路由。")
	}
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	identity, err := m.UserIdentity(cfg, inboundTag, label)
	if err != nil {
		return err
	}
	if !assumeYes {
		ok, err := m.Term.Confirm(fmt.Sprintf("恢复用户 %s 继承入站规则？", label), true)
		if err != nil {
			return err
		}
		if !ok {
			m.Term.Info("已取消。")
			return nil
		}
	}
	cand := jsonx.Clone(cfg)
	routing := jsonx.EnsureMap(cand, "routing")
	var kept []any
	for _, raw := range jsonx.Slice(routing, "rules") {
		r, ok := raw.(map[string]any)
		if ok && (isUserRule(r, "xrayctl-user-outbound:", inboundTag, identity) || isUserRule(r, "xrayctl-user-domain:", inboundTag, identity)) {
			if replaceUserTerm(r, identity, "") {
				kept = append(kept, r)
			}
			continue
		}
		kept = append(kept, raw)
	}
	routing["rules"] = kept
	cand, err = m.Store.PrepareCandidateWithUserStats(cand)
	if err != nil {
		return err
	}
	err = m.Store.Commit(cand, &state.MetaMutator{
		Name: "user_template_identity",
		Tag:  inboundTag,
		Apply: func(meta map[string]any) error {
			resolved := m.Store.ResolveUserTemplateBindings(cfg, meta)
			dt := jsonx.EnsureMap(resolved, "domainTemplates")
			var keptB []any
			for _, raw := range jsonx.Slice(dt, "userBindings") {
				b, ok := raw.(map[string]any)
				if ok && jsonx.String(b, "inbound") == inboundTag && jsonx.String(b, "user") == identity {
					continue
				}
				keptB = append(keptB, raw)
			}
			if keptB == nil {
				keptB = []any{}
			}
			dt["userBindings"] = keptB
			meta["domainTemplates"] = dt
			return nil
		},
	})
	if err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("%s / %s 已恢复继承入站路由。", inboundTag, label))
	return nil
}

// --- Domain Template Library ---

// ListTemplates lists all templates with exact and suffix counts.
func (m *Manager) ListTemplates() []TemplateSummary {
	meta, err := m.Store.ReadMeta()
	if err != nil {
		return nil
	}
	var out []TemplateSummary
	for _, raw := range jsonx.Slice(jsonx.Map(meta, "domainTemplates"), "templates") {
		if t, ok := raw.(map[string]any); ok {
			out = append(out, TemplateSummary{
				Name:   jsonx.String(t, "name"),
				Exact:  len(jsonx.Slice(t, "exact")),
				Suffix: len(jsonx.Slice(t, "suffix")),
			})
		}
	}
	return out
}

// TemplateExists reports whether a template exists in metadata.
func (m *Manager) TemplateExists(name string) bool {
	for _, t := range m.ListTemplates() {
		if t.Name == name {
			return true
		}
	}
	return false
}

// PromptDomainList prompts a comma-separated domain list and retries on invalid input.
func (m *Manager) PromptDomainList() (string, error) {
	for {
		raw, err := m.Term.PromptValue("域名（多个请用英文逗号分隔）", "")
		if err != nil {
			return "", err
		}
		if _, err := m.NormalizeDomainList(raw); err != nil {
			m.Term.Warn(err.Error())
			continue
		}
		return raw, nil
	}
}

// CreateTemplate creates a new empty domain template.
func (m *Manager) CreateTemplate(name string) error {
	if name == "" {
		var err error
		for {
			name, err = m.Term.PromptValidated("模板名称", "", validate.Tag, "名称只能包含字母、数字、点、下划线和横线。")
			if err != nil {
				return err
			}
			if m.TemplateExists(name) {
				m.Term.Warn("模板已存在，请重新输入。")
				continue
			}
			break
		}
	}
	if !validate.Tag(name) {
		return errors.New("模板名称无效")
	}
	if m.TemplateExists(name) {
		return fmt.Errorf("模板已存在：%s", name)
	}
	if err := m.Store.CommitMetadata(func(meta map[string]any) error {
		dt := jsonx.EnsureMap(meta, "domainTemplates")
		dt["templates"] = append(jsonx.Slice(dt, "templates"), map[string]any{
			"name":   name,
			"exact":  []any{},
			"suffix": []any{},
		})
		return nil
	}); err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("模板 %s 已创建。", name))
	return nil
}

// AddTemplateDomains adds domains to a template and synchronizes all bound inbounds & users.
func (m *Manager) AddTemplateDomains(name, match, domainsRaw string) error {
	if match != "exact" && match != "suffix" {
		return errors.New("匹配方式只能是 suffix 或 exact。")
	}
	domains, err := m.NormalizeDomainList(domainsRaw)
	if err != nil {
		return err
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	meta, err := m.Store.ReadMeta()
	if err != nil {
		return err
	}
	metaCand := jsonx.Clone(meta)
	found := false
	for _, raw := range jsonx.Slice(jsonx.Map(metaCand, "domainTemplates"), "templates") {
		t, ok := raw.(map[string]any)
		if !ok || jsonx.String(t, "name") != name {
			continue
		}
		found = true
		existing := map[string]bool{}
		for _, d := range jsonx.StringSlice(t, match) {
			existing[d] = true
		}
		for _, d := range domains {
			existing[d] = true
		}
		var merged []string
		for d := range existing {
			merged = append(merged, d)
		}
		sort.Strings(merged)
		arr := make([]any, len(merged))
		for i, d := range merged {
			arr[i] = d
		}
		t[match] = arr
	}
	if !found {
		return fmt.Errorf("找不到模板：%s", name)
	}
	cand := jsonx.Clone(cfg)
	if err := m.rebuildAllTemplateBindings(cand, metaCand); err != nil {
		return err
	}
	if err := m.Store.CommitCandidateWithMetadata(cand, metaCand); err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("模板 %s 已更新，已同步到已应用的入站和用户。", name))
	return nil
}

// DeleteTemplateDomains removes domains from a template and resyncs bindings.
func (m *Manager) DeleteTemplateDomains(name, match, domainsRaw string) error {
	if match != "exact" && match != "suffix" {
		return errors.New("匹配方式只能是 suffix 或 exact。")
	}
	domains, err := m.NormalizeDomainList(domainsRaw)
	if err != nil {
		return err
	}
	drop := map[string]bool{}
	for _, d := range domains {
		drop[d] = true
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	meta, err := m.Store.ReadMeta()
	if err != nil {
		return err
	}
	metaCand := jsonx.Clone(meta)
	for _, raw := range jsonx.Slice(jsonx.Map(metaCand, "domainTemplates"), "templates") {
		t, ok := raw.(map[string]any)
		if !ok || jsonx.String(t, "name") != name {
			continue
		}
		var kept []any
		for _, d := range jsonx.StringSlice(t, match) {
			if !drop[d] {
				kept = append(kept, d)
			}
		}
		if kept == nil {
			kept = []any{}
		}
		t[match] = kept
	}
	cand := jsonx.Clone(cfg)
	if err := m.rebuildAllTemplateBindings(cand, metaCand); err != nil {
		return err
	}
	if err := m.Store.CommitCandidateWithMetadata(cand, metaCand); err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("模板 %s 已更新，已同步到已应用的入站和用户。", name))
	return nil
}

// DeleteTemplate deletes a template and all its bindings.
func (m *Manager) DeleteTemplate(name string) error {
	if !m.TemplateExists(name) {
		return fmt.Errorf("找不到模板：%s", name)
	}
	ok, err := m.Term.Confirm(fmt.Sprintf("删除模板 %s 及其全部绑定？", name), true)
	if err != nil {
		return err
	}
	if !ok {
		m.Term.Info("已取消。")
		return nil
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	meta, err := m.Store.ReadMeta()
	if err != nil {
		return err
	}
	metaCand := jsonx.Clone(meta)
	dt := jsonx.EnsureMap(metaCand, "domainTemplates")
	var keptTpls []any
	for _, raw := range jsonx.Slice(dt, "templates") {
		if t, ok := raw.(map[string]any); ok && jsonx.String(t, "name") == name {
			continue
		}
		keptTpls = append(keptTpls, raw)
	}
	dt["templates"] = keptTpls
	for _, k := range []string{"bindings", "userBindings"} {
		var kept []any
		for _, raw := range jsonx.Slice(dt, k) {
			if b, ok := raw.(map[string]any); ok && jsonx.String(b, "template") == name {
				continue
			}
			kept = append(kept, raw)
		}
		dt[k] = kept
	}
	cand := jsonx.Clone(cfg)
	if err := m.rebuildAllTemplateBindings(cand, metaCand); err != nil {
		return err
	}
	if err := m.Store.CommitCandidateWithMetadata(cand, metaCand); err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("模板 %s 已删除。", name))
	return nil
}

// ApplyInboundTemplate binds a template to an inbound.
func (m *Manager) ApplyInboundTemplate(inboundTag, name, outboundRef, localIP string) error {
	if !m.InboundExists(inboundTag) {
		return fmt.Errorf("找不到入站：%s", inboundTag)
	}
	if !m.TemplateExists(name) {
		return fmt.Errorf("找不到模板：%s", name)
	}
	if localIP == "" && !m.Exists(outboundRef) && outboundRef != "direct" {
		return fmt.Errorf("找不到出站：%s", outboundRef)
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	meta, err := m.Store.ReadMeta()
	if err != nil {
		return err
	}
	metaCand := jsonx.Clone(meta)
	dt := jsonx.EnsureMap(metaCand, "domainTemplates")
	var next []any
	for _, raw := range jsonx.Slice(dt, "bindings") {
		if b, ok := raw.(map[string]any); ok && jsonx.String(b, "inbound") == inboundTag && jsonx.String(b, "template") == name {
			continue
		}
		next = append(next, raw)
	}
	next = append(next, map[string]any{"inbound": inboundTag, "template": name, "outbound": outboundRef})
	dt["bindings"] = next

	cand := jsonx.Clone(cfg)
	if err := m.rebuildInboundTemplateConfig(cand, inboundTag, metaCand); err != nil {
		return err
	}
	if err := m.StageLocalOutbound(cand, localIP); err != nil {
		return err
	}
	if err := m.Store.CommitCandidateWithMetadata(cand, metaCand); err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("模板 %s 已应用到入站 %s（出站：%s）。", name, inboundTag, outboundRef))
	return nil
}

// RemoveInboundTemplate unbinds a template from an inbound.
func (m *Manager) RemoveInboundTemplate(inboundTag, name string) error {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	meta, err := m.Store.ReadMeta()
	if err != nil {
		return err
	}
	metaCand := jsonx.Clone(meta)
	dt := jsonx.EnsureMap(metaCand, "domainTemplates")
	var next []any
	for _, raw := range jsonx.Slice(dt, "bindings") {
		if b, ok := raw.(map[string]any); ok && jsonx.String(b, "inbound") == inboundTag && jsonx.String(b, "template") == name {
			continue
		}
		next = append(next, raw)
	}
	dt["bindings"] = next
	cand := jsonx.Clone(cfg)
	if err := m.rebuildInboundTemplateConfig(cand, inboundTag, metaCand); err != nil {
		return err
	}
	if err := m.Store.CommitCandidateWithMetadata(cand, metaCand); err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("已从入站 %s 移除模板 %s。", inboundTag, name))
	return nil
}

// UpdateInboundTemplateOutbound changes the target outbound of an inbound template binding.
func (m *Manager) UpdateInboundTemplateOutbound(inboundTag, name, outboundRef, localIP string) error {
	return m.ApplyInboundTemplate(inboundTag, name, outboundRef, localIP)
}

// ApplyUserTemplate binds a template to a specific user on an inbound.
func (m *Manager) ApplyUserTemplate(inboundTag, label, name, outboundRef, localIP string) error {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	identity, err := m.UserIdentity(cfg, inboundTag, label)
	if err != nil {
		return err
	}
	if !m.TemplateExists(name) {
		return fmt.Errorf("找不到模板：%s", name)
	}
	if localIP == "" && !m.Exists(outboundRef) && outboundRef != "direct" {
		return fmt.Errorf("找不到出站：%s", outboundRef)
	}
	if err := m.UserRulesSafe(cfg, inboundTag); err != nil {
		return err
	}
	meta, err := m.Store.ReadMeta()
	if err != nil {
		return err
	}
	metaCand := m.Store.ResolveUserTemplateBindings(cfg, meta)
	dt := jsonx.EnsureMap(metaCand, "domainTemplates")
	var next []any
	for _, raw := range jsonx.Slice(dt, "userBindings") {
		if b, ok := raw.(map[string]any); ok && jsonx.String(b, "inbound") == inboundTag && jsonx.String(b, "user") == identity && jsonx.String(b, "template") == name {
			continue
		}
		next = append(next, raw)
	}
	next = append(next, map[string]any{"inbound": inboundTag, "user": identity, "template": name, "outbound": outboundRef})
	dt["userBindings"] = next
	cand := jsonx.Clone(cfg)
	if err := m.rebuildUserTemplateConfig(cand, metaCand); err != nil {
		return err
	}
	if err := m.StageLocalOutbound(cand, localIP); err != nil {
		return err
	}
	if err := m.Store.CommitCandidateWithMetadata(cand, metaCand); err != nil {
		return err
	}
	disp := localIP
	if disp == "" {
		disp = DisplayName(cand, outboundRef)
	}
	m.Term.Info(fmt.Sprintf("已为用户 %s 应用模板 %s，出站为 %s。", label, name, disp))
	return nil
}

// RemoveUserTemplate unbinds a template from a user.
func (m *Manager) RemoveUserTemplate(inboundTag, label, name string) error {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	identity, err := m.UserIdentity(cfg, inboundTag, label)
	if err != nil {
		return err
	}
	if err := m.UserRulesSafe(cfg, inboundTag); err != nil {
		return err
	}
	meta, err := m.Store.ReadMeta()
	if err != nil {
		return err
	}
	metaCand := m.Store.ResolveUserTemplateBindings(cfg, meta)
	dt := jsonx.EnsureMap(metaCand, "domainTemplates")
	var next []any
	for _, raw := range jsonx.Slice(dt, "userBindings") {
		if b, ok := raw.(map[string]any); ok && jsonx.String(b, "inbound") == inboundTag && jsonx.String(b, "user") == identity && jsonx.String(b, "template") == name {
			continue
		}
		next = append(next, raw)
	}
	dt["userBindings"] = next
	cand := jsonx.Clone(cfg)
	if err := m.rebuildUserTemplateConfig(cand, metaCand); err != nil {
		return err
	}
	if err := m.Store.CommitCandidateWithMetadata(cand, metaCand); err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("已移除用户 %s 的模板 %s。", label, name))
	return nil
}

func (m *Manager) rebuildAllTemplateBindings(cfg, meta map[string]any) error {
	touched := map[string]bool{}
	for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
		if r, ok := raw.(map[string]any); ok && strings.HasPrefix(jsonx.String(r, "ruleTag"), "xrayctl-domain:") && jsonx.String(r, "template") != "" {
			if inbs := jsonx.StringSlice(r, "inboundTag"); len(inbs) > 0 {
				touched[inbs[0]] = true
			}
		}
	}
	for _, raw := range jsonx.Slice(jsonx.Map(meta, "domainTemplates"), "bindings") {
		if b, ok := raw.(map[string]any); ok {
			touched[jsonx.String(b, "inbound")] = true
		}
	}
	for inbTag := range touched {
		if inbTag != "" {
			if err := m.rebuildInboundTemplateConfig(cfg, inbTag, meta); err != nil {
				return err
			}
		}
	}
	return m.rebuildUserTemplateConfig(cfg, meta)
}

func (m *Manager) rebuildInboundTemplateConfig(cfg map[string]any, inboundTag string, meta map[string]any) error {
	dt := jsonx.Map(meta, "domainTemplates")
	tplByName := map[string]map[string]any{}
	for _, raw := range jsonx.Slice(dt, "templates") {
		if t, ok := raw.(map[string]any); ok {
			tplByName[jsonx.String(t, "name")] = t
		}
	}
	type desiredEntry struct {
		key, match, domain, template, outbound string
	}
	desired := map[string]desiredEntry{}
	var order []string
	for _, raw := range jsonx.Slice(dt, "bindings") {
		b, ok := raw.(map[string]any)
		if !ok || jsonx.String(b, "inbound") != inboundTag {
			continue
		}
		tpl := tplByName[jsonx.String(b, "template")]
		if tpl == nil {
			continue
		}
		for _, d := range jsonx.StringSlice(tpl, "exact") {
			k := "full:" + d
			if _, ok := desired[k]; !ok {
				order = append(order, k)
			}
			desired[k] = desiredEntry{key: k, match: "exact", domain: d, template: jsonx.String(b, "template"), outbound: jsonx.String(b, "outbound")}
		}
		for _, d := range jsonx.StringSlice(tpl, "suffix") {
			k := "domain:" + d
			if _, ok := desired[k]; !ok {
				order = append(order, k)
			}
			desired[k] = desiredEntry{key: k, match: "suffix", domain: d, template: jsonx.String(b, "template"), outbound: jsonx.String(b, "outbound")}
		}
	}

	routing := jsonx.EnsureMap(cfg, "routing")
	present := map[string]bool{}
	var kept []any
	for _, raw := range jsonx.Slice(routing, "rules") {
		r, ok := raw.(map[string]any)
		if !ok {
			kept = append(kept, raw)
			continue
		}
		inbTags := jsonx.StringSlice(r, "inboundTag")
		singleThis := len(inbTags) == 1 && inbTags[0] == inboundTag
		isDom := singleThis && strings.HasPrefix(jsonx.String(r, "ruleTag"), "xrayctl-domain:")
		k := firstDomain(r)
		if isDom && jsonx.String(r, "template") != "" {
			if d, exists := desired[k]; exists {
				r["outboundTag"] = d.outbound
				r["template"] = d.template
				present[k] = true
				kept = append(kept, r)
			}
			continue
		}
		if isDom {
			present[k] = true
		}
		kept = append(kept, raw)
	}
	routing["rules"] = kept
	for _, k := range order {
		if present[k] {
			continue
		}
		d := desired[k]
		rt := uniqueRuleTag(cfg, "xrayctl-domain:", 4)
		newRule := map[string]any{
			"type":        "field",
			"inboundTag":  []any{inboundTag},
			"domain":      []any{k},
			"outboundTag": d.outbound,
			"ruleTag":     rt,
			"template":    d.template,
		}
		insertDomainRule(cfg, inboundTag, d.match, d.domain, newRule)
	}
	return nil
}

func (m *Manager) rebuildUserTemplateConfig(cfg, meta map[string]any) error {
	resolved := m.Store.ResolveUserTemplateBindings(cfg, meta)
	dt := jsonx.Map(resolved, "domainTemplates")
	tplByName := map[string]map[string]any{}
	for _, raw := range jsonx.Slice(dt, "templates") {
		if t, ok := raw.(map[string]any); ok {
			tplByName[jsonx.String(t, "name")] = t
		}
	}
	touched := map[string]bool{}
	routing := jsonx.EnsureMap(cfg, "routing")
	var base []any
	for _, raw := range jsonx.Slice(routing, "rules") {
		r, ok := raw.(map[string]any)
		if ok && strings.HasPrefix(jsonx.String(r, "ruleTag"), "xrayctl-user-domain:") && jsonx.String(r, "template") != "" {
			if inbs := jsonx.StringSlice(r, "inboundTag"); len(inbs) > 0 {
				touched[inbs[0]] = true
			}
			continue
		}
		base = append(base, raw)
	}
	for _, raw := range jsonx.Slice(dt, "userBindings") {
		if b, ok := raw.(map[string]any); ok {
			if inb := jsonx.String(b, "inbound"); inb != "" {
				touched[inb] = true
			}
		}
	}
	for inbTag := range touched {
		if err := m.UserRulesSafe(cfg, inbTag); err != nil {
			return err
		}
	}
	type uDesired struct{ inbound, user, domain, template, outbound string }
	dedup := map[string]uDesired{}
	var order []string
	for _, raw := range jsonx.Slice(dt, "userBindings") {
		b, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		tpl := tplByName[jsonx.String(b, "template")]
		if tpl == nil {
			continue
		}
		inbTag := jsonx.String(b, "inbound")
		userID := jsonx.String(b, "user")
		tplName := jsonx.String(b, "template")
		outTag := jsonx.String(b, "outbound")
		for _, expr := range append(prefixAll("full:", jsonx.StringSlice(tpl, "exact")), prefixAll("domain:", jsonx.StringSlice(tpl, "suffix"))...) {
			kb, _ := json.Marshal([]string{inbTag, userID, expr})
			k := string(kb)
			if _, exists := dedup[k]; !exists {
				order = append(order, k)
			}
			dedup[k] = uDesired{inbound: inbTag, user: userID, domain: expr, template: tplName, outbound: outTag}
		}
	}
	rules := base
	for _, k := range order {
		d := dedup[k]
		directExists := false
		for _, raw := range base {
			if r, ok := raw.(map[string]any); ok && isUserRule(r, "xrayctl-user-domain:", d.inbound, d.user) && firstDomain(r) == d.domain {
				directExists = true
				break
			}
		}
		if directExists {
			continue
		}
		rawKey, _ := json.Marshal([]string{d.inbound, d.user, d.domain})
		rt := "xrayctl-user-domain:template:" + base64.StdEncoding.EncodeToString(rawKey)
		rules = append(rules, map[string]any{
			"type":        "field",
			"inboundTag":  []any{d.inbound},
			"user":        []any{d.user},
			"domain":      []any{d.domain},
			"outboundTag": d.outbound,
			"ruleTag":     rt,
			"template":    d.template,
		})
	}
	routing["rules"] = rules
	for inbTag := range touched {
		RebuildUserRules(cfg, inbTag)
	}
	return nil
}

func prefixAll(prefix string, items []string) []string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = prefix + s
	}
	return out
}

// InboundTemplateBindings returns bindings for an inbound tag.
func (m *Manager) InboundTemplateBindings(inboundTag string) [][2]string {
	meta, err := m.Store.ReadMeta()
	if err != nil {
		return nil
	}
	var out [][2]string
	for _, raw := range jsonx.Slice(jsonx.Map(meta, "domainTemplates"), "bindings") {
		if b, ok := raw.(map[string]any); ok && jsonx.String(b, "inbound") == inboundTag {
			out = append(out, [2]string{jsonx.String(b, "template"), jsonx.String(b, "outbound")})
		}
	}
	return out
}

// UserTemplateBindings returns resolved bindings for a user on an inbound tag.
func (m *Manager) UserTemplateBindings(inboundTag, identity string) [][2]string {
	cfg, _ := m.Store.ReadConfig()
	meta, err := m.Store.ReadMeta()
	if err != nil {
		return nil
	}
	resolved := m.Store.ResolveUserTemplateBindings(cfg, meta)
	var out [][2]string
	for _, raw := range jsonx.Slice(jsonx.Map(resolved, "domainTemplates"), "userBindings") {
		if b, ok := raw.(map[string]any); ok && jsonx.String(b, "inbound") == inboundTag && jsonx.String(b, "user") == identity {
			out = append(out, [2]string{jsonx.String(b, "template"), jsonx.String(b, "outbound")})
		}
	}
	return out
}
