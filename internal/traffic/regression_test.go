package traffic

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	httpproto "github.com/QiuXiaoye1112/xrayctl/internal/protocol/http"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/socks"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/vless"
)

func TestStatsRejectMalformedResponses(t *testing.T) {
	for _, data := range []string{`null`, `{}{}`, `{"stat":{}}`, `{"stat":false}`, `{"stat":[null]}`, `{"stat":[{"name":"same"},{"name":"same"}]}`, `{"stat":[{"name":"valid"},{"name":"bad","value":true}]}`} {
		if got, err := ParseStatsPayload([]byte(data)); err == nil || got != nil {
			t.Errorf("accepted %s", data)
		}
	}
	for _, value := range []string{"1.5", "-1", "1e3", `"0.1"`, `"9223372036854775808"`, `"-1"`, `"+1"`, `""`} {
		data := fmt.Sprintf(`{"stat":[{"name":"user>>>alice>>>traffic>>>uplink","value":%s}]}`, value)
		if _, err := ParseStatsPayload([]byte(data)); err == nil {
			t.Errorf("accepted %s", value)
		}
	}
	got, err := ParseStatsPayload([]byte(`{"stat":[{"name":"user>>>alice>>>traffic>>>uplink"},{"name":"user>>>alice>>>traffic>>>downlink","value":9007199254740993}]}`))
	if err != nil || !got["alice"].HasUp || got["alice"].Downlink != 9007199254740993 {
		t.Fatal(got, err)
	}
}

// Use this process as the stable /proc identity without invoking host services.
type statsRunner struct {
	platform.ExecRunner
	payload string
	pid     int
	failPID bool
	nextPID int
}

func (r *statsRunner) Run(_ context.Context, name string, args ...string) (platform.CmdResult, error) {
	var res platform.CmdResult
	if name == "systemctl" && args[0] == "show" && args[3] == "MainPID" {
		if r.failPID {
			return res, errors.New("no pid")
		}
		res.Stdout = strconv.Itoa(r.pid)
	} else if args[0] == "api" {
		res.Stdout = r.payload
		if r.nextPID != 0 {
			r.pid = r.nextPID
			r.nextPID = 0
		}
	} else if args[0] != "run" {
		return res, errors.New("unexpected command: " + name)
	}
	return res, nil
}

func TestAccountingAcrossRestartAndQuotaChanges(t *testing.T) {
	m, s := newTestTrafficMgr(t, "2026-02-28 23:59:00")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	r := &statsRunner{pid: os.Getpid()}
	m.Platform.Runner = r
	sk, err := socks.BuildSOCKS("sk", "127.0.0.1", 1080, "alice", "secret")
	must(err)
	cfg, err := s.ReadConfig()
	must(err)
	cfg["inbounds"] = []any{sk}
	cfg, err = m.PrepareConfig(cfg, "127.0.0.1:30001")
	must(err)
	must(s.WriteConfigAtomic(cfg))
	must(m.InitFile())
	sample := func(v int) {
		r.payload = fmt.Sprintf(`{"stat":[{"name":"user>>>alice>>>traffic>>>uplink","value":%d}]}`, v)
	}
	record := func() map[string]any {
		doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
		must(err)
		return jsonx.MapAt(doc, "inbounds", "sk", "users", "alice")
	}
	assertUsed := func(month, quota int64) {
		t.Helper()
		u := record()
		got, _ := jsonx.Int64(jsonx.Map(u, "cycles"), m.Now()[:7]+"-01 00:00:00")
		limit, _ := jsonx.Int64(jsonx.Map(u, "limit"), "usedBytes")
		if got != month || limit != quota {
			t.Fatalf("want month %d, quota %d: %v", month, quota, u)
		}
	}
	sample(10)
	must(m.Collect())
	must(m.Collect())
	assertUsed(20, 0)
	// A lower value in the same process is a reset, a higher one in a new
	// process is a fresh counter, and a missing direction retains its baseline.
	sample(3)
	must(m.Collect())
	assertUsed(26, 0)
	r.pid = os.Getppid()
	sample(15)
	must(m.Collect())
	assertUsed(56, 0)
	r.payload = "{}"
	must(m.Collect())
	sample(17)
	must(m.Collect())
	assertUsed(60, 0)
	must(m.SetUserLimit("sk", "alice", "1", "15", "18:30"))
	assertUsed(60, 60)
	must(m.SetUserLimit("sk", "alice", "2", "15", "18:30"))
	assertUsed(60, 60)
	m.Paths.TrafficNow = "2026-03-01 00:00:00"
	sample(21)
	must(m.Collect())
	assertUsed(8, 68)
	must(m.RemoveUserLimit("sk", "alice", true))
	assertUsed(8, 0)
	must(m.SetUserLimit("sk", "alice", "1", "31", "12:00"))
	assertUsed(8, 8)
	must(m.ShowUsers("sk"))
	if !strings.Contains(m.Term.Out.(*bytes.Buffer).String(), "alice") {
		t.Fatal("missing user")
	}
	before, err := os.ReadFile(m.Paths.TrafficFile)
	must(err)
	r.payload = `{"stat":{}}`
	if m.ResetUser("sk", "alice", true) == nil || m.Collect() == nil {
		t.Fatal("invalid sample accepted")
	}
	sample(1000)
	r.nextPID = os.Getpid()
	if m.Collect() == nil {
		t.Fatal("restart during collection accepted")
	}
	r.pid = os.Getppid()
	r.failPID = true
	if m.Collect() == nil {
		t.Fatal("missing PID accepted")
	}
	r.failPID = false
	after, err := os.ReadFile(m.Paths.TrafficFile)
	must(err)
	if !bytes.Equal(before, after) {
		t.Fatal("failed collection changed counters")
	}
	sample(25)
	must(m.ResetUser("sk", "alice", true))
	must(m.Collect())
	assertUsed(0, 0)
	sample(29)
	must(m.Collect())
	assertUsed(8, 8)
	m.Paths.TrafficNow = "2026-05-01 00:00:00"
	sample(30)
	must(m.Collect())
	assertUsed(2, 2)
	if end := jsonx.String(jsonx.Map(record(), "limit"), "cycleEnd"); end != "2026-05-31 12:00:00" {
		t.Fatal(end)
	}
}

func TestScopedHistoricalRecords(t *testing.T) {
	m, _ := newTestTrafficMgr(t, "2026-02-28 12:00:00")
	doc := DefaultTrafficJSON()
	doc["inbounds"] = map[string]any{
		"a": map[string]any{"users": map[string]any{"alice": map[string]any{"uplinkBytes": 42, "limit": map[string]any{"usedBytes": 17}}}},
		"b": map[string]any{"users": map[string]any{"bob": map[string]any{"uplinkBytes": 9}}},
	}
	if err := m.WriteTrafficAtomic(doc); err != nil {
		t.Fatal(err)
	}
	if m.CheckRenameCollision("a", "alice", "bob", false) == nil || m.CheckRenameCollision("b", "alice", "bob", true) == nil {
		t.Fatal("missed historical collision")
	}
	if err := m.CheckRenameCollision("a", "alice", "bob", true); err != nil {
		t.Fatal(err)
	}
	if err := m.MigrateRenamed("user_template_identity", "a", "alice", "bob", "socks"); err != nil {
		t.Fatal(err)
	}
	if err := m.MigrateRenamed("inbound_rename", "a", "moved", "", ""); err != nil {
		t.Fatal(err)
	}
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		t.Fatal(err)
	}
	moved := jsonx.MapAt(doc, "inbounds", "moved", "users", "bob")
	used, _ := jsonx.Int64(jsonx.Map(moved, "limit"), "usedBytes")
	other, _ := jsonx.Int64(jsonx.MapAt(doc, "inbounds", "b", "users", "bob"), "uplinkBytes")
	if jsonx.String(moved, "label") != "bob" || used != 17 || other != 9 || jsonx.MapAt(doc, "inbounds", "a") != nil {
		t.Fatal(doc)
	}
}

func TestLegacyMonthAndEmptyInventory(t *testing.T) {
	m, s := newTestTrafficMgr(t, "2026-02-28 23:59:59")
	cfg, err := s.ReadConfig()
	if err != nil {
		t.Fatal(err)
	}
	sk, err := socks.BuildSOCKS("sk", "127.0.0.1", 1080, "alice", "secret")
	if err != nil {
		t.Fatal(err)
	}
	cfg["inbounds"] = []any{sk}
	if err := s.WriteConfigAtomic(cfg); err != nil {
		t.Fatal(err)
	}
	doc := DefaultTrafficJSON()
	doc["period"] = map[string]any{"day": 15, "time": "18:30:00"}
	doc["inbounds"] = map[string]any{"sk": map[string]any{"users": map[string]any{"alice": map[string]any{"cycles": map[string]any{"2026-01-15 18:30:00": 44, "2026-02-15 18:30:00": 10}}}}}
	if err := m.WriteTrafficAtomic(doc); err != nil {
		t.Fatal(err)
	}
	for i, month := range []string{"2026-02-01 00:00:00", "2026-03-01 00:00:00"} {
		if i == 1 {
			m.Paths.TrafficNow = month
		}
		if err := m.UpdateSamples(nil, "epoch"); err != nil {
			t.Fatal(err)
		}
		doc, err = jsonx.ReadObject(m.Paths.TrafficFile)
		if err != nil {
			t.Fatal(err)
		}
		cycles := jsonx.MapAt(doc, "inbounds", "sk", "users", "alice", "cycles")
		if !jsonx.Equal(cycles, map[string]any{month: 10 - 10*i}) {
			t.Fatal(cycles)
		}
	}
	cfg["inbounds"] = []any{}
	if err := s.WriteConfigAtomic(cfg); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateSamples(nil, "epoch"); err != nil {
		t.Fatal(err)
	}
	doc, err = jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil || jsonx.MapAt(doc, "inbounds", "sk", "users", "alice") == nil {
		t.Fatal("lost history", err)
	}
}

type collectorRunner struct {
	platform.ExecRunner
	manager *Manager
	started int
	early   bool
}

func (r *collectorRunner) Run(_ context.Context, name string, args ...string) (platform.CmdResult, error) {
	var res platform.CmdResult
	switch name {
	case "systemctl", "rc-service", "rc-update":
		if !r.manager.ManagedConfig() {
			r.early = true
		}
		if args[0] == "restart" || (len(args) > 1 && args[1] == "restart") {
			r.started++
		}
	case r.manager.Paths.XrayBin:
		res.Stdout = "Xray xctl-scoped-v1 test"
	default:
		return res, fmt.Errorf("unexpected command %s", name)
	}
	return res, nil
}

func TestCollectorStartsAfterConfiguration(t *testing.T) {
	for _, init := range []string{"systemd", "openrc"} {
		t.Run(init, func(t *testing.T) {
			m, s := newTestTrafficMgr(t, "2026-03-15 00:00:00")
			p := m.Paths
			p.PlatformOverride = init
			p.SystemdUnitDir = t.TempDir()
			p.OpenRCInitDir = t.TempDir()
			if err := os.WriteFile(p.XrayBin, []byte("fake"), 0700); err != nil {
				t.Fatal(err)
			}
			r := &collectorRunner{manager: m}
			m.Platform.Runner = r
			cfg, err := s.ReadConfig()
			if err != nil {
				t.Fatal(err)
			}
			sk, err := socks.BuildSOCKS("sk", "127.0.0.1", 1080, "alice", "secret")
			if err != nil {
				t.Fatal(err)
			}
			cfg["inbounds"] = []any{sk}
			jsonx.Map(cfg, "log")["access"] = p.LogDir + "/custom logs%literal/access.log"
			if err := s.WriteConfigAtomic(cfg); err != nil {
				t.Fatal(err)
			}
			if err := m.Enable(false); err != nil {
				t.Fatal(err)
			}
			if r.early || r.started != 1 || !m.IsEnabled() {
				t.Fatalf("early=%v starts=%d", r.early, r.started)
			}
			files := map[string]string{p.TrafficOpenRCService(): "internal-traffic-watch"}
			if init == "systemd" {
				files = map[string]string{p.TrafficSystemdService(): "custom logs%%literal", p.TrafficSystemdTimer(): "OnUnitInactiveSec=1min"}
			}
			for file, want := range files {
				data, err := os.ReadFile(file)
				if err != nil || !strings.Contains(string(data), want) {
					t.Fatalf("%s: %v %s", file, err, data)
				}
			}
		})
	}
}

type legacyRunner struct {
	table   string
	deletes int
}

func (r *legacyRunner) LookPath(name string) (string, error) { return name, nil }
func (r *legacyRunner) Run(_ context.Context, name string, args ...string) (platform.CmdResult, error) {
	if name == "nft" && args[0] == "-j" {
		return platform.CmdResult{Stdout: r.table}, nil
	}
	if name == "nft" && args[0] == "delete" {
		r.deletes++
		return platform.CmdResult{}, nil
	}
	return platform.CmdResult{}, errors.New("unexpected operation")
}

func TestLegacyTrafficCleanupPreservesQuotaAndForeignRules(t *testing.T) {
	m, _ := newTestTrafficMgr(t, "2026-01-01 00:00:00")
	r := &legacyRunner{}
	m.Platform.Runner = r
	doc := DefaultTrafficJSON()
	doc["backend"] = "nft"
	doc["inbounds"] = map[string]any{"a": map[string]any{"users": map[string]any{"b": map[string]any{"limit": map[string]any{"enabled": true, "usedBytes": 42, "quotaBytes": 99}}}}}
	if err := m.WriteTrafficAtomic(doc); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{`{}`, `{"nftables":[{"rule":{"comment":"other"}}]}`, `{"nftables":[{"rule":{"comment":"xrayctl-traffic:count:a"}},{"rule":{}}]}`} {
		r.table = table
		if m.CleanupLegacyRules() == nil || r.deletes != 0 {
			t.Fatalf("accepted %s", table)
		}
	}
	r.table = `{"nftables":[{"rule":{"comment":"xrayctl-traffic:count:a"}}]}`
	for range 2 {
		if err := m.CleanupLegacyRules(); err != nil {
			t.Fatal(err)
		}
	}
	delete(doc, "backend")
	got, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil || r.deletes != 1 || !jsonx.Equal(doc, got) {
		t.Fatal(got, r.deletes, err)
	}
}

func TestUnscopedDuplicateCounterIsNeverDoubleBilled(t *testing.T) {
	m, s := newTestTrafficMgr(t, "2026-02-01 12:00:00")
	cfg, err := s.ReadConfig()
	if err != nil {
		t.Fatal(err)
	}
	a, err := socks.BuildSOCKS("a", "127.0.0.1", 1080, "shared", "p")
	if err != nil {
		t.Fatal(err)
	}
	b, err := httpproto.BuildHTTP("b", "127.0.0.1", 1081, "shared", "p")
	if err != nil {
		t.Fatal(err)
	}
	cfg["inbounds"] = []any{a, b}
	if err := s.WriteConfigAtomic(cfg); err != nil {
		t.Fatal(err)
	}
	if err := m.InitFile(); err != nil {
		t.Fatal(err)
	}
	sample := func(n int64) {
		if err := m.UpdateSamples(map[string]Sample{"shared": {HasUp: true, Uplink: n}}, "epoch"); err != nil {
			t.Fatal(err)
		}
	}
	sample(100)
	if _, _, e := m.SelectUser("a", "shared"); e == nil {
		t.Fatal("ambiguous quota allowed")
	}
	cfg["inbounds"] = []any{a}
	if err := s.WriteConfigAtomic(cfg); err != nil {
		t.Fatal(err)
	}
	sample(150)
	sample(157)
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		t.Fatal(err)
	}
	for tag, want := range map[string]int64{"a": 7, "b": 0} {
		if n, _ := jsonx.Int64(jsonx.MapAt(doc, "inbounds", tag, "users", "shared"), "uplinkBytes"); n != want {
			t.Fatal(tag, n)
		}
	}
}

func TestAutomaticStatsSetupAndConflictingAPI(t *testing.T) {
	m, s := newTestTrafficMgr(t, "2026-02-01 12:00:00")
	if err := os.WriteFile(m.Paths.XrayBin, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	r := &statsRunner{pid: os.Getpid(), payload: "{}"}
	m.Platform.Runner = r
	s.TrafficHasClients = m.HasClients
	s.TrafficPrepareConfig = m.PrepareConfig
	s.TrafficChooseAddress = m.ChooseAddress
	cfg, err := s.ReadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg["inbounds"] = []any{vless.BuildVLESS("first", "127.0.0.1", 12345, "alice", map[string]any{"network": "raw", "security": "none"}, "123e4567-e89b-12d3-a456-426614174000")}
	external := jsonx.Clone(cfg)
	external["api"] = map[string]any{"tag": "external", "listen": "0.0.0.0:12345", "services": []any{"HandlerService"}}
	saved := jsonx.Clone(external)
	result, err := s.PrepareCandidateWithUserStats(external)
	if err != nil || !jsonx.Equal(result, saved) {
		t.Fatal("overwrote existing API", result, err)
	}
	if err := s.WriteConfigAtomic(cfg); err != nil {
		t.Fatal(err)
	}
	if err := m.InitFile(); err != nil {
		t.Fatal(err)
	}
	setups := 0
	s.SetupRuntimeAccess = func() error {
		setups++
		if setups > 1 {
			t.Fatal("recursive initialization")
		}
		return m.Collect()
	}
	for range 2 {
		if err := m.Collect(); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err = s.ReadConfig()
	if err != nil || setups != 1 || !m.ManagedConfig() || !strings.HasPrefix(m.UserID(cfg, "first", "alice"), "xrayctl-user-") {
		t.Fatalf("setups=%d cfg=%v err=%v", setups, cfg, err)
	}
}

func TestDefaultPeriodAccounting(t *testing.T) {
	m, s := newTestTrafficMgr(t, "2026-02-08 12:00:00")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	r := &statsRunner{pid: os.Getpid(), payload: `{"stat":[{"name":"user>>>alice>>>traffic>>>uplink","value":15}]}`}
	m.Platform.Runner = r
	sk, err := socks.BuildSOCKS("sk", "127.0.0.1", 1080, "alice", "secret")
	must(err)
	cfg, err := s.ReadConfig()
	must(err)
	cfg["inbounds"] = []any{sk}
	cfg, err = m.PrepareConfig(cfg, "127.0.0.1:30001")
	must(err)
	must(s.WriteConfigAtomic(cfg))
	must(m.InitFile())
	must(m.Collect())
	m.Term.In = strings.NewReader("31\n18:30\n1\n00:00\n")
	must(m.EditDefaultPeriod())
	must(m.InitFile())
	must(m.SetUserLimit("sk", "alice", "1", "", ""))
	check := func(start, end string, want int64) {
		t.Helper()
		doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
		must(err)
		u := jsonx.MapAt(doc, "inbounds", "sk", "users", "alice")
		lim := jsonx.Map(u, "limit")
		used, ok := jsonx.Int64(lim, "usedBytes")
		if !ok || used != want || jsonx.String(lim, "cycleEnd") != end || !jsonx.Equal(jsonx.Map(u, "cycles"), map[string]any{start: want}) {
			t.Fatalf("unexpected usage at %s: %v", m.Now(), u)
		}
	}
	check("2026-01-31 18:30:00", "2026-02-28 18:30:00", 30)
	m.Paths.TrafficNow = "2026-02-28 18:29:59"
	must(m.Collect())
	check("2026-01-31 18:30:00", "2026-02-28 18:30:00", 30)
	m.Paths.TrafficNow = "2026-02-28 18:30:00"
	must(m.Collect())
	check("2026-02-28 18:30:00", "2026-03-31 18:30:00", 0)
	m.Paths.TrafficNow = "2026-03-01 00:00:00"
	r.payload = `{"stat":[{"name":"user>>>alice>>>traffic>>>uplink","value":17}]}`
	must(m.Collect())
	check("2026-02-28 18:30:00", "2026-03-31 18:30:00", 4)
	must(m.EditDefaultPeriod())
	check("2026-03-01 00:00:00", "2026-03-31 18:30:00", 4)
}
