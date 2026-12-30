package cli

import (
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	httpproto "github.com/QiuXiaoye1112/xrayctl/internal/protocol/http"
	"github.com/QiuXiaoye1112/xrayctl/internal/traffic"
)

func TestTrafficMenuResetSchedules(t *testing.T) {
	a, out, _ := newTestApp(t)
	a.Paths.TrafficNow = "2026-02-08 13:00:00"
	a.Term.IsTTY = true
	in, err := httpproto.BuildHTTP("a", "127.0.0.1", 1081, "alice", "secret")
	if err != nil {
		t.Fatal(err)
	}
	settings := jsonx.Map(in, "settings")
	accounts := append(jsonx.Slice(settings, "accounts"), map[string]any{"user": "bob", "pass": "pass"})
	settings["accounts"] = accounts
	settings["users"] = accounts
	cfg := map[string]any{"inbounds": []any{in}, "outbounds": []any{}, "xrayctlUserStats": map[string]any{"enabled": true}}
	if err := a.Store.WriteConfigAtomic(cfg); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"anchorDay", "resetDay"} {
		doc := traffic.DefaultTrafficJSON()
		limit := map[string]any{"enabled": true, "quotaBytes": 10, "usedBytes": 10, key: 15, "anchorTime": "00:00:00", "cycleStart": "2026-01-15 00:00:00", "cycleEnd": "2026-02-15 00:00:00"}
		doc["inbounds"] = map[string]any{"a": map[string]any{"users": map[string]any{"alice": map[string]any{"limit": limit}, "bob": map[string]any{"cycles": map[string]any{"2026-02-01 00:00:00": 7}}}}}
		if err := a.Traffic.WriteTrafficAtomic(doc); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		a.Term.In = strings.NewReader("1\n0\n")
		a.TrafficUserMenu()
		for _, want := range []string{"用户：alice", "流量：10 B / 10 B", "重置：每月 15 日 00:00", "周期：1月15日 00:00 ～ 2月15日 00:00", "状态：超额", "用户：bob", "流量：7 B / ∞", "重置：每月 1 日 00:00"} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("%s missing %q: %s", key, want, out.String())
			}
		}
	}
}

func TestEditDefaultPeriodMenu(t *testing.T) {
	a, out, _ := newTestApp(t)
	a.Paths.TrafficNow = "2026-12-30 20:51:12"
	a.Term.IsTTY = true
	if err := a.Store.WriteDefaultConfig(); err != nil {
		t.Fatal(err)
	}
	a.Term.In = strings.NewReader("3\n32\n15\n25:00\n08:30\n\n0\n")
	a.TrafficLimitMenu()
	if a.Traffic.IsEnabled() {
		t.Fatal("schedule enabled collector")
	}
	for _, want := range []string{"设置默认流量重置时间", "重置日期必须是", "重置时间格式应为", "每月 15 日 08:30", "2027-01-15 08:30:00"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q: %s", want, out.String())
		}
	}
}

func TestTrafficHeaderOrder(t *testing.T) {
	a, out, _ := newTestApp(t)
	doc := traffic.DefaultTrafficJSON()
	a.Paths.TrafficNow = "2027-01-02 00:00:00"
	doc["userLastCollectedAt"] = "2026-12-30 20:51:12"
	const start = "2026-12-15 08:00:00"
	doc["inbounds"] = map[string]any{
		"ss": map[string]any{"users": map[string]any{
			"Ethan": map[string]any{"cycles": map[string]any{start: 100, "2026-11-15 08:00:00": 500}},
			"alice": map[string]any{"cycles": map[string]any{start: 25}, "limit": map[string]any{"enabled": true, "usedBytes": 300}},
		}},
		"vless": map[string]any{"users": map[string]any{
			"Ethan": map[string]any{"cycles": map[string]any{start: 50}},
		}},
	}
	doc["period"] = map[string]any{"configured": true, "day": 15, "time": "08:00:00"}
	if err := a.Traffic.WriteTrafficAtomic(doc); err != nil {
		t.Fatal(err)
	}
	a.Term.In = strings.NewReader("0\n")
	a.TrafficLimitMenu()
	want := "上次用户流量采集  2026-12-30 20:51:12\n  默认每月重置时间  每月 15 日 08:00\n  本周期总流量      175 B"
	if !strings.Contains(out.String(), want) {
		t.Fatal(out.String())
	}
	if got := traffic.PeriodTotal(doc, "2027-01-15 08:00:00"); got != 0 {
		t.Fatalf("total after reset = %d", got)
	}
}
