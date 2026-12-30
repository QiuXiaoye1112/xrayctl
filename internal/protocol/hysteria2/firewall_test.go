package hysteria2

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
)

const externalRules = `table inet sbctl_hy2_hop {
 chain prerouting {
  type nat hook prerouting priority dstnat; policy accept;
  ip6 daddr 2001:db8::1 udp dport 30000-50000 dnat ip6 to [2001:db8::1]:16866
 }
}
table inet xrayctl_hy2_hop {
 chain prerouting {
  ip6 daddr 2001:db8::2 udp dport 30000-50000 dnat ip6 to [2001:db8::2]:15685
 }
}`

type firewallRunner struct {
	rules string
	err   error
}

func (f firewallRunner) LookPath(name string) (string, error) {
	if name == "nft" || name == "ss" {
		return name, nil
	}
	return "", os.ErrNotExist
}
func (f firewallRunner) Run(_ context.Context, name string, args ...string) (platform.CmdResult, error) {
	// Keep concurrent loopback UDP integration tests out of the NAT fixture.
	if name == "ss" {
		return platform.CmdResult{Stdout: "tcp LISTEN 0 128 127.0.0.1:8080 0.0.0.0:*\n"}, nil
	}
	if name == "nft" && strings.Join(args, " ") == "-n list ruleset" {
		return platform.CmdResult{Stdout: f.rules}, f.err
	}
	return platform.CmdResult{}, os.ErrNotExist
}

func TestHopConflictWithUnmanagedNAT(t *testing.T) {
	m := &Manager{Platform: platform.New(nil, firewallRunner{rules: externalRules})}
	for _, c := range []struct {
		address, ports string
		conflict       bool
	}{
		{"2001:db8::1", "30000-50000", true},
		{"2001:db8::1", "50000-51000", true},
		{"::", "29999-30000", true},
		{"2001:db8::1", "50001-60000", false},
		{"2001:db8::2", "30000-50000", false},
	} {
		err := m.CheckConflicts(c.ports, "new", c.address, nil, nil)
		if (err != nil) != c.conflict || err != nil && !strings.Contains(err.Error(), "sbctl_hy2_hop") {
			t.Errorf("%+v: %v", c, err)
		}
	}
	m.Platform.Runner = firewallRunner{err: os.ErrPermission}
	if err := m.CheckConflicts("30000-50000", "new", "::", nil, nil); !errors.Is(err, errFirewallRead) {
		t.Fatalf("unreadable firewall: %v", err)
	}
}

func TestExternalNATFilters(t *testing.T) {
	for _, c := range []struct {
		backend, rule string
		conflict      bool
	}{
		{"nft", "table inet other {\n udp dport { 53, 30500-30700 } redirect to :8443", true},
		{"nft", "table inet other {\n ip daddr { 192.0.2.2, 192.0.2.3 } udp dport 30500 redirect to :8443", false},
		{"nft", "table inet other {\n chain out {\n type nat hook output priority dstnat;\n udp dport 30500 redirect to :8443", false},
		{"nft", "table ip6 other {\n udp dport 30500 redirect to :8443", false},
		{"nft", "table inet other {\n tcp dport 30500 redirect to :8443", false},
		{"nft", "table inet other {\n udp dport 30500 accept comment \"dnat\"", false},
		{"iptables", "-A PREROUTING -d 192.0.2.0/24 -p udp --dport 30500:30600 -j DNAT --to-destination 192.0.2.1:8080", true},
		{"iptables", "-A PREROUTING -d 192.0.2.3/32 -p udp --dport 30500 -j REDIRECT", false},
		{"iptables", "-A XRAYCTL_HY2_HOP -p udp --dport 30500 -j REDIRECT", false},
		{"ip6tables", "-A PREROUTING -p udp --dport 30500 -j REDIRECT", false},
	} {
		if err := externalConflict(c.backend, c.rule, "192.0.2.1", 30000, 31000); (err != nil) != c.conflict {
			t.Errorf("%s: %v", c.rule, err)
		}
	}
}

func TestStableHopOrder(t *testing.T) {
	cfg := map[string]any{"inbounds": []any{map[string]any{"tag": "b", "protocol": "hysteria", "port": 16866}, map[string]any{"tag": "a", "protocol": "hysteria", "port": 15685}}}
	hp := func(r string) map[string]any {
		return map[string]any{"hysteria2PortHopping": map[string]any{"range": r, "enabled": true}}
	}
	meta := map[string]any{"inbounds": map[string]any{"b": hp("30000-50000"), "a": hp("50001-60000")}}
	want := rowsSignature(HopRows(cfg, meta))
	for i := 0; i < 1000; i++ {
		rows := HopRows(cfg, meta)
		if len(rows) != 2 || rows[0].Tag != "a" || rowsSignature(rows) != want {
			t.Fatalf("unstable order: %v", rows)
		}
	}
}
