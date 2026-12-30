package outbound

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/builtin"
	httpproto "github.com/QiuXiaoye1112/xrayctl/internal/protocol/http"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

func newTestOutboundMgr(t *testing.T) (*Manager, *state.Store) {
	t.Helper()
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "etc")
	paths := &config.Paths{
		ConfigDir: cfgDir, ConfigFile: filepath.Join(cfgDir, "config.json"),
		MetaFile: filepath.Join(cfgDir, "xrayctl.meta.json"), LockFile: filepath.Join(dir, "lock"),
		LogDir: filepath.Join(dir, "log"), TmpDir: dir, XrayBin: filepath.Join(dir, "no-xray"),
		ServiceName: "xray", PlatformOverride: "systemd", Testing: true,
	}
	var out bytes.Buffer
	term := &ui.Terminal{In: strings.NewReader("n\ny\n"), Out: &out, Err: &out, NoColor: true}
	plat := platform.New(paths, nil)
	store := state.New(paths, plat, term, builtin.NewRegistry(), extension.NewRegistry())
	if err := store.EnsureConfig(); err != nil {
		t.Fatal(err)
	}
	return New(store, term, store.Protocols), store
}

func TestFreedomPrefer6AndRouting(t *testing.T) {
	mgr, store := newTestOutboundMgr(t)
	if got := FreedomTagForIP("1.2.3.4"); got != "local-1-2-3-4" {
		t.Fatalf("FreedomTagForIP = %q", got)
	}
	cfg, _ := store.ReadConfig()
	ht, _ := httpproto.BuildHTTP("ht1", "0.0.0.0", 8080, "alice", "pw")
	cfg["inbounds"] = []any{ht}
	if err := mgr.StageLocalOutbound(cfg, "1.2.3.4"); err != nil {
		t.Fatalf("StageLocalOutbound: %v", err)
	}
	if err := StagePrefer6Outbound(cfg, "2001:db8::1", "1.2.3.4"); err != nil {
		t.Fatalf("StagePrefer6Outbound: %v", err)
	}
	if err := SyncPrefer6(cfg); err != nil {
		t.Fatalf("SyncPrefer6: %v", err)
	}
	if err := store.WriteConfigAtomic(cfg); err != nil {
		t.Fatal(err)
	}

	// Inbound default, public domain rules (exact vs suffix ordering), user rules, and template lifecycle.
	if err := mgr.AssignOutbound("ht1", "direct"); err != nil {
		t.Fatalf("AssignOutbound: %v", err)
	}
	if err := mgr.AddDomainRule("ht1", "suffix", "example.com", "direct", false); err != nil {
		t.Fatalf("AddDomainRule suffix: %v", err)
	}
	if err := mgr.AddDomainRule("ht1", "exact", "api.example.com", "local-1-2-3-4", false); err != nil {
		t.Fatalf("AddDomainRule exact: %v", err)
	}
	// Exact rule must appear before suffix rule.
	after, _ := store.ReadConfig()
	exactIdx, suffixIdx := -1, -1
	for i, raw := range jsonx.Slice(jsonx.Map(after, "routing"), "rules") {
		r, _ := raw.(map[string]any)
		for _, d := range jsonx.StringSlice(r, "domain") {
			if d == "full:api.example.com" {
				exactIdx = i
			}
			if d == "domain:example.com" {
				suffixIdx = i
			}
		}
	}
	if exactIdx < 0 || suffixIdx < 0 || exactIdx > suffixIdx {
		t.Fatalf("expected exact (%d) before suffix (%d)", exactIdx, suffixIdx)
	}

	// Referenced outbound warns and stays intact when confirmation is declined.
	if err := mgr.Delete("local-1-2-3-4"); err != nil {
		t.Fatalf("Delete declined: %v", err)
	}
	if !mgr.Exists("local-1-2-3-4") {
		t.Fatal("expected referenced outbound local-1-2-3-4 to remain after declining delete")
	}

	// User default & domain rules & template CRUD.
	if err := mgr.UserDefaultSet("ht1", "alice", "direct"); err != nil {
		t.Fatalf("UserDefaultSet: %v", err)
	}
	if err := mgr.UserDomainAdd("ht1", "alice", "suffix", "openai.com", "direct", ""); err != nil {
		t.Fatalf("UserDomainAdd: %v", err)
	}
	if err := mgr.CreateTemplate("stream"); err != nil {
		t.Fatalf("CreateTemplate: %v", err)
	}
	if err := mgr.AddTemplateDomains("stream", "suffix", "netflix.com"); err != nil {
		t.Fatalf("AddTemplateDomains: %v", err)
	}
	if err := mgr.ApplyInboundTemplate("ht1", "stream", "direct", ""); err != nil {
		t.Fatalf("ApplyInboundTemplate: %v", err)
	}
	if err := mgr.ApplyUserTemplate("ht1", "alice", "stream", "direct", ""); err != nil {
		t.Fatalf("ApplyUserTemplate: %v", err)
	}
	if err := mgr.DeleteTemplate("stream"); err != nil {
		t.Fatalf("DeleteTemplate: %v", err)
	}

	// SyncPrefer6 also generates xrayctl-v6 rules for inbound default rules.
	wrapTag := Prefer6Tag("2001:db8::1", "1.2.3.4")
	if err := mgr.AssignOutbound("ht1", wrapTag); err != nil {
		t.Fatalf("AssignOutbound prefer6: %v", err)
	}
	cPrefer, _ := store.ReadConfig()
	if err := SyncPrefer6(cPrefer); err != nil {
		t.Fatalf("SyncPrefer6 default: %v", err)
	}
	hasV6Def := false
	for _, raw := range jsonx.Slice(jsonx.Map(cPrefer, "routing"), "rules") {
		if r, ok := raw.(map[string]any); ok && jsonx.String(r, "ruleTag") == "xrayctl-v6:xrayctl-outbound:ht1" {
			hasV6Def = true
		}
	}
	if !hasV6Def {
		t.Fatal("expected SyncPrefer6 to generate xrayctl-v6:xrayctl-outbound:ht1")
	}
	if err := mgr.AssignOutbound("ht1", "direct"); err != nil {
		t.Fatalf("AssignOutbound direct: %v", err)
	}
	cDirect, _ := store.ReadConfig()
	if err := SyncPrefer6(cDirect); err != nil {
		t.Fatalf("SyncPrefer6 after direct: %v", err)
	}
	for _, raw := range jsonx.Slice(jsonx.Map(cDirect, "routing"), "rules") {
		if r, ok := raw.(map[string]any); ok && jsonx.String(r, "ruleTag") == "xrayctl-v6:xrayctl-outbound:ht1" {
			t.Fatal("expected xrayctl-v6:xrayctl-outbound:ht1 to be removed when default switches back to direct")
		}
	}
}
