package socks

import (
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
)

func TestBuilderMatchesFixture(t *testing.T) {
	gotSOCKS, err := BuildSOCKS("socks-node", "0.0.0.0", 443, "alice", "fixed-password")
	if err != nil {
		t.Fatalf("BuildSOCKS: %v", err)
	}
	want, err := jsonx.ReadObject("../../../tests/fixtures/protocols/socks.json")
	if err != nil {
		t.Fatal(err)
	}
	if !jsonx.Equal(gotSOCKS, want) {
		t.Fatalf("BuildSOCKS mismatch:\ngot:  %#v\nwant: %#v", gotSOCKS, want)
	}
}
