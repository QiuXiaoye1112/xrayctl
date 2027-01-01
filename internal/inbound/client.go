package inbound

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

func (m *Manager) userModel(inb map[string]any) protocol.UserModel {
	return m.Protocols.BaseUserModel(jsonx.String(inb, "protocol"))
}

// ListClients displays all users/accounts on tag using the UserModel abstraction.
func (m *Manager) ListClients(tag string) error {
	return m.listClients(tag, true)
}

// ListClientsBody displays users/accounts without printing a duplicate Heading.
func (m *Manager) ListClientsBody(tag string) error {
	return m.listClients(tag, false)
}

func (m *Manager) listClients(tag string, withHeading bool) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	var err error
	if tag == "" {
		tag, err = m.SelectInbound(FilterSupported)
		if err != nil {
			return err
		}
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return fmt.Errorf("找不到入站：%s", tag)
	}
	if err := m.RequireSupported(tag); err != nil {
		return err
	}
	protoID := jsonx.String(inb, "protocol")
	p, ok := m.Protocols.Get(protoID)
	if !ok {
		return fmt.Errorf("%s 不支持独立多用户管理。", protoID)
	}
	caps := p.Capabilities()
	if withHeading {
		m.Term.Heading(tag + " 的用户")
	}
	settings := jsonx.Map(inb, "settings")
	model := caps.UserModel
	var rows []struct{ label, cred string }
	if model == protocol.UserModelAccounts {
		raw := jsonx.Slice(settings, "accounts")
		if len(raw) == 0 {
			raw = jsonx.Slice(settings, "users")
		}
		for _, item := range raw {
			if a, ok := item.(map[string]any); ok {
				rows = append(rows, struct{ label, cred string }{
					label: jsonx.String(a, "user"),
					cred:  jsonx.StringOr(a, "pass", "-"),
				})
			}
		}
	} else {
		for _, item := range m.Protocols.ClientList(inb) {
			if c, ok := item.(map[string]any); ok {
				rows = append(rows, struct{ label, cred string }{
					label: jsonx.StringOr(c, "xrayctlLabel", jsonx.StringOr(c, "email", "-")),
					cred:  jsonx.String(c, caps.CredentialField),
				})
			}
		}
	}
	if len(rows) == 0 {
		_, _ = fmt.Fprintln(m.Term.Out, "  "+m.Term.Badge("muted", "暂无用户"))
		return nil
	}
	credLabel := caps.CredentialLabel
	if credLabel == "" {
		credLabel = "密码"
	}
	_, _ = fmt.Fprintf(m.Term.Out, "  %s  %s  凭据 (%s)\n",
		ui.PadRight("序号", 5), ui.PadRight("用户", 16), credLabel)
	for i, r := range rows {
		_, _ = fmt.Fprintf(m.Term.Out, "  %s  %s  %s\n",
			ui.PadRight(strconv.Itoa(i+1), 5), ui.ClipCell(r.label, 16), r.cred)
	}
	return nil
}

// SelectClient prompts selection of a client/account label on tag.
func (m *Manager) SelectClient(tag string) (string, error) {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return "", err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return "", fmt.Errorf("找不到入站：%s", tag)
	}
	var labels []string
	settings := jsonx.Map(inb, "settings")
	if m.userModel(inb) == protocol.UserModelAccounts {
		raw := jsonx.Slice(settings, "accounts")
		if len(raw) == 0 {
			raw = jsonx.Slice(settings, "users")
		}
		for _, item := range raw {
			if a, ok := item.(map[string]any); ok {
				if u := jsonx.String(a, "user"); u != "" {
					labels = append(labels, u)
				}
			}
		}
	} else {
		for _, item := range m.Protocols.ClientList(inb) {
			if c, ok := item.(map[string]any); ok {
				if lbl := jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email")); lbl != "" {
					labels = append(labels, lbl)
				}
			}
		}
	}
	if len(labels) == 0 {
		return "", errors.New("该入站没有可选用户。")
	}
	if len(labels) == 1 {
		return labels[0], nil
	}
	choice, err := m.Term.Choose("选择用户", labels...)
	if err != nil {
		return "", err
	}
	return labels[choice-1], nil
}

// ClientLabelExists checks whether label already exists on tag.
func (m *Manager) ClientLabelExists(tag, label string) bool {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return false
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return false
	}
	settings := jsonx.Map(inb, "settings")
	if m.userModel(inb) == protocol.UserModelAccounts {
		raw := jsonx.Slice(settings, "accounts")
		if len(raw) == 0 {
			raw = jsonx.Slice(settings, "users")
		}
		for _, item := range raw {
			if a, ok := item.(map[string]any); ok && jsonx.String(a, "user") == label {
				return true
			}
		}
		return false
	}
	for _, item := range m.Protocols.ClientList(inb) {
		if c, ok := item.(map[string]any); ok && jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email")) == label {
			return true
		}
	}
	return false
}

// ClientAccountIdentityExistsGlobally checks global uniqueness for account-model usernames
// when the Xray core does not isolate counters per inbound.
func (m *Manager) ClientAccountIdentityExistsGlobally(label, exceptTag, exceptLabel string) bool {
	if m.ScopedAccounts != nil && m.ScopedAccounts() {
		return false
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return false
	}
	for _, rawInb := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := rawInb.(map[string]any)
		if !ok || m.userModel(inb) != protocol.UserModelAccounts {
			continue
		}
		tag := jsonx.String(inb, "tag")
		settings := jsonx.Map(inb, "settings")
		raw := jsonx.Slice(settings, "accounts")
		if len(raw) == 0 {
			raw = jsonx.Slice(settings, "users")
		}
		for _, item := range raw {
			if a, ok := item.(map[string]any); ok {
				u := jsonx.String(a, "user")
				if u == label && (tag != exceptTag || u != exceptLabel) {
					return true
				}
			}
		}
	}
	return false
}

// PromptClientLabel prompts a valid unique client label for tag.
func (m *Manager) PromptClientLabel(tag, prompt, def, current, protoID string) (string, error) {
	if protoID == "" {
		if cfg, err := m.Store.ReadConfig(); err == nil {
			if _, inb := jsonx.FindInbound(cfg, tag); inb != nil {
				protoID = jsonx.String(inb, "protocol")
			}
		}
	}
	isAccount := m.Protocols.BaseUserModel(protoID) == protocol.UserModelAccounts
	for {
		val, err := m.Term.Field("user").PromptValidated(prompt, def, validate.EmailLabel, "用户名称无效，请重新输入。")
		if err != nil {
			return "", err
		}
		if val != current {
			if m.ClientLabelExists(tag, val) {
				if isAccount {
					m.Term.Warn("此用户名已存在")
				} else {
					m.Term.Warn("用户名称已存在，请重新输入。")
				}
				continue
			}
			if isAccount && m.ClientAccountIdentityExistsGlobally(val, tag, current) {
				m.Term.Warn("此用户名已存在")
				continue
			}
		}
		return val, nil
	}
}

// AddClient adds a user/account to tag via the protocol's BuildClient hook.
func (m *Manager) AddClient(tag string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	var err error
	if tag == "" {
		tag, err = m.SelectInbound(FilterSupported)
		if err != nil {
			return err
		}
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return fmt.Errorf("找不到入站：%s", tag)
	}
	if err := m.RequireSupported(tag); err != nil {
		return err
	}
	protoID := jsonx.String(inb, "protocol")
	p, ok := m.Protocols.Get(protoID)
	if !ok {
		return fmt.Errorf("%s 不支持多用户。", protoID)
	}
	caps := p.Capabilities()
	labelPrompt := caps.ClientLabelPrompt
	if labelPrompt == "" {
		labelPrompt = "用户名称/邮箱"
	}
	label, err := m.PromptClientLabel(tag, labelPrompt, "user-"+protocol.RandomHex(2), "", protoID)
	if err != nil {
		return err
	}
	userObj, err := p.BuildClient(&protocol.ClientContext{
		Term:           m.Term,
		Tag:            tag,
		Label:          label,
		Inbound:        inb,
		GenerateUUID:   func() (string, error) { return protocol.GenerateUUID(m.Paths.XrayBin), nil },
		RandomPassword: randomPassword,
	})
	if err != nil {
		return err
	}
	candidate := jsonx.Clone(cfg)
	_, cinb := jsonx.FindInbound(candidate, tag)
	settings := jsonx.EnsureMap(cinb, "settings")
	if caps.UserModel == protocol.UserModelAccounts {
		raw := jsonx.Slice(settings, "accounts")
		if len(raw) == 0 {
			raw = jsonx.Slice(settings, "users")
		}
		all := append(raw, userObj)
		settings["accounts"] = all
		settings["users"] = jsonx.Clone(all)
		if _, hasAuth := settings["auth"]; hasAuth {
			settings["auth"] = "password"
		}
	} else {
		settings[m.Protocols.ClientListKey(cinb)] = append(m.Protocols.ClientList(cinb), userObj)
	}
	candidate, err = m.Store.PrepareCandidateWithUserStats(candidate)
	if err != nil {
		return err
	}
	err = m.Store.Commit(candidate, nil)
	if err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("用户 %s 已添加。", label))
	if m.PrintLinks != nil {
		_ = m.PrintLinks(tag, label)
	}
	return nil
}

// DeleteClient removes a user/account and cleans up its limit/user-routing rules and traffic record.
func (m *Manager) DeleteClient(tag, label string, assumeYes bool) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	var err error
	if tag == "" {
		tag, err = m.SelectInbound(FilterSupported)
		if err != nil {
			return err
		}
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return fmt.Errorf("找不到入站：%s", tag)
	}
	if err := m.RequireSupported(tag); err != nil {
		return err
	}
	if label == "" {
		label, err = m.SelectClient(tag)
		if err != nil {
			return err
		}
	}
	p, ok := m.Protocols.Get(jsonx.String(inb, "protocol"))
	if !ok {
		return errors.New("不支持此协议。")
	}
	if err := p.CanDeleteClient(inb, label); err != nil {
		return err
	}
	if !assumeYes {
		ok, err := m.Term.Confirm(fmt.Sprintf("从 %s 删除用户 %s？", tag, label), true)
		if err != nil {
			return err
		}
		if !ok {
			m.Term.Info("已取消。")
			return nil
		}
	}

	candidate := jsonx.Clone(cfg)
	_, cinb := jsonx.FindInbound(candidate, tag)
	settings := jsonx.EnsureMap(cinb, "settings")
	managedID := ""
	if p.Capabilities().UserModel == protocol.UserModelAccounts {
		managedID = label
		raw := jsonx.Slice(settings, "accounts")
		if len(raw) == 0 {
			raw = jsonx.Slice(settings, "users")
		}
		var kept []any
		found := false
		for _, item := range raw {
			if a, ok := item.(map[string]any); ok && jsonx.String(a, "user") == label {
				found = true
				continue
			}
			kept = append(kept, item)
		}
		if !found {
			return fmt.Errorf("找不到用户：%s", label)
		}
		if kept == nil {
			kept = []any{}
		}
		settings["accounts"] = kept
		settings["users"] = jsonx.Clone(kept)
	} else {
		var kept []any
		found := false
		for _, item := range m.Protocols.ClientList(cinb) {
			c, ok := item.(map[string]any)
			if !ok {
				kept = append(kept, item)
				continue
			}
			if jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email")) == label {
				found = true
				managedID = jsonx.String(c, "email")
				continue
			}
			kept = append(kept, item)
		}
		if !found {
			return fmt.Errorf("找不到用户：%s", label)
		}
		if kept == nil {
			kept = []any{}
		}
		settings[m.Protocols.ClientListKey(cinb)] = kept
	}
	removeUserFromRules(candidate, tag, managedID)
	candidate, err = m.Store.PrepareCandidateWithUserStats(candidate)
	if err != nil {
		return err
	}
	err = m.Store.Commit(candidate, &state.MetaMutator{
		Name: "user_template_identity",
		Tag:  tag,
		Args: []string{tag, managedID, "", jsonx.String(inb, "protocol")},
		Apply: func(meta map[string]any) error {
			updateUserTemplateIdentity(m.Store.ResolveUserTemplateBindings(cfg, meta), meta, tag, managedID, "")
			return nil
		},
	})
	if err != nil {
		return err
	}
	if managedID != "" && m.ForgetClientTraffic != nil {
		if err := m.ForgetClientTraffic(tag, managedID); err != nil {
			m.Term.Warn("用户已删除，但流量记录暂未清理。")
		}
	}
	m.Term.Info(fmt.Sprintf("已删除用户 %s。", label))
	return nil
}

// RotateClientCredential rotates a user's credential via Protocol.RotateCredential.
func (m *Manager) RotateClientCredential(tag, label string, assumeYes bool) error {
	if !m.Term.IsTTY && (tag == "" || label == "" || !assumeYes) {
		if tag == "" || label == "" {
			return errors.New("非交互模式必须指定入站和用户：xrayctl client rotate <入站> <用户> --yes")
		}
		return errors.New("非交互凭据轮换必须显式添加 --yes；未修改任何凭据。")
	}
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	var err error
	if tag == "" {
		tag, err = m.SelectInbound(FilterSupported)
		if err != nil {
			return err
		}
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return fmt.Errorf("找不到入站：%s", tag)
	}
	if err := m.RequireSupported(tag); err != nil {
		return err
	}
	if label == "" {
		label, err = m.SelectClient(tag)
		if err != nil {
			return err
		}
	}
	if !m.ClientLabelExists(tag, label) {
		return fmt.Errorf("找不到入站 %s 的用户 %s。", tag, label)
	}
	if !assumeYes {
		ok, err := m.Term.Confirm(fmt.Sprintf("更换 %s / %s 的凭据？旧凭据会立即失效，继续吗？", tag, label), true)
		if err != nil {
			return err
		}
		if !ok {
			m.Term.Info("已取消。")
			return nil
		}
	}
	p, ok := m.Protocols.Get(jsonx.String(inb, "protocol"))
	if !ok {
		return errors.New("不支持此协议。")
	}
	newVal, mutate, err := p.RotateCredential(&protocol.ClientContext{
		Term:           m.Term,
		Tag:            tag,
		Label:          label,
		Inbound:        inb,
		AssumeYes:      assumeYes,
		GenerateUUID:   func() (string, error) { return protocol.GenerateUUID(m.Paths.XrayBin), nil },
		RandomPassword: randomPassword,
	})
	if err != nil {
		return err
	}
	candidate := jsonx.Clone(cfg)
	_, cinb := jsonx.FindInbound(candidate, tag)
	mutate(cinb)
	candidate, err = m.Store.PrepareCandidateWithUserStats(candidate)
	if err != nil {
		return err
	}
	err = m.Store.Commit(candidate, nil)
	if err != nil {
		return err
	}
	m.Term.Info("新凭据：" + newVal)
	return nil
}

// RenameClient renames a user/account, updating routing rules, templates, and traffic state.
func (m *Manager) RenameClient(tag, oldLabel, newLabel string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	var err error
	if tag == "" {
		tag, err = m.SelectInbound(FilterSupported)
		if err != nil {
			return err
		}
	}
	if oldLabel == "" {
		oldLabel, err = m.SelectClient(tag)
		if err != nil {
			return err
		}
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return fmt.Errorf("找不到入站：%s", tag)
	}
	if err := m.RequireSupported(tag); err != nil {
		return err
	}
	protoID := jsonx.String(inb, "protocol")
	isAccount := m.Protocols.BaseUserModel(protoID) == protocol.UserModelAccounts
	if newLabel == "" {
		newLabel, err = m.PromptClientLabel(tag, fmt.Sprintf("新的用户名称/邮箱（当前 %s）", oldLabel), "", oldLabel, protoID)
		if err != nil {
			return err
		}
	} else {
		if !validate.EmailLabel(newLabel) {
			return errors.New("新用户名称无效。")
		}
		if newLabel != oldLabel {
			if m.ClientLabelExists(tag, newLabel) {
				return errors.New("用户名称已存在。")
			}
			if isAccount && m.ClientAccountIdentityExistsGlobally(newLabel, tag, oldLabel) {
				return errors.New("用户名必须在所有入站中唯一。")
			}
		}
	}

	scoped := m.ScopedAccounts != nil && m.ScopedAccounts()
	candidate := jsonx.Clone(cfg)
	_, cinb := jsonx.FindInbound(candidate, tag)
	settings := jsonx.EnsureMap(cinb, "settings")
	oldID, newID := oldLabel, newLabel
	if isAccount {
		raw := jsonx.Slice(settings, "accounts")
		if len(raw) == 0 {
			raw = jsonx.Slice(settings, "users")
		}
		found := false
		for _, item := range raw {
			if a, ok := item.(map[string]any); ok && jsonx.String(a, "user") == oldLabel {
				a["user"] = newLabel
				found = true
			}
		}
		if !found {
			return fmt.Errorf("找不到用户：%s", oldLabel)
		}
		settings["accounts"] = raw
		settings["users"] = jsonx.Clone(raw)
		renameUserInRules(candidate, tag, oldLabel, newLabel, true, scoped)
	} else {
		found := false
		for _, item := range m.Protocols.ClientList(cinb) {
			c, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email")) == oldLabel {
				found = true
				oldID = jsonx.String(c, "email")
				if _, hasLabel := c["xrayctlLabel"]; hasLabel && c["xrayctlLabel"] != nil {
					c["xrayctlLabel"] = newLabel
					newID = oldID
				} else {
					c["email"] = newLabel
					newID = newLabel
				}
				break
			}
		}
		if !found {
			return fmt.Errorf("找不到用户：%s", oldLabel)
		}
		if oldID != newID {
			renameUserInRules(candidate, tag, oldID, newID, false, false)
		}
	}

	if isAccount && m.TrafficRenameLock != nil && m.TrafficRenameCheck != nil {
		lock, err := m.TrafficRenameLock()
		if err != nil {
			return err
		}
		m.Store.TrafficLockHeld = true
		defer func() {
			m.Store.TrafficLockHeld = false
			lock.Release()
		}()
		if err := m.TrafficRenameCheck(tag, oldLabel, newLabel, scoped); err != nil {
			return err
		}
	}

	candidate, err = m.Store.PrepareCandidateWithUserStats(candidate)
	if err != nil {
		return err
	}
	err = m.Store.Commit(candidate, &state.MetaMutator{
		Name: "user_template_identity",
		Tag:  tag,
		Args: []string{tag, oldID, newID, protoID},
		Apply: func(meta map[string]any) error {
			updateUserTemplateIdentity(m.Store.ResolveUserTemplateBindings(cfg, meta), meta, tag, oldID, newID)
			return nil
		},
	})
	if err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("用户已重命名：%s -> %s", oldLabel, newLabel))
	return nil
}

func removeUserFromRules(cfg map[string]any, inboundTag, userID string) {
	if userID == "" {
		return
	}
	routing := jsonx.Map(cfg, "routing")
	rules := jsonx.Slice(routing, "rules")
	if len(rules) == 0 {
		return
	}
	var kept []any
	for _, raw := range rules {
		r, ok := raw.(map[string]any)
		if !ok {
			kept = append(kept, raw)
			continue
		}
		rt := jsonx.String(r, "ruleTag")
		if isUserRule(r, "xrayctl-user-limit:", inboundTag, userID) {
			continue
		}
		if isUserRule(r, "xrayctl-user-outbound:", inboundTag, userID) || isUserRule(r, "xrayctl-user-domain:", inboundTag, userID) {
			if replaceUserTerm(r, userID, "") {
				kept = append(kept, r)
			}
			continue
		}
		_ = rt
		kept = append(kept, r)
	}
	routing["rules"] = kept
}

func renameUserInRules(cfg map[string]any, inboundTag, oldID, newID string, isAccount, scoped bool) {
	routing := jsonx.Map(cfg, "routing")
	rules := jsonx.Slice(routing, "rules")
	for _, raw := range rules {
		r, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if isAccount && isUserRule(r, "xrayctl-user-limit:", inboundTag, oldID) {
			if scoped {
				r["ruleTag"] = "xrayctl-user-limit:xctl:" + base64.StdEncoding.EncodeToString([]byte(inboundTag)) + ":" + base64.StdEncoding.EncodeToString([]byte(newID))
			} else {
				r["ruleTag"] = "xrayctl-user-limit:" + newID
			}
			r["user"] = []any{newID}
			continue
		}
		if isUserRule(r, "xrayctl-user-outbound:", inboundTag, oldID) || isUserRule(r, "xrayctl-user-domain:", inboundTag, oldID) {
			replaceUserTerm(r, oldID, newID)
		}
	}
}

func isUserRule(r map[string]any, prefix, inboundTag, userID string) bool {
	if !strings.HasPrefix(jsonx.String(r, "ruleTag"), prefix) {
		return false
	}
	inbTags := jsonx.StringSlice(r, "inboundTag")
	if len(inbTags) != 1 || inbTags[0] != inboundTag {
		return false
	}
	for _, u := range jsonx.StringSlice(r, "user") {
		if u == userID {
			return true
		}
	}
	return false
}

func replaceUserTerm(r map[string]any, oldID, newID string) bool {
	seen := map[string]bool{}
	var out []any
	for _, u := range jsonx.StringSlice(r, "user") {
		val := u
		if u == oldID {
			if newID == "" {
				continue
			}
			val = newID
		}
		if !seen[val] {
			seen[val] = true
			out = append(out, val)
		}
	}
	if len(out) == 0 {
		return false
	}
	r["user"] = out
	return true
}

func updateUserTemplateIdentity(resolved, target map[string]any, inboundTag, oldID, newID string) {
	dt := jsonx.EnsureMap(resolved, "domainTemplates")
	var kept []any
	for _, raw := range jsonx.Slice(dt, "userBindings") {
		b, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if jsonx.String(b, "inbound") == inboundTag && jsonx.String(b, "user") == oldID {
			if newID == "" {
				continue
			}
			b["user"] = newID
		}
		kept = append(kept, b)
	}
	if kept == nil {
		kept = []any{}
	}
	dt["userBindings"] = kept
	target["domainTemplates"] = dt
}
