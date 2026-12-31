package cli

import (
	"encoding/base64"
	"net/url"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/tsubasa"
)

func TestTsubasaShareModes(t *testing.T) {
	a, out, _ := newTestApp(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err, out.String())
		}
	}
	check(a.Store.EnsureConfig())
	cfg, err := a.Store.ReadConfig()
	check(err)
	cfg["inbounds"] = []any{tsubasa.Build("node", "127.0.0.1", 18000, 19000, probeObject{"email": "用户", "auth": "password", "id": protocol.GenerateUUID("")})}
	check(a.Store.WriteConfigAtomic(cfg))
	check(a.Store.CommitMetadata(func(meta probeObject) error {
		meta["inbounds"] = probeObject{"node": probeObject{"host": "ts.example.org", "managed": true}}
		return nil
	}))
	a.Store.RestartService = func(bool) error { t.Fatal("unexpected restart"); return nil }
	a.Term.In = strings.NewReader("2\n1\n")
	for i, want := range []string{"", "look=quic&hello=browser", ""} {
		if i > 0 {
			check(a.Inbound.ModifyTransport("node"))
		}
		out.Reset()
		check(a.Share.PrintSubscription("node"))
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(out.String()))
		check(err)
		u, err := url.Parse(string(raw))
		check(err)
		if u.RawQuery != want || u.Host != "ts.example.org:18000" || u.Fragment != "node-用户" {
			t.Fatalf("unexpected mode %d: %s", i, u.RawQuery)
		}
		out.Reset()
		check(a.Share.PrintLinks("node", "用户"))
		if !strings.Contains(out.String(), string(raw)) {
			t.Fatal("link and subscription differ")
		}
	}
}
