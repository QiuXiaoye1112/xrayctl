package hysteria2

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

func TestBuildNftBatch(t *testing.T) {
	rows := []HopEntry{
		{Tag: "hy4", Listen: "1.2.3.4", Range: "30000-31000", Target: 44444},
		{Tag: "hy6", Listen: "2001:db8::1", Range: "40000-41000", Target: 44445},
		{Tag: "hyany", Listen: "0.0.0.0", Range: "50000-50010", Target: 44446},
	}
	batch, err := BuildNftBatch(rows, true)
	if err != nil {
		t.Fatalf("BuildNftBatch: %v", err)
	}
	for _, want := range []string{
		"table inet xrayctl_hy2_hop",
		"delete table inet xrayctl_hy2_hop",
		"ip daddr 1.2.3.4 udp dport 30000-31000 dnat ip to 1.2.3.4:44444",
		"ip6 daddr 2001:0db8:0000:0000:0000:0000:0000:0001 udp dport 40000-41000 dnat ip6 to [2001:0db8:0000:0000:0000:0000:0000:0001]:44445",
		"udp dport 50000-50010 redirect to :44446",
	} {
		if !strings.Contains(batch, want) {
			t.Errorf("nft batch missing %q:\n%s", want, batch)
		}
	}
}

func TestConflictDetectionAndPickInternalPort(t *testing.T) {
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "etc")
	paths := &config.Paths{
		ConfigDir: cfgDir, ConfigFile: filepath.Join(cfgDir, "config.json"),
		MetaFile: filepath.Join(cfgDir, "xrayctl.meta.json"), LockFile: filepath.Join(dir, "lock"),
		TmpDir: dir, ServiceName: "xray", PlatformOverride: "systemd", Testing: true,
	}
	var out bytes.Buffer
	term := &ui.Terminal{Out: &out, Err: &out, NoColor: true}
	plat := platform.New(paths, firewallRunner{})
	extReg := extension.NewRegistry()
	reg := protocol.NewRegistry()
	reg.Register(NewProtocol())
	store := state.New(paths, plat, term, reg, extReg)
	mgr := New(paths, plat, store, term, reg, extReg)

	cfg := map[string]any{
		"inbounds": []any{
			map[string]any{"tag": "hy1", "listen": "0.0.0.0", "port": 35000, "protocol": "hysteria"},
		},
	}
	meta := map[string]any{
		"inbounds": map[string]any{
			"hy1": map[string]any{"hy2HopRange": "30000-40000"},
		},
	}
	if err := mgr.CheckConflicts("35000-45000", "hy2", "0.0.0.0", cfg, meta); err == nil {
		t.Fatal("expected overlap conflict error")
	}
	if err := mgr.CheckConflicts("41000-42000", "hy2", "0.0.0.0", cfg, meta); err != nil {
		t.Fatalf("unexpected conflict for disjoint range: %v", err)
	}
	port, err := mgr.PickInternalPort("41000-42000", "0.0.0.0", "hy2", cfg, meta)
	if err != nil || port < 1 || port > 65535 || (port >= 30000 && port <= 40000) || (port >= 41000 && port <= 42000) {
		t.Fatalf("PickInternalPort = (%d, %v)", port, err)
	}
}
