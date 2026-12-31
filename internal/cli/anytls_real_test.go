package cli

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/anytls"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	wire "github.com/sagernet/sing-anytls"
	M "github.com/sagernet/sing/common/metadata"
	"github.com/sagernet/sing/common/uot"
)

func anyTLSProbes(t *testing.T, a *App, in map[string]any, cert string, srv *httptest.Server, echo net.PacketConn, payload []byte, check func(error)) trafficProbes {
	ctx := t.Context()
	startFrontend := frontendStarter(t, a, anytls.Run, check)
	public, _ := jsonx.Int(in, "port")
	roots := x509.NewCertPool()
	pem, e := os.ReadFile(cert)
	check(e)
	if !roots.AppendCertsFromPEM(pem) {
		t.Fatal("certificate")
	}
	client := func(name string) *wire.Client {
		c, e := wire.NewClient(wire.ClientOptions{Password: "secret-" + name, DialOut: func(ctx context.Context) (net.Conn, error) {
			d := tls.Dialer{Config: &tls.Config{RootCAs: roots, ServerName: "any.test"}}
			return d.DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", public))
		}})
		check(e)
		t.Cleanup(func() { c.Close() })
		return c
	}
	tcp := func(c *wire.Client) bool {
		conn, e := c.DialContext(ctx, M.ParseSocksaddr(srv.Listener.Addr().String()))
		if e != nil {
			t.Log(e)
			return false
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		_, e = fmt.Fprint(conn, "GET / HTTP/1.0\r\nHost: any.test\r\n\r\n")
		if e != nil {
			return false
		}
		b, e := io.ReadAll(conn)
		t.Log("TCP", len(b), e)
		return bytes.HasSuffix(b, payload)
	}
	udp := func(c *wire.Client, connected bool) bool {
		stream, e := c.DialContext(ctx, uot.RequestDestination(uot.Version))
		if e != nil {
			t.Log(e)
			return false
		}
		defer stream.Close()
		stream.SetDeadline(time.Now().Add(2 * time.Second))
		req := uot.Request{IsConnect: connected, Destination: M.ParseSocksaddr(echo.LocalAddr().String())}
		if uot.WriteRequest(stream, req) != nil {
			return false
		}
		pc := uot.NewConn(stream, req)
		if _, e = pc.WriteTo(payload[:1024], echo.LocalAddr()); e != nil {
			return false
		}
		b := make([]byte, 1500)
		n, e := pc.Read(b)
		t.Log("UDP", n, e)
		return bytes.Equal(b[:n], payload[:1024])
	}

	var clients map[string]*wire.Client
	return trafficProbes{
		restart: func(tag string) {
			startFrontend(tag)
			clients = map[string]*wire.Client{"alice": client("alice"), "bob": client("bob"), "carol": client("alice")}
			if tcp(client("wrong")) {
				t.Fatal("accepted invalid password")
			}
		},
		tcp: func(name string) bool { return tcp(clients[name]) },
		udp: func(name string) bool { return udp(clients[name], name != "bob") },
	}
}

func frontendStarter(t *testing.T, a *App, run func(context.Context, *state.Store, string) error, check func(error)) func(string) {
	p, s := a.Paths, a.Store
	// Start the actual service entrypoint and wait for systemd-style readiness.
	socket := p.TmpDir + "/ready"
	ready, err := net.ListenPacket("unixgram", socket)
	check(err)
	t.Cleanup(func() { ready.Close() })
	t.Setenv("NOTIFY_SOCKET", socket)
	ctx := t.Context()
	var stopFrontend func()
	t.Cleanup(func() {
		if stopFrontend != nil {
			stopFrontend()
		}
	})
	startFrontend := func(tag string) {
		if stopFrontend != nil {
			stopFrontend()
			stopFrontend = nil
		}
		child, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- run(child, s, tag) }()
		stopFrontend = func() { cancel(); check(<-done) }
		// Match the service startup deadline, including per-user key derivation under -race.
		check(ready.SetReadDeadline(time.Now().Add(15 * time.Second)))
		msg := make([]byte, 32)
		size, _, err := ready.ReadFrom(msg)
		check(err)
		if string(msg[:size]) != "READY=1" {
			t.Fatal("missing readiness notification")
		}
	}
	return startFrontend
}
