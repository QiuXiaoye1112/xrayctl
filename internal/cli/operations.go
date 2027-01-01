package cli

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

// extra runs under the same management lock as the original subcommands.
func (a *App) extra(cmd string, args []string) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	t := a.Term
	p := args[1:]
	key := cmd + " " + args[0]
	bad := fmt.Errorf("参数不完整或冲突，查看 xrayctl %s --help", key)
	if t.Batch != nil && t.Batch.JSON {
		switch key {
		case "inbound list", "outbound list", "client list":
			filter := ""
			if key == "client list" && len(p) == 1 {
				filter = p[0]
			} else if len(p) > 0 {
				return true, bad
			}
			return true, a.inventory(key, filter)
		case "traffic user":
			if len(p) > 0 && p[0] == "show" {
				filter := ""
				if len(p) == 2 {
					filter = p[1]
				} else if len(p) > 2 {
					return true, bad
				}
				rows, err := a.Traffic.UsageSnapshot(filter)
				if err != nil {
					return true, err
				}
				return true, json.NewEncoder(t.Out).Encode(rows)
			}
		}
	}
	switch key {
	case "outbound show":
		if len(p) != 1 || p[0] == "" {
			return true, bad
		}
		return true, a.Outbound.ShowDetails(p[0])
	case "outbound local":
		if len(p) < 1 || len(p) > 2 {
			return true, bad
		}
		fb := ""
		if len(p) == 2 {
			fb = p[1]
		}
		return true, a.Outbound.AddLocal(p[0], fb)
	case "traffic default-reset":
		if len(p) != 2 || p[0] == "" || p[1] == "" {
			return true, bad
		}
		return true, a.Traffic.SetDefaultPeriod(p[0], p[1])
	case "traffic user":
		if len(p) == 0 || p[0] != "usage" {
			return false, nil
		}
		if len(p) != 5 || p[4] != "--yes" || p[1] == "" || p[2] == "" {
			return true, errors.New("用法：traffic user usage <入站> <用户> <已用GB> --yes")
		}
		return true, a.Traffic.SetUsage(p[1], p[2], p[3])
	case "bbr status", "bbr enable", "bbr disable":
		if len(p) != 0 {
			return true, bad
		}
		if args[0] == "status" {
			fmt.Fprintln(t.Out, a.Service.BBRStateSummary())
			return true, nil
		}
		return true, a.Service.SetBBR(args[0] == "enable")
	case "cert cloudflare":
		if len(p) == 0 {
			return false, nil
		}
		if t.Batch == nil {
			t.Batch = &ui.Batch{}
		}
		switch p[0] {
		case "status":
			if len(p) == 1 {
				return true, json.NewEncoder(t.Out).Encode(map[string]any{"configured": a.Cert.LoadCloudflareCredentials(), "certificates": a.Cert.CloudflareDependentCerts()})
			}
		case "set":
			if len(p) == 2 && t.Has("key") {
				return true, a.Cert.SaveCloudflareCredentials()
			}
		case "delete":
			if len(p) == 1 && t.Batch.Yes {
				return true, a.Cert.DeleteCloudflareCredentials()
			}
		}
		return true, bad
	case "inbound website":
		if len(p) != 2 {
			return true, bad
		}
		cfg, err := a.Store.ReadConfig()
		if err != nil {
			return true, err
		}
		_, in := jsonx.FindInbound(cfg, p[0])
		proto, ok := a.Protocols.Get(jsonx.String(in, "protocol"))
		site, supported := proto.(interface {
			Website(map[string]any) string
			SetWebsite(map[string]any, string) (bool, error)
		})
		if !ok || !supported {
			return true, errors.New("入站不存在或不支持网站设置")
		}
		if p[1] == "show" {
			fmt.Fprintln(t.Out, site.Website(in))
			return true, nil
		}
		changed, e := site.SetWebsite(in, p[1])
		if e != nil || !changed {
			return true, e
		}
		return true, a.Store.Commit(cfg, nil)
	case "inbound cert":
		if len(p) < 1 || t.Batch == nil {
			return true, bad
		}
		c, k, s, err := a.Cert.PromptTLSCertificate()
		if err != nil {
			return true, err
		}
		return true, a.Cert.UpdateTLSInboundCertificate(p[0], c, k, s)
	case "inbound modify":
		if t.Batch == nil {
			return false, nil
		}
		mode := "basic"
		if !t.Has("address") {
			mode = "port"
		} else if !t.Has("port") {
			mode = "address"
		}
		return true, a.Inbound.ModifyClientAddress(p[0], mode)
	case "inbound hopping":
		if len(p) != 2 {
			return true, bad
		}
		if p[1] == "off" {
			t.Batch.Values["off"] = "true"
		} else {
			t.Batch.Values["range"] = p[1]
		}
		return true, a.Hy2.ConfigureHopping(p[0], true)
	case "inbound bandwidth":
		if len(p) != 3 {
			return true, bad
		}
		t.Batch.Values["up"] = p[1]
		t.Batch.Values["down"] = p[2]
		return true, a.Hy2.ModifyBandwidth(p[0])
	case "outbound modify":
		if len(p) != 1 || t.Batch == nil {
			return true, bad
		}
		addr, _ := t.Answer("address", "")
		port, _ := t.Answer("port", "")
		user, _ := t.Answer("user", "")
		password, _ := t.Answer("password", "")
		clear, _ := t.Answer("no-auth", "")
		return true, a.Outbound.ModifyProxy(p[0], addr, port, user, password, clear != "")
	case "outbound template":
		if len(p) == 0 {
			return true, bad
		}
		if t.Batch == nil {
			t.Batch = &ui.Batch{}
		}
		return true, a.template(p[0], p[1:])
	}
	if cmd == "bbr" {
		return true, bad
	}
	return false, nil
}

func (a *App) template(op string, p []string) error {
	m := a.Outbound
	n := len(p)
	switch op {
	case "list":
		if n == 0 {
			return json.NewEncoder(a.Term.Out).Encode(m.ListTemplates())
		}
	case "show":
		if n == 1 {
			meta, e := a.Store.ReadMeta()
			if e != nil {
				return e
			}
			for _, raw := range jsonx.Slice(jsonx.Map(meta, "domainTemplates"), "templates") {
				item, _ := raw.(map[string]any)
				if jsonx.String(item, "name") == p[0] {
					return json.NewEncoder(a.Term.Out).Encode(item)
				}
			}
			return fmt.Errorf("找不到模板：%s", p[0])
		}
	case "create":
		if n == 1 {
			return m.CreateTemplate(p[0])
		}
	case "delete":
		if n == 1 && a.Term.Batch.Yes {
			return m.DeleteTemplate(p[0])
		}
	case "add":
		if n == 3 {
			return m.AddTemplateDomains(p[0], p[1], p[2])
		}
	case "remove":
		if n == 3 {
			return m.DeleteTemplateDomains(p[0], p[1], p[2])
		}
	case "apply", "update":
		if n == 3 {
			if op == "update" {
				return m.UpdateInboundTemplateOutbound(p[0], p[1], p[2], "")
			}
			return m.ApplyInboundTemplate(p[0], p[1], p[2], "")
		}
	case "unbind":
		if n == 2 {
			return m.RemoveInboundTemplate(p[0], p[1])
		}
	case "user-apply":
		if n == 4 {
			return m.ApplyUserTemplate(p[0], p[1], p[2], p[3], "")
		}
	case "user-unbind":
		if n == 3 {
			return m.RemoveUserTemplate(p[0], p[1], p[2])
		}
	case "bindings":
		if n == 1 {
			return json.NewEncoder(a.Term.Out).Encode(m.InboundTemplateBindings(p[0]))
		}
		if n == 2 {
			cfg, e := a.Store.ReadConfig()
			if e != nil {
				return e
			}
			id, e := m.UserIdentity(cfg, p[0], p[1])
			if e != nil {
				return e
			}
			return json.NewEncoder(a.Term.Out).Encode(m.UserTemplateBindings(p[0], id))
		}
	}
	return errors.New("模板参数错误，查看 xrayctl outbound template --help")
}

// inventory returns machine-readable summaries without credentials.
func (a *App) inventory(kind, filter string) error {
	cfg, e := a.Store.ReadConfig()
	if e != nil {
		return e
	}
	rows := []any{}
	meta := a.Store.ReadMetaOrEmpty()
	if kind == "outbound list" {
		for _, raw := range jsonx.Slice(cfg, "outbounds") {
			o, _ := raw.(map[string]any)
			s := jsonx.Map(o, "settings")
			rows = append(rows, map[string]any{"tag": o["tag"], "protocol": o["protocol"], "address": s["address"], "port": s["port"], "sendThrough": o["sendThrough"]})
		}
	} else {
		for _, raw := range jsonx.Slice(cfg, "inbounds") {
			in, _ := raw.(map[string]any)
			tag := jsonx.String(in, "tag")
			if filter != "" && tag != filter {
				continue
			}
			if kind == "client list" {
				for _, u := range a.Protocols.ExtractUsers(in) {
					rows = append(rows, map[string]string{"tag": tag, "user": u.Label})
				}
			} else {
				s := a.Protocols.Summarize(in, meta, a.Ext.EffectiveSocket)
				rows = append(rows, map[string]any{"tag": tag, "protocol": s.RawProtocol, "address": s.Listen, "port": s.Port, "users": s.UserCount, "security": s.Security, "transport": s.Transport})
			}
		}
	}
	return json.NewEncoder(a.Term.Out).Encode(rows)
}
