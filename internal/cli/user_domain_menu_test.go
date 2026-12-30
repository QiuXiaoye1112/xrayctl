package cli

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
)

func TestUserDomainMenu(t *testing.T) {
	a, out, errs := newTestApp(t)
	a.Paths.LogDir = t.TempDir()
	a.Store.SetupRuntimeAccess = nil
	a.Store.IsServiceActive = nil
	a.Store.RestartService = nil
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%v\n%s", err, errs.String())
		}
	}
	must(a.Store.WriteDefaultConfig())
	cfg, err := a.Store.ReadConfig()
	must(err)
	cfg["inbounds"] = []any{map[string]any{
		"tag": "sk1", "protocol": "socks", "listen": "127.0.0.1", "port": 10808,
		"settings": map[string]any{
			"auth": "password",
			"accounts": []any{
				map[string]any{"user": "alice", "pass": "pw"},
				map[string]any{"user": "bob", "pass": "pw2"},
			},
		},
	}}
	must(a.Store.WriteConfigAtomic(cfg))
	must(a.Outbound.CreateTemplate("Work"))
	must(a.Outbound.AddTemplateDomains("Work", "suffix", "from-template.example,cdn.example"))
	must(a.Outbound.ApplyUserTemplate("sk1", "alice", "Work", "direct", ""))
	must(a.Outbound.UserDomainAdd("sk1", "bob", "exact", "other.example", "direct", ""))
	must(a.Outbound.AddDomainRule("sk1", "exact", "public.example", "direct", false))
	a.Term.In = strings.NewReader("0\n0\n0\n4\ny\n0\n")
	check := func(want, avoid []string) {
		t.Helper()
		s := out.String()
		for _, word := range want {
			if !strings.Contains(s, word) {
				t.Errorf("missing %q:\n%s", word, s)
			}
		}
		for _, word := range append(avoid, "xrayctl-user-domain:", "other.example", "public.example", "5) 查看全部规则") {
			if strings.Contains(s, word) {
				t.Errorf("unexpected %q:\n%s", word, s)
			}
		}
		out.Reset()
	}
	out.Reset()
	a.UserOutboundDetailMenu("sk1", "alice")
	check([]string{"Work → direct", "暂无直接域名规则"}, []string{"from-template.example", "cdn.example"})
	must(a.Outbound.UserDomainAdd("sk1", "alice", "exact", "manual.example", "direct", ""))
	out.Reset()
	a.UserOutboundDetailMenu("sk1", "alice")
	check([]string{"精确域名", "manual.example", "Work → direct"}, []string{"from-template.example"})
	a.InboundOutboundDetailMenu("sk1")
	if strings.Count(out.String(), "1 条") != 3 {
		t.Errorf("expected public and both user counts:\n%s", out.String())
	}
	out.Reset()
	must(a.Outbound.UserDomainList("sk1", "alice"))
	check([]string{"manual.example", "from-template.example", "cdn.example", "模板：Work"}, nil)
	a.UserOutboundDetailMenu("sk1", "alice")
	cfg, err = a.Store.ReadConfig()
	must(err)
	var remaining []string
	for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
		r, _ := raw.(map[string]any)
		remaining = append(remaining, jsonx.StringSlice(r, "domain")...)
	}
	domains := strings.Join(remaining, ",")
	if strings.Contains(domains, "manual.example") || !strings.Contains(domains, "from-template.example") || !strings.Contains(domains, "other.example") || !strings.Contains(domains, "public.example") {
		t.Errorf("unexpected domains after delete: %s\n%s", domains, out.String())
	}
}

func TestBlockedLastDomainOutbound(t *testing.T) {
	a, out, errs := setupHy2HopApp(t, []map[string]any{{
		"tag": "sk1", "protocol": "socks", "listen": "127.0.0.1", "port": 10808,
		"settings": map[string]any{"auth": "password", "accounts": []any{map[string]any{"user": "alice", "pass": "pw"}}},
	}}, nil)
	cfg, err := a.Store.ReadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg["outbounds"] = append(jsonx.Slice(cfg, "outbounds"), map[string]any{"protocol": "socks", "tag": "proxy1"})
	if err := a.Store.WriteConfigAtomic(cfg); err != nil {
		t.Fatal(err)
	}
	// Discover the last index from the actual menu, including this host's IPs.
	var input bytes.Buffer
	a.Term.In = &input
	input.WriteString("1\nexample.org\n")
	a.userDomainAddMenu("sk1", "alice")
	menu := out.String()
	last := regexp.MustCompile(`([0-9]+)\) blocked\s+请选择:\s*$`).FindStringSubmatch(menu)
	if last == nil || strings.Count(menu, ") blocked") != 1 || !strings.Contains(menu, "2) proxy1") {
		t.Fatalf("unexpected domain menu:\n%s", menu)
	}
	input.WriteString("1\nexample.org\n" + last[1] + "\n2\npublic.example\n" + last[1] + "\n")
	a.userDomainAddMenu("sk1", "alice")
	if err := a.Outbound.AddDomainRule("sk1", "", "", "", true); err != nil {
		t.Fatal(err)
	}
	cfg, err = a.Store.ReadConfig()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
		r, _ := raw.(map[string]any)
		if jsonx.String(r, "outboundTag") == "blocked" {
			for _, domain := range jsonx.StringSlice(r, "domain") {
				found[domain] = true
			}
		}
	}
	if !found["domain:example.org"] || !found["full:public.example"] {
		t.Fatalf("blocked rules missing: %v\n%s\n%s", found, out.String(), errs.String())
	}

	if err := a.Outbound.CreateTemplate("Work"); err != nil {
		t.Fatal(err)
	}
	if err := a.Outbound.AddTemplateDomains("Work", "suffix", "cdn.example"); err != nil {
		t.Fatal(err)
	}
	id, err := a.Outbound.UserIdentity(cfg, "sk1", "alice")
	if err != nil {
		t.Fatal(err)
	}
	input.WriteString("1\n" + last[1] + "\n0\n")
	a.UserTemplateMenu("sk1", "alice", id)
	input.WriteString("1\n1\n3\n" + last[1] + "\n0\n")
	a.InboundTemplateManageMenu("sk1")
	for _, bindings := range [][][2]string{a.Outbound.UserTemplateBindings("sk1", id), a.Outbound.InboundTemplateBindings("sk1")} {
		if len(bindings) != 1 || bindings[0][1] != "blocked" {
			t.Fatalf("expected blocked template binding, got %v\n%s\n%s", bindings, out.String(), errs.String())
		}
	}
}
