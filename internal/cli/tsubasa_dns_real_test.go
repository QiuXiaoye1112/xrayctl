package cli

import (
	"bytes"
	"context"
	"encoding/hex"
	"net"
	"os"
	"testing"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/tsubasa"
	wire "github.com/QiuXiaoye1112/xrayctl/third_party/tsubasa"
)

// Rule-mode Android sends a raw IPv4 packet, with no preceding UDP OPEN.
// Redirect the public resolver to a local stub in Xray, never on the host.
func TestRealTsubasaRuleDNS(t *testing.T) {
	bin := os.Getenv("XRAYCTL_REAL_XRAY_BIN")
	if bin == "" {
		t.Skip("set XRAYCTL_REAL_XRAY_BIN")
	}
	for _, host := range []string{"127.0.0.1", "::1"} {
		t.Run(host, func(t *testing.T) {
			a, out, stderr := newTestApp(t)
			a.Paths.XrayBin = bin
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err, out.String(), stderr.String())
				}
			}
			udp, err := net.ListenPacket("udp", net.JoinHostPort(host, "0"))
			check(err)
			addr := udp.LocalAddr().(*net.UDPAddr)
			udp.Close()
			api, err := net.Listen("tcp4", "127.0.0.1:0")
			check(err)
			backend, err := net.Listen("tcp4", "127.0.0.1:0")
			check(err)
			in := tsubasa.Build("dns", host, addr.Port, backend.Addr().(*net.TCPAddr).Port, probeObject{"email": "alice", "auth": "dns-pass", "id": protocol.GenerateUUID("")})
			api.Close()
			backend.Close()
			stub, err := net.ListenPacket("udp4", "127.0.0.1:0")
			check(err)
			defer stub.Close()
			allow := probeObject{"action": "allow", "network": "udp", "ip": []any{"127.0.0.1/32"}}
			direct := probeObject{"protocol": "freedom", "tag": "direct", "settings": probeObject{"redirect": stub.LocalAddr().String(), "finalRules": []any{allow}}}
			check(a.Store.EnsureConfig())
			cfg, err := a.Traffic.PrepareConfig(probeObject{"inbounds": []any{in}, "outbounds": []any{direct}, "routing": probeObject{"rules": []any{}}}, api.Addr().String())
			check(err)
			check(a.Store.WriteConfigAtomic(cfg))
			cfg, err = a.Store.ReadConfig()
			check(err)
			check(a.Traffic.InitFile())
			a.Store.SetupRuntimeAccess = nil
			startRealCore(t, a, api.Addr().String(), check)
			frontendStarter(t, a, tsubasa.Run, check)("dns")
			incoming := make(chan []byte, 1)
			dial := func(context.Context) (net.PacketConn, net.Addr, error) {
				pc, e := net.ListenPacket("udp", net.JoinHostPort(host, "0"))
				return pc, addr, e
			}
			c, err := wire.NewClient(wire.Config{Password: "dns-pass", FEC: true, OnIPv4: func(_ string, p []byte, _ func([]byte) bool) {
				select {
				case incoming <- bytes.Clone(p):
				default:
				}
			}}, []wire.ServerDialer{{Dial: dial, Port: uint16(addr.Port)}})
			check(err)
			defer c.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			packet, err := hex.DecodeString("4500003c0157000040116d4e0a090002010101017e59003500283b49ab12010000010000000000000377777706676f6f676c6503636f6d0000010001")
			check(err)
			check(c.SendIPv4(ctx, packet))
			check(stub.SetReadDeadline(time.Now().Add(3 * time.Second)))
			b := make([]byte, 512)
			n, src, err := stub.ReadFrom(b)
			check(err)
			if !bytes.Equal(b[:n], packet[28:]) {
				t.Fatal("DNS query changed")
			}
			answer, err := hex.DecodeString("ab12818000010001000000000377777706676f6f676c6503636f6d0000010001c00c000100010000003c0004c0000201")
			check(err)
			_, err = stub.WriteTo(answer, src)
			check(err)
			expected, err := hex.DecodeString("4500004c0157000040116d3e010101010a09000200357e5900383857ab12818000010001000000000377777706676f6f676c6503636f6d0000010001c00c000100010000003c0004c0000201")
			check(err)
			select {
			case got := <-incoming:
				if !bytes.Equal(got, expected) {
					t.Fatalf("DNS reply %x, want %x", got, expected)
				}
			case <-ctx.Done():
				t.Fatal("raw DNS response timed out")
			}
			samples, err := a.Traffic.ReadSamples(api.Addr().String())
			check(err)
			key := a.Traffic.UserID(cfg, "dns", "alice")
			for _, item := range a.Traffic.Inventory(cfg) {
				if item.Label == "alice" && item.StatID != "" {
					key = item.StatID
				}
			}
			if sample := samples[key]; sample.Uplink == int64(len(packet)-28) && sample.Downlink == int64(len(answer)) {
				return
			}
			t.Fatalf("missing DNS accounting: %v", samples)
		})
	}
}
