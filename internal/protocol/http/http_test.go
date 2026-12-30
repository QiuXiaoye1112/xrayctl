package http

import (
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
)

func TestBuilderMatchesFixture(t *testing.T) {
	gotHTTP, err := BuildHTTP("http-node", "0.0.0.0", 443, "alice", "fixed-password")
	if err != nil {
		t.Fatalf("BuildHTTP: %v", err)
	}
	want, err := jsonx.ReadObject("../../../tests/fixtures/protocols/http.json")
	if err != nil {
		t.Fatal(err)
	}
	if !jsonx.Equal(gotHTTP, want) {
		t.Fatalf("BuildHTTP mismatch:\ngot:  %#v\nwant: %#v", gotHTTP, want)
	}
}
