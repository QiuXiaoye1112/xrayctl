package builtin

import "testing"

func TestMenuOrder(t *testing.T) {
	reg := NewRegistry()
	if got := reg.DisplayList(); got != "VLESS、AnyTLS、NaiveProxy、SS2022、Hysteria2、Tsubasa、SOCKS5、HTTP" {
		t.Fatalf("DisplayList = %q", got)
	}
	reg.Clear()
	if len(NewRegistry().All()) == 0 {
		t.Fatal("registries share mutable state")
	}
}
