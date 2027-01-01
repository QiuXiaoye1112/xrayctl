package cli

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/builtin"
)

type trafficProbes struct {
	restart func(string)
	tcp     func(string) bool
	udp     func(string) bool
}

func TestRealProtocolTraffic(t *testing.T) {
	ids := builtin.NewRegistry().IDs()
	if len(ids) == 0 {
		t.Fatal("empty protocol registry")
	}
	for _, id := range ids {
		t.Run(id, func(t *testing.T) { testProtocolTraffic(t, id) })
	}
}

func testProtocolTraffic(t *testing.T, id string) {
	bin := os.Getenv("XRAYCTL_REAL_XRAY_BIN")
	t.Setenv("XRAY_BUF_SPLICE", "disable")
	a, out, stderr := newTestApp(t)
	p, s, m := a.Paths, a.Store, a.Traffic
	p.XrayBin = bin
	p.SystemdUnitDir = p.TmpDir + "/systemd"
	p.QuickCommand = p.TmpDir + "/xrayctl"
	p.SystemdUnit = "xray.service"
	p.TrafficNow = "2026-02-28 23:59:59"
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e, stderr.String(), out.String())
		}
	}
	allocated := map[int]bool{}
	port := func() int {
		for i := 0; i < 100; i++ {
			ln, err := net.Listen("tcp4", "127.0.0.1:0")
			check(err)
			n := ln.Addr().(*net.TCPAddr).Port
			udp, err := net.ListenPacket("udp4", ln.Addr().String())
			ln.Close()
			if err != nil {
				continue
			}
			udp.Close()
			if !allocated[n] {
				allocated[n] = true
				return n
			}
		}
		t.Fatal("no available TCP/UDP port")
		return 0
	}
	api := fmt.Sprintf("127.0.0.1:%d", port())

	tag := "node"
	cert, key := writeTestCertPair(t, p.TmpDir, "any.test")
	in := trafficInbound(t, id, tag, port, cert, key, check)
	if jsonx.String(in, "protocol") != id {
		t.Fatal("fixture protocol mismatch")
	}
	// Even offline unit tests must reject a registered protocol with no fixture.
	if bin == "" {
		t.Skip("set XRAYCTL_REAL_XRAY_BIN")
	}
	check(s.EnsureConfig())
	// VLESS freedom blocks private targets by default. Allow only this test's loopback echo servers.
	allow := map[string]any{"action": "allow", "network": "tcp,udp", "ip": []any{"127.0.0.1/32"}}
	direct := map[string]any{"protocol": "freedom", "tag": "direct", "settings": map[string]any{"finalRules": []any{allow}}}
	cfg, e := m.PrepareConfig(map[string]any{
		"inbounds": []any{in}, "outbounds": []any{direct}, "routing": map[string]any{"rules": []any{}},
	}, api)
	check(e)
	check(s.ValidateCandidate(cfg))
	check(s.WriteConfigAtomic(cfg))
	check(m.InitFile())
	cfg, e = s.ReadConfig()
	check(e)
	_, in = jsonx.FindInbound(cfg, tag)
	s.SetupRuntimeAccess = nil
	startRealCore(t, a, api, check)
	payload := bytes.Repeat([]byte("x"), 4096)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "4096")
		w.Write(payload)
	}))
	defer srv.Close()
	echo, e := net.ListenPacket("udp4", "127.0.0.1:0")
	check(e)
	defer echo.Close()
	go func() {
		b := make([]byte, 2048)
		for {
			n, addr, err := echo.ReadFrom(b)
			if err != nil {
				return
			}
			echo.WriteTo(b[:n], addr)
		}
	}()

	probes := trafficProbes{}
	if id == "naive" {
		probes = naiveProbes(t, a, in, cert, srv, payload, check)
	} else if id == "tsubasa" {
		probes = tsubasaProbes(t, a, in, srv, echo, payload, check)
	} else if id == "anytls" {
		probes = anyTLSProbes(t, a, in, cert, srv, echo, payload, check)
	} else {
		probes = coreProbes(t, a, in, cert, srv, echo, payload, port, check)
	}
	if probes.tcp == nil || (id != "http" && id != "naive" && probes.udp == nil) {
		t.Fatal("missing traffic probe")
	}
	if probes.restart != nil {
		probes.restart(tag)
	}
	tcp, udp := probes.tcp, probes.udp
	alice, bob := "alice", "bob"
	if m.UserID(cfg, tag, alice) == "" || m.UserID(cfg, tag, bob) == "" || m.UserID(cfg, tag, alice) == m.UserID(cfg, tag, bob) {
		t.Fatal("missing or shared user identity")
	}
	record := func(name string) map[string]any {
		doc, e := jsonx.ReadObject(p.TrafficFile)
		check(e)
		return jsonx.MapAt(doc, "inbounds", tag, "users", m.UserID(cfg, tag, name))
	}
	used := func(name string) int64 {
		v, _ := jsonx.Int64(jsonx.Map(record(name), "cycles"), "2026-02-01 00:00:00")
		return v
	}
	if !tcp(alice) {
		t.Fatal("authentication or TCP")
	}
	assertBill := func(name string) {
		t.Helper()
		counters, err := m.ReadSamples(api)
		check(err)
		key := m.UserID(cfg, tag, name)
		for _, item := range m.Inventory(cfg) {
			if item.Label == name && item.StatID != "" {
				key = item.StatID
			}
		}
		raw := counters[key]
		if raw.Uplink <= 0 || raw.Downlink <= 0 || used(name) != 2*(raw.Uplink+raw.Downlink) {
			t.Fatalf("%s billed %d for counters %+v", name, used(name), raw)
		}
	}
	check(m.CollectSerialized())
	assertBill("alice")
	n := used("alice")
	t.Log("TCP billed", n)
	if n < 8192 || used("bob") != 0 {
		t.Fatal("TCP isolation", record("alice"), record("bob"))
	}
	check(m.CollectSerialized())
	if used("alice") != n {
		t.Fatal("duplicate sample")
	}
	if udp != nil {
		if !udp(bob) {
			t.Fatal("UDP forwarding")
		}
		check(m.CollectSerialized())
		t.Log("UDP billed", used("bob"))
		if used("bob") != 4096 || used("alice") != n {
			t.Fatal("UDP accounting", record("alice"), record("bob"))
		}
	} else if !tcp(bob) {
		t.Fatal("second user TCP failed")
	}
	check(m.CollectSerialized())
	assertBill(bob)
	bobTotal := used(bob)
	check(s.RestartService(false))
	check(m.CollectSerialized())
	if used(alice) != n || used(bob) != bobTotal {
		t.Fatal("restart changed recorded traffic")
	}
	check(m.SetUserLimit(tag, alice, "1", "15", "18:30"))
	if v, _ := jsonx.Int64(jsonx.Map(record(alice), "limit"), "usedBytes"); v != n {
		t.Fatal("initial quota lost usage")
	}
	if id == "naive" {
		before := record(alice)
		if a.Dispatch([]string{"traffic", "user", "usage", tag, alice, "0.5GB", "--yes"}) != 0 {
			t.Fatal(stderr.String(), out.String())
		}
		check(m.CollectSerialized())
		current := record(alice)
		if v, _ := jsonx.Int64(jsonx.Map(current, "limit"), "usedBytes"); v != 1<<29 || used(bob) != bobTotal {
			t.Fatal("incorrect usage adjustment", current)
		}
		for _, field := range []string{"uplinkBytes", "downlinkBytes", "cycles"} {
			if !reflect.DeepEqual(before[field], current[field]) {
				t.Fatal("usage changed", field)
			}
		}
		n = 1 << 29
	}
	check(m.SetUserLimit(tag, "alice", "0.000001", "15", "18:30"))
	if v, _ := jsonx.Int64(jsonx.Map(record("alice"), "limit"), "usedBytes"); v != n || tcp(alice) || !tcp(bob) || (udp != nil && (udp(alice) || !udp(bob))) {
		t.Fatal("quota isolation", v, n, record("alice"))
	}
	// Rename an exhausted account, then its entire inbound. Both users
	// must keep their independent totals and quota state across restarts.
	oldID := m.UserID(cfg, tag, "alice")
	for _, name := range []string{"alice", "carol"} {
		check(m.CollectSerialized())
		before, other := record(name), record("bob")
		if name == "alice" {
			check(a.Inbound.RenameClient(tag, name, "carol"))
		} else {
			check(a.Inbound.Rename(tag, "moved"))
			tag = "moved"
			doc, err := jsonx.ReadObject(p.TrafficFile)
			check(err)
			if _, ok := jsonx.Map(doc, "inbounds")["node"]; ok {
				t.Fatal("stale inbound traffic")
			}
		}
		cfg, e = s.ReadConfig()
		check(e)
		newID := m.UserID(cfg, tag, "carol")
		if newID == "" || (m.Protocols.BaseUserModel(id) == protocol.UserModelClients && newID != oldID) || m.UserID(cfg, tag, "alice") != "" {
			t.Fatal("invalid renamed identity")
		}
		for user, old := range map[string]map[string]any{"carol": before, "bob": other} {
			current := record(user)
			for _, field := range []string{"uplinkBytes", "downlinkBytes", "daily", "cycles", "limit"} {
				if !reflect.DeepEqual(old[field], current[field]) {
					t.Fatalf("%s/%s %s changed from %v to %v", tag, user, field, old[field], current[field])
				}
			}
		}
		if probes.restart != nil {
			probes.restart(tag)
		}
		alice = "carol"
		if tcp(alice) || !tcp(bob) || (udp != nil && (udp(alice) || !udp(bob))) {
			t.Fatal("quota isolation after rename", tag)
		}
	}
	check(m.ResetUser(tag, "carol", true))
	if !jsonx.Bool(jsonx.Map(record("carol"), "limit"), "enabled") || used("carol") != 0 || !tcp(alice) || (udp != nil && !udp(alice)) {
		t.Fatal("quota reset")
	}

	// Hit the quota through the ordinary periodic collection path, then
	// cross the scheduled cycle boundary without removing the quota.
	check(m.Collect())
	if tcp(alice) || !tcp(bob) {
		t.Fatal("collector failed to enforce quota after reset")
	}
	p.TrafficNow = "2026-03-15 18:29:59"
	check(m.Collect())
	if tcp(alice) {
		t.Fatal("premature unblock")
	}
	p.TrafficNow = "2026-03-15 18:30:00"
	check(m.Collect())
	if !jsonx.Bool(jsonx.Map(record(alice), "limit"), "enabled") || !tcp(alice) {
		t.Fatal("scheduled quota reset did not restore service")
	}
}
