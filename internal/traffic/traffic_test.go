package traffic

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/builtin"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/socks"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/vless"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

func newTestTrafficMgr(t *testing.T, now string) (*Manager, *state.Store) {
	t.Helper()
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "etc")
	paths := &config.Paths{
		ConfigDir: cfgDir, ConfigFile: filepath.Join(cfgDir, "config.json"),
		MetaFile: filepath.Join(cfgDir, "xrayctl.meta.json"), LockFile: filepath.Join(dir, "lock"),
		TrafficFile: filepath.Join(dir, "lib", "traffic.json"), TrafficLock: filepath.Join(dir, "traffic.lock"),
		LogDir: filepath.Join(dir, "log"), TmpDir: dir, XrayBin: filepath.Join(dir, "no-xray"),
		ServiceName: "xray", PlatformOverride: "systemd", Testing: true, TrafficNow: now,
	}
	var out bytes.Buffer
	term := &ui.Terminal{Out: &out, Err: &out, NoColor: true}
	plat := platform.New(paths, nil)
	store := state.New(paths, plat, term, builtin.NewRegistry(), extension.NewRegistry())
	if err := store.EnsureConfig(); err != nil {
		t.Fatal(err)
	}
	return New(paths, plat, store, term, store.Protocols), store
}

func TestCycleBoundariesAndLeapYears(t *testing.T) {
	next, err := NextCycleBoundary("2024-01-31 12:00:00", 31, "08:00:00")
	if err != nil || next != "2024-02-29 08:00:00" {
		t.Fatalf("leap year Feb clamp = (%q, %v), want 2024-02-29 08:00:00", next, err)
	}
	next, err = NextCycleBoundary("2025-01-31 12:00:00", 31, "08:00:00")
	if err != nil || next != "2025-02-28 08:00:00" {
		t.Fatalf("non-leap Feb clamp = (%q, %v), want 2025-02-28 08:00:00", next, err)
	}
	first, err := FirstCycleEnd("2026-03-15 10:00:00", 15, "09:00:00")
	if err != nil || first != "2026-04-15 09:00:00" {
		t.Fatalf("FirstCycleEnd past day = (%q, %v)", first, err)
	}
	if ps := PeriodStart("2026-03-15 10:00:00", 20, "00:00:00"); ps != "2026-02-20 00:00:00" {
		t.Fatalf("PeriodStart = %q, want 2026-02-20 00:00:00", ps)
	}
}

func TestParseStatsPayload(t *testing.T) {
	payload := []byte(`{"stat":[
		{"name":"user>>>alice>>>traffic>>>uplink","value":"100"},
		{"name":"user>>>alice>>>traffic>>>downlink","value":250}
	]}`)
	samples, err := ParseStatsPayload(payload)
	if err != nil {
		t.Fatalf("ParseStatsPayload: %v", err)
	}
	s := samples["alice"]
	if s.Uplink != 100 || s.Downlink != 250 || !s.HasUp || !s.HasDown {
		t.Fatalf("unexpected sample: %+v", s)
	}
}

func TestInventorySamplesMultiplierAndBuildLimitConfig(t *testing.T) {
	mgr, store := newTestTrafficMgr(t, "2026-05-10 12:00:00")
	vl := vless.BuildVLESS("vl1", "0.0.0.0", 443, "alice", map[string]any{"network": "raw", "security": "none"}, "123e4567-e89b-12d3-a456-426614174000")
	sk1, _ := socks.BuildSOCKS("sk1", "127.0.0.1", 1080, "shared", "p1")
	sk2, _ := socks.BuildSOCKS("sk2", "127.0.0.1", 1081, "shared", "p2")
	cfg, _ := store.ReadConfig()
	cfg["inbounds"] = []any{vl, sk1, sk2}
	prepped, err := mgr.PrepareIdentities(cfg)
	if err != nil {
		t.Fatalf("PrepareIdentities: %v", err)
	}
	if err := store.WriteConfigAtomic(prepped); err != nil {
		t.Fatal(err)
	}
	inv := mgr.Inventory(prepped)
	if len(inv) != 3 {
		t.Fatalf("Inventory len = %d, want 3", len(inv))
	}
	var vlID string
	var ambigCount int
	for _, it := range inv {
		if it.Tag == "vl1" {
			vlID = it.ID
		}
		if it.Label == "shared" && it.Ambiguous {
			ambigCount++
		}
	}
	if vlID == "" || ambigCount != 2 {
		t.Fatalf("unexpected inventory: vlID=%q ambig=%d inv=%+v", vlID, ambigCount, inv)
	}

	if err := mgr.InitFile(); err != nil {
		t.Fatalf("InitFile: %v", err)
	}
	// accountingMultiplier=2 => (100+150)*2 = 500 billed bytes.
	if err := mgr.UpdateSamples(map[string]Sample{
		vlID: {Uplink: 100, Downlink: 150, HasUp: true, HasDown: true},
	}, "epoch-1"); err != nil {
		t.Fatalf("UpdateSamples: %v", err)
	}
	doc, err := jsonx.ReadObject(mgr.Paths.TrafficFile)
	if err != nil {
		t.Fatal(err)
	}
	cycles := jsonx.MapAt(doc, "inbounds", "vl1", "users", vlID, "cycles")
	ps := PeriodStart("2026-05-10 12:00:00", 1, "00:00:00")
	if got, _ := jsonx.Int64(cycles, ps); got != 500 {
		t.Fatalf("billed cycle bytes = %d, want 500 (doc=%#v)", got, cycles)
	}

	// BuildLimitConfig inserts deny rule when over quota and removes when under.
	u := jsonx.MapAt(doc, "inbounds", "vl1", "users", vlID)
	u["limit"] = map[string]any{"enabled": true, "usedBytes": 600, "quotaBytes": 500}
	limited := BuildLimitConfig(prepped, doc, inv)
	rules := jsonx.Slice(jsonx.Map(limited, "routing"), "rules")
	if len(rules) != 3 || jsonx.String(rules[0].(map[string]any), "outboundTag") != "xrayctl-user-deny" {
		t.Fatalf("expected deny rule prepended before 2 default rules, got %#v", rules)
	}
	u["limit"] = map[string]any{"enabled": true, "usedBytes": 100, "quotaBytes": 500}
	unblocked := BuildLimitConfig(limited, doc, inv)
	for _, raw := range jsonx.Slice(jsonx.Map(unblocked, "routing"), "rules") {
		if jsonx.String(raw.(map[string]any), "outboundTag") == "xrayctl-user-deny" {
			t.Fatal("expected deny rule to be removed when under quota")
		}
	}

	// Regexp safety rejects backreference pattern in routing rule? PrepareIdentities rejects invalid email labels.
	if _, err := ParseQuotaBytes("1.5"); err != nil {
		t.Fatalf("ParseQuotaBytes(1.5): %v", err)
	}
	if _, err := ParseQuotaBytes("0"); err == nil {
		t.Fatal("expected ParseQuotaBytes(0) error")
	}
}

func TestSingleDigitResetClock(t *testing.T) {
	for _, clock := range []string{"9:00:00", "09:00:00"} {
		for _, tc := range []struct{ now, want string }{
			{"2026-03-15 08:59:59", "2026-03-15 09:00:00"},
			{"2026-03-15 09:00:00", "2026-04-15 09:00:00"},
			{"2026-03-15 10:30:00", "2026-04-15 09:00:00"},
		} {
			if got, err := FirstCycleEnd(tc.now, 15, clock); err != nil || got != tc.want {
				t.Fatalf("%s %s: %q %v", tc.now, clock, got, err)
			}
		}
	}
}

func TestLegacyResetClockPreservesUsage(t *testing.T) {
	m, _ := newTestTrafficMgr(t, "2026-03-15 10:31:00")
	if err := m.InitFile(); err != nil {
		t.Fatal(err)
	}
	doc := DefaultTrafficJSON()
	lim := map[string]any{"enabled": true, "usedBytes": 123, "anchorTime": "9:00:00", "anchorDay": 15, "cycleStart": "2026-03-15 10:30:00", "cycleEnd": "2026-03-15 9:00:00"}
	doc["inbounds"] = map[string]any{"hy2": map[string]any{"users": map[string]any{"alice": map[string]any{"limit": lim}}}}
	if err := m.WriteTrafficAtomic(doc); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		now, end string
		used     int64
	}{
		{"2026-03-15 10:31:00", "2026-04-15 09:00:00", 123},
		{"2026-04-15 09:00:00", "2026-05-15 09:00:00", 0},
	} {
		m.Paths.TrafficNow = tc.now
		if err := m.UpdateSamples(nil, "epoch"); err != nil {
			t.Fatal(err)
		}
		d, err := jsonx.ReadObject(m.Paths.TrafficFile)
		if err != nil {
			t.Fatal(err)
		}
		got := jsonx.MapAt(d, "inbounds", "hy2", "users", "alice", "limit")
		used, _ := jsonx.Int64(got, "usedBytes")
		if got["anchorTime"] != "09:00:00" || got["cycleEnd"] != tc.end || used != tc.used {
			t.Fatalf("at %s got %v", tc.now, got)
		}
	}
}
