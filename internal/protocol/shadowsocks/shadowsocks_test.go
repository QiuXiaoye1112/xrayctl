package shadowsocks

import (
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
)

func TestBuilderMatchesFixture(t *testing.T) {
	gotSS, err := BuildShadowsocks("ss2022-test", "127.0.0.1", 39082, "alice", "tcp,udp",
		"AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=",
		"0NHS09TV1tfY2drb3N3e3+Dh4uPk5ebn6Onq6+zt7u8=")
	if err != nil {
		t.Fatalf("BuildShadowsocks: %v", err)
	}
	want, err := jsonx.ReadObject("../../../tests/fixtures/protocols/shadowsocks.json")
	if err != nil {
		t.Fatal(err)
	}
	if !jsonx.Equal(gotSS, want) {
		t.Fatalf("BuildShadowsocks mismatch:\ngot:  %#v\nwant: %#v", gotSS, want)
	}
}

func TestSS2022GuardsAndValidation(t *testing.T) {
	ss := NewProtocol()
	key1, err := GenerateSS2022Key()
	if err != nil {
		t.Fatalf("GenerateSS2022Key: %v", err)
	}
	key2, err := GenerateSS2022Key()
	if err != nil {
		t.Fatalf("GenerateSS2022Key: %v", err)
	}
	// Duplicate server/client key rejected by ValidateInbound.
	dupInb, err := BuildShadowsocks("ss", "0.0.0.0", 8388, "alice", "tcp,udp", key1, key1)
	if err != nil {
		t.Fatalf("BuildShadowsocks(dup): %v", err)
	}
	if err := ss.ValidateInbound(dupInb); err == nil {
		t.Fatal("expected duplicate SS2022 key error from ValidateInbound")
	}
	inb, err := BuildShadowsocks("ss", "0.0.0.0", 8388, "alice", "tcp,udp", key1, key2)
	if err != nil {
		t.Fatalf("BuildShadowsocks: %v", err)
	}
	if err := ss.ValidateInbound(inb); err != nil {
		t.Fatalf("ValidateInbound: %v", err)
	}
	// Minimum 1 client guard.
	if err := ss.CanDeleteClient(inb, "alice"); err == nil {
		t.Fatal("expected SS2022 min-1-client delete guard error")
	}
}
