package cli

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/tsubasa"
	wire "github.com/metacubex/mihomo/transport/tsubasa"
)

func tsubasaProbes(t *testing.T, a *App, in probeObject, srv *httptest.Server, echo net.PacketConn, payload []byte, check func(error)) trafficProbes {
	start := frontendStarter(t, a, tsubasa.Run, check)
	port, _ := jsonx.Int(in, "port")
	dial := func(ctx context.Context) (net.PacketConn, net.Addr, error) {
		pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
		return pc, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}, err
	}
	// Exercise the two client formats on successive frontend starts.
	modes := []wire.Config{{}, {Look: "quic", TwoKeys: true}}
	round := -1
	var users map[string]*wire.Client
	client := func(name string) *wire.Client {
		if name == "carol" {
			name = "alice"
		}
		if c := users[name]; c != nil {
			return c
		}
		opts := modes[round%len(modes)]
		opts.Password = "secret-" + name
		c, e := wire.NewClient(opts, []wire.ServerDialer{{Dial: dial, Port: uint16(port)}})
		check(e)
		t.Cleanup(func() { c.Close() })
		users[name] = c
		return c
	}
	tcp := func(name string) bool {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		c, err := client(name).DialContext(ctx, "tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Log(err)
			return false
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err = io.WriteString(c, "GET / HTTP/1.0\r\nHost: test\r\n\r\n"); err != nil {
			return false
		}
		b, err := io.ReadAll(c)
		t.Log("TCP", len(b), err)
		return bytes.HasSuffix(b, payload)
	}
	return trafficProbes{
		restart: func(tag string) {
			for _, c := range users {
				c.Close()
			}
			round++
			start(tag)
			users = map[string]*wire.Client{}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if c, err := client("wrong").DialContext(ctx, "tcp", srv.Listener.Addr().String()); err == nil {
				c.Close()
				t.Fatal("accepted invalid password")
			}
		},
		tcp: tcp,
		udp: func(name string) bool {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			c, err := client(name).DialContext(ctx, "udp", echo.LocalAddr().String())
			if err != nil {
				t.Log(err)
				return false
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(2 * time.Second))
			// Keep the accounting fixture's 1024 bytes while checking that
			// two unequal datagrams survive the same XUDP association.
			for _, piece := range [][]byte{payload[:257], payload[257:1024]} {
				if _, err = c.Write(piece); err != nil {
					return false
				}
				b, err := c.ReadDatagram()
				t.Log("UDP", len(b), err)
				if err != nil || !bytes.Equal(b, piece) {
					return false
				}
			}
			return true
		},
	}
}
