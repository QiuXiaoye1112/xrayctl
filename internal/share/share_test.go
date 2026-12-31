package share

import (
	"bytes"
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/inbound"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/builtin"
	httpproto "github.com/QiuXiaoye1112/xrayctl/internal/protocol/http"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/hysteria2"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/shadowsocks"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/socks"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/tsubasa"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/vless"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

func TestShareLinksAllProtocolsAndSubscription(t *testing.T) {
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "etc")
	paths := &config.Paths{
		ConfigDir: cfgDir, ConfigFile: filepath.Join(cfgDir, "config.json"),
		MetaFile: filepath.Join(cfgDir, "xrayctl.meta.json"), LockFile: filepath.Join(dir, "lock"),
		LogDir: filepath.Join(dir, "log"), TmpDir: dir, ServiceName: "xray", PlatformOverride: "systemd", Testing: true,
	}
	var out bytes.Buffer
	term := &ui.Terminal{Out: &out, Err: &out, NoColor: true}
	plat := platform.New(paths, nil)
	extReg := extension.NewRegistry()
	store := state.New(paths, plat, term, builtin.NewRegistry(), extReg)
	inbMgr := inbound.New(paths, plat, store, term, store.Protocols, extReg)
	gen := New(paths, store, inbMgr, term, store.Protocols)
	gen.HopRangeForTag = func(tag string) string {
		if tag == "hy" {
			return "30000-31000"
		}
		return ""
	}
	if err := store.EnsureConfig(); err != nil {
		t.Fatal(err)
	}

	k1, _ := shadowsocks.GenerateSS2022Key()
	k2, _ := shadowsocks.GenerateSS2022Key()
	vl := vless.BuildVLESS("vl", "::", 443, "alice", map[string]any{"network": "raw", "security": "none"}, "123e4567-e89b-12d3-a456-426614174000")
	ss, _ := shadowsocks.BuildShadowsocks("ss", "127.0.0.1", 18388, "alice", "tcp", k1, k2)
	hy, _ := hysteria2.BuildHysteria("hy", "0.0.0.0", 44444, "alice", "hypw", "/tmp/c.pem", "/tmp/k.pem", "hy.example.com", "50", "100")
	ts := tsubasa.Build("ts", "::", 46000, 17890, map[string]any{"email": "测试", "auth": "ts-secret", "id": "123e4567-e89b-12d3-a456-426614174010"})
	sk, _ := socks.BuildSOCKS("sk", "0.0.0.0", 1080, "alice", "skpw")
	ht, _ := httpproto.BuildHTTP("ht", "0.0.0.0", 8080, "alice", "htpw")

	cfg, _ := store.ReadConfig()
	cfg["inbounds"] = []any{vl, ss, hy, ts, sk, ht}
	if err := store.WriteConfigAtomic(cfg); err != nil {
		t.Fatal(err)
	}
	meta := store.ReadMetaOrEmpty()
	meta["inbounds"] = map[string]any{
		"vl": map[string]any{"host": "2001:db8::1"},
		"ss": map[string]any{
			"host": "ss.example.com",
			"obfs": shadowsocks.BuildObfsMeta("ss", "bing.com", "0.0.0.0", 8388, 18388, true),
		},
		"hy": map[string]any{"host": "hy.example.com", "hy2HopRange": "30000-31000"},
		"ts": map[string]any{"host": "ts.example.com"},
		"sk": map[string]any{"host": "1.2.3.4"},
		"ht": map[string]any{"host": "1.2.3.4"},
	}
	if err := store.WriteMetaAtomic(meta); err != nil {
		t.Fatal(err)
	}

	checks := map[string]string{
		"vl": "vless://123e4567-e89b-12d3-a456-426614174000@[2001:db8::1]:443",
		"ss": "plugin=obfs-local",
		"hy": "hy.example.com:30000-31000?sni=hy.example.com",
		"ts": "tsubasa://ts-secret@ts.example.com:46000",
		"sk": "socks5://",
		"ht": "http://",
	}
	for tag, want := range checks {
		out.Reset()
		if err := gen.PrintLinks(tag, ""); err != nil {
			t.Fatalf("PrintLinks(%s): %v", tag, err)
		}
		if !strings.Contains(out.String(), want) {
			t.Errorf("PrintLinks(%s) missing %q:\n%s", tag, want, out.String())
		}
	}

	out.Reset()
	if err := gen.PrintSubscription(""); err != nil {
		t.Fatalf("PrintSubscription: %v", err)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(out.String()))
	if err != nil || !strings.Contains(string(decoded), "vless://") || !strings.Contains(string(decoded), checks["ts"]) || strings.Contains(string(decoded), "17890") {
		t.Fatalf("invalid base64 subscription: %q (%v)", out.String(), err)
	}
}
