package hysteria2

import (
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
)

func TestBuilderAndALPN(t *testing.T) {
	reg := protocol.NewRegistry()
	reg.Register(NewProtocol())
	gotHy2, err := BuildHysteria("hy2-node", "0.0.0.0", 443, "alice", "pw-1", "/tmp/c.pem", "/tmp/k.pem", "example.com", "50", "200")
	if err != nil {
		t.Fatalf("BuildHysteria: %v", err)
	}
	if err := reg.ValidateInbound(gotHy2); err != nil {
		t.Fatalf("ValidateInbound(hy2): %v", err)
	}
	alpn := reg.TLSALPN("hysteria", "quic")
	if len(alpn) != 1 || alpn[0] != "h3" {
		t.Fatalf("Hysteria2 ALPN = %v, want [h3]", alpn)
	}
}
