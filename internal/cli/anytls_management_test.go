package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/anytls"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/naive"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/tsubasa"
)

func TestAnyTLSAndHopping(t *testing.T) {
	cert, key := writeTestCertPair(t, t.TempDir(), "example.test")
	const ip = "127.0.0.1"
	hy := mustBuildHy2(t, "hy", ip, 16866, cert, key)
	at := anytls.Build("at", ip, 35000, 20101, cert, key, "example.test", map[string]any{"email": "alice", "auth": "secret", "id": protocol.GenerateUUID("")})
	a, _, _ := setupHy2HopApp(t, []map[string]any{hy}, map[string]string{"hy": "30000-50000"})
	cfg, err := a.Store.ReadConfig()
	if err != nil {
		t.Fatal(err)
	}
	meta := a.Store.ReadMetaOrEmpty()
	if !a.Ext.PortReserved(35000, ip, "", cfg, meta) {
		t.Fatal("automatic selection did not reserve hop range")
	}
	network := a.Protocols.SocketNetwork(at)
	if network != "tcp" {
		t.Fatal(network)
	}
	a.Term.In = strings.NewReader("35000\n")
	port, err := a.Inbound.PromptPort(0, "", ip, network)
	if err != nil || port != 35000 {
		t.Fatal("manual TCP sharing rejected", port, err)
	}
	if a.Ext.ValidatePortConflict(35000, ip, "tcp,udp", "", cfg, meta) == nil {
		t.Fatal("UDP conflict accepted")
	}
	ts := tsubasa.Build("ts", ip, 35000, 20102, map[string]any{"email": "bob", "auth": "secret", "id": protocol.GenerateUUID("")})
	if a.Ext.ValidatePortConflict(35000, ip, a.Protocols.SocketNetwork(ts), "", cfg, meta) == nil {
		t.Fatal("Tsubasa overlaps hopping range")
	}
	cfg["inbounds"] = []any{ts}
	if a.Hy2.CheckConflicts("30000-50000", "hy", ip, cfg, nil) == nil {
		t.Fatal("hopping range overlaps Tsubasa")
	}
	cfg["inbounds"] = []any{at}
	if err := a.Hy2.CheckConflicts("30000-50000", "hy", ip, cfg, nil); err != nil {
		t.Fatal("reverse order", err)
	}
	if a.Ext.ValidatePortConflict(20101, ip, "tcp", "", cfg, nil) == nil {
		t.Fatal("backend port not reserved")
	}
}

func TestNaiveClientLifecycle(t *testing.T)   { testFrontendClientLifecycle(t, "naive") }
func TestAnyTLSClientLifecycle(t *testing.T)  { testFrontendClientLifecycle(t, "anytls") }
func TestTsubasaClientLifecycle(t *testing.T) { testFrontendClientLifecycle(t, "tsubasa") }

func testFrontendClientLifecycle(t *testing.T, scheme string) {
	a, out, stderr := setupHy2HopApp(t, nil, nil)
	a.Inbound.AfterConfigChange = nil
	a.Platform.Runner = fixedSocketsRunner{}
	cert, key := writeTestCertPair(t, a.Paths.TmpDir, "example.test")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err, out.String(), stderr.String())
		}
	}
	cfg, err := a.Store.ReadConfig()
	check(err)
	first := map[string]any{"email": "alice", "auth": "one", "id": protocol.GenerateUUID("")}
	if scheme == "tsubasa" {
		cfg["inbounds"] = []any{tsubasa.Build("node", "127.0.0.1", 35000, 20101, first)}
	} else {
		build := anytls.Build
		if scheme == "naive" {
			build = naive.Build
		}
		cfg["inbounds"] = []any{build("node", "127.0.0.1", 35000, 20101, cert, key, "example.test", first)}
	}
	cfg, err = a.Traffic.PrepareConfig(cfg, "127.0.0.1:19005")
	check(err)
	check(a.Store.CommitInboundSet(cfg, "node", "example.test", nil))
	unit := func(tag string) bool {
		_, e := os.Stat(filepath.Join(a.Paths.SystemdUnitDir, "xrayctl-"+scheme+"-"+tag+".service"))
		return e == nil
	}
	if !unit("node") {
		t.Fatal("missing unit")
	}
	a.Term.In = strings.NewReader("bob\none\ntwo\n")
	check(a.Inbound.AddClient("node"))
	cfg, err = a.Store.ReadConfig()
	check(err)
	id := a.Traffic.UserID(cfg, "node", "bob")
	if id == "" || id == a.Traffic.UserID(cfg, "node", "alice") {
		t.Fatal("ambiguous user")
	}
	check(a.Inbound.RenameClient("node", "bob", "测试用户"))
	check(a.Inbound.RotateClientCredential("node", "测试用户", true))
	cfg, err = a.Store.ReadConfig()
	check(err)
	if a.Traffic.UserID(cfg, "node", "测试用户") != id {
		t.Fatal("identity changed")
	}
	out.Reset()
	check(a.Share.PrintLinks("node", "测试用户"))
	linkScheme := scheme
	if scheme == "naive" {
		linkScheme = "naive+https"
	}
	if !strings.Contains(out.String(), linkScheme+"://") || strings.Contains(out.String(), "two@") || strings.Contains(out.String(), "one@") {
		t.Fatal("stale or unfiltered share")
	}
	check(a.Inbound.DeleteClient("node", "测试用户", true))
	if a.Inbound.ClientLabelExists("node", "测试用户") || !a.Inbound.ClientLabelExists("node", "alice") {
		t.Fatal("wrong user removed")
	}
	check(a.Inbound.Rename("node", "moved"))
	if unit("node") || !unit("moved") {
		t.Fatal("service rename")
	}
	check(a.Inbound.Delete("moved", true))
	if unit("moved") {
		t.Fatal("service left behind")
	}
}
