package inbound

import (
	"bytes"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/builtin"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/hysteria2"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/shadowsocks"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/socks"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

func newTestInboundMgr(t *testing.T, input string) (*Manager, *state.Store, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "etc")
	paths := &config.Paths{
		ConfigDir: cfgDir, ConfigFile: filepath.Join(cfgDir, "config.json"),
		MetaFile: filepath.Join(cfgDir, "xrayctl.meta.json"), CertDir: filepath.Join(cfgDir, "certs"),
		BackupDir: filepath.Join(dir, "backup"), BackupOwnershipFile: filepath.Join(dir, "backup", ".xrayctl-owned"),
		LockFile: filepath.Join(dir, "lock"), LogDir: filepath.Join(dir, "log"), TmpDir: dir, XrayBin: filepath.Join(dir, "no-xray"),
		ServiceName: "xray", PlatformOverride: "systemd", Testing: true,
	}
	var out bytes.Buffer
	term := &ui.Terminal{In: strings.NewReader(input), Out: &out, Err: &out, NoColor: true}
	plat := platform.New(paths, nil)
	extReg := extension.NewRegistry()
	store := state.New(paths, plat, term, builtin.NewRegistry(), extReg)
	mgr := New(paths, plat, store, term, store.Protocols, extReg)
	if err := store.EnsureConfig(); err != nil {
		t.Fatal(err)
	}
	return mgr, store, &out
}

func TestClientCRUDAndSS2022Guard(t *testing.T) {
	mgr, store, _ := newTestInboundMgr(t, "bob\n\n")
	k1, _ := shadowsocks.GenerateSS2022Key()
	k2, _ := shadowsocks.GenerateSS2022Key()
	ss, err := shadowsocks.BuildShadowsocks("ss1", "0.0.0.0", 18388, "alice", "tcp,udp", k1, k2)
	if err != nil {
		t.Fatal(err)
	}
	sk, err := socks.BuildSOCKS("sk1", "127.0.0.1", 11080, "alice", "pw1")
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := store.ReadConfig()
	cfg["inbounds"] = []any{ss, sk}
	if err := store.Commit(cfg, nil); err != nil {
		t.Fatal(err)
	}

	// SS2022 must reject deleting its only client.
	if err := mgr.DeleteClient("ss1", "alice", true); err == nil {
		t.Fatal("expected SS2022 min-1-client guard")
	}
	// Global account uniqueness blocks duplicate "alice" on SOCKS without scoped core.
	if !mgr.ClientAccountIdentityExistsGlobally("alice", "other", "") {
		t.Fatal("expected global account collision detection for alice")
	}
	// Add bob to ss1, rename, rotate, delete.
	if err := mgr.AddClient("ss1"); err != nil {
		t.Fatalf("AddClient: %v", err)
	}
	if err := mgr.RenameClient("ss1", "bob", "bobby"); err != nil {
		t.Fatalf("RenameClient: %v", err)
	}
	if err := mgr.RotateClientCredential("ss1", "bobby", true); err != nil {
		t.Fatalf("RotateClientCredential: %v", err)
	}
	if err := mgr.DeleteClient("ss1", "bobby", true); err != nil {
		t.Fatalf("DeleteClient: %v", err)
	}

	// Rename & delete inbound cleans up routing/meta references.
	if err := mgr.Rename("sk1", "sk2"); err != nil {
		t.Fatalf("Rename inbound: %v", err)
	}
	if err := mgr.Delete("sk2", true); err != nil {
		t.Fatalf("Delete inbound: %v", err)
	}
	after, _ := store.ReadConfig()
	if _, found := jsonx.FindInbound(after, "sk2"); found != nil {
		t.Fatal("expected sk2 to be deleted")
	}
}

func TestTLSListenerSelection(t *testing.T) {
	local := []platform.LocalIP{{IP: "127.0.0.1"}, {IP: "::1"}, {IP: "fe80::2"}, {IP: "10.0.0.1"}, {IP: "2001:db8::1"}, {IP: "2001:db8::1"}}
	for _, tc := range []struct {
		name        string
		targets     []net.IP
		input, want string
	}{
		{"exact", []net.IP{net.ParseIP("2001:db8:0:0::1")}, "", "2001:db8::1"},
		{"one local DNS answer", []net.IP{net.ParseIP("192.0.2.2"), net.ParseIP("10.0.0.1")}, "", "10.0.0.1"},
		{"multiple matches", []net.IP{net.ParseIP("10.0.0.1"), net.ParseIP("2001:db8::1")}, "2\n", "2001:db8::1"},
		{"NAT", []net.IP{net.ParseIP("192.0.2.2")}, "1\n", "10.0.0.1"},
		{"DNS unavailable", nil, "2\n", "2001:db8::1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _, out := newTestInboundMgr(t, tc.input)
			out.Reset()
			got, err := m.chooseTLSListener(local, tc.targets)
			if err != nil || got != tc.want || (tc.input == "" && out.Len() != 0) || strings.Contains(out.String(), "127.0.0.1") {
				t.Fatalf("%q %v %s", got, err, out.String())
			}
		})
	}
}

func TestLegacyHysteriaUsers(t *testing.T) {
	m, s, _ := newTestInboundMgr(t, "bob\nfirst-password\nnew-password\n")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	hy, err := hysteria2.BuildHysteria("hy2", "::1", 16866, "alice", "first-password", "cert", "key", "::1", "", "")
	check(err)
	settings := jsonx.Map(hy, "settings")
	settings["users"] = settings["clients"]
	delete(settings, "clients")
	delete(jsonx.Map(hy, "streamSettings"), "hysteriaSettings")
	cfg, err := s.ReadConfig()
	check(err)
	cfg["inbounds"] = []any{hy}
	check(s.Commit(cfg, nil))
	check(m.AddClient("hy2"))
	check(m.RenameClient("hy2", "bob", "bobby"))
	check(m.RotateClientCredential("hy2", "bobby", true))
	updated, err := s.ReadConfig()
	check(err)
	_, inb := jsonx.FindInbound(updated, "hy2")
	users := jsonx.Slice(jsonx.Map(inb, "settings"), "users")
	if len(users) != 2 || jsonx.String(users[1].(map[string]any), "auth") == "new-password" {
		t.Fatal("legacy credential rotation failed")
	}
	check(m.DeleteClient("hy2", "bobby", true))
	after, err := s.ReadConfig()
	check(err)
	_, inb = jsonx.FindInbound(after, "hy2")
	if !jsonx.Equal(jsonx.Map(inb, "settings"), settings) {
		t.Fatal("original users changed")
	}
	settings["clients"] = []any{}
	if m.Protocols.UserCount(hy) != 0 {
		t.Fatal("explicit empty clients must override users")
	}
	settings["clients"] = nil
	if m.Protocols.UserCount(hy) != 1 {
		t.Fatal("null clients must fall back to users")
	}
	jsonx.Map(hy, "streamSettings")["hysteriaSettings"] = map[string]any{"version": 1}
	if err := s.ValidateSupportedCapabilities(cfg); err == nil || !strings.Contains(err.Error(), "hy2") {
		t.Fatal("expected tagged version error")
	}
}
