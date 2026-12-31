package cli

import (
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/naive"
)

func TestNaiveWebsiteMenu(t *testing.T) {
	a, out, stderr := setupHy2HopApp(t, nil, nil)
	a.Platform.Runner = fixedSocketsRunner{}
	cert, key := writeTestCertPair(t, a.Paths.TmpDir, "example.test")
	tag := "node"
	node := naive.Build(tag, "127.0.0.1", 35000, 20101, cert, key, "example.test", map[string]any{"email": "alice", "auth": "one", "id": protocol.GenerateUUID("")})
	cfg, err := a.Store.ReadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg["inbounds"] = []any{node}
	cfg, err = a.Traffic.PrepareConfig(cfg, "127.0.0.1:19005")
	if err != nil {
		t.Fatal(err)
	}
	if err = a.Store.CommitInboundSet(cfg, tag, "example.test", nil); err != nil {
		t.Fatal(err)
	}
	const addr = "http://127.0.0.1:8080"
	a.Term.In = strings.NewReader("4\n2\n" + addr + "\n0\n4\n2\nfile:///tmp\n0\n4\n1\n0\n")
	for _, want := range []string{addr, addr, ""} {
		a.ModifyInboundMenu(&tag, naive.NewProtocol())
		cfg, err = a.Store.ReadConfig()
		if err != nil {
			t.Fatal(err)
		}
		_, in := jsonx.FindInbound(cfg, tag)
		if got := jsonx.String(jsonx.Map(in, "streamSettings"), "websiteUpstream"); got != want {
			t.Fatal(got, out.String(), stderr.String())
		}
	}
}
