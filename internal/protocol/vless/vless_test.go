package vless

import (
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
)

func TestBuilderMatchesFixture(t *testing.T) {
	stream := map[string]any{
		"network": "raw",
		"rawSettings": map[string]any{
			"acceptProxyProtocol": false,
			"header":              map[string]any{"type": "none"},
		},
		"security": "none",
	}
	gotVLESS := BuildVLESS("vless-node", "0.0.0.0", 443, "alice", stream, "123e4567-e89b-12d3-a456-426614174000")
	want, err := jsonx.ReadObject("../../../tests/fixtures/protocols/vless.json")
	if err != nil {
		t.Fatal(err)
	}
	if !jsonx.Equal(gotVLESS, want) {
		t.Fatalf("BuildVLESS mismatch:\ngot:  %#v\nwant: %#v", gotVLESS, want)
	}
}
