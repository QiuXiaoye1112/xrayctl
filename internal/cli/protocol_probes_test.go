package cli

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/anytls"
	httpproto "github.com/QiuXiaoye1112/xrayctl/internal/protocol/http"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/hysteria2"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/naive"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/shadowsocks"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/socks"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/tsubasa"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/vless"
)

type probeObject = map[string]any

func trafficInbound(t *testing.T, id, tag string, port func() int, cert, key string, check func(error)) probeObject {
	const host = "127.0.0.1"
	public := port()
	var in probeObject
	for _, name := range []string{"alice", "bob"} {
		var next probeObject
		var err error
		password := "secret-" + name
		switch id {
		case "vless":
			next = vless.BuildVLESS(tag, host, public, name, probeObject{"network": "raw", "security": "none"}, protocol.GenerateUUID(""))
		case "tsubasa":
			next = tsubasa.Build(tag, host, public, port(), probeObject{"email": name, "auth": password, "id": protocol.GenerateUUID("")})
		case "anytls":
			next = anytls.Build(tag, host, public, port(), cert, key, "any.test", probeObject{"email": name, "auth": password, "id": protocol.GenerateUUID("")})
		case "naive":
			next = naive.Build(tag, host, public, port(), cert, key, "any.test", probeObject{"email": name, "auth": password, "id": protocol.GenerateUUID("")})
		case "shadowsocks":
			next, err = shadowsocks.BuildShadowsocks(tag, host, public, name, "tcp,udp", "", "")
		case "hysteria":
			next, err = hysteria2.BuildHysteria(tag, host, public, name, password, cert, key, "any.test", "", "")
		case "socks":
			next, err = socks.BuildSOCKS(tag, host, public, name, password)
		case "http":
			next, err = httpproto.BuildHTTP(tag, host, public, name, password)
		default:
			t.Fatalf("missing traffic acceptance fixture for registered protocol %q", id)
		}
		check(err)
		if in == nil {
			in = next
			continue
		}
		settings := jsonx.Map(in, "settings")
		for _, field := range []string{"clients", "accounts", "users"} {
			if users := jsonx.Slice(jsonx.Map(next, "settings"), field); len(users) > 0 {
				settings[field] = append(jsonx.Slice(settings, field), users...)
			}
		}
	}
	return in
}

// Start a fresh loopback client for each request. This prevents old QUIC or
// UDP sessions from obscuring the effect of a server restart or a rule change.
func coreProbes(t *testing.T, a *App, in probeObject, cert string, srv *httptest.Server, echo net.PacketConn, payload []byte, port func() int, check func(error)) trafficProbes {
	id := jsonx.String(in, "protocol")
	settings := jsonx.Map(in, "settings")
	const host = "127.0.0.1"
	public, _ := jsonx.Int(in, "port")
	password := func(name string) string {
		if name == "carol" {
			return "secret-alice"
		}
		return "secret-" + name
	}
	if id == "http" {
		return trafficProbes{tcp: func(name string) bool {
			proxy := fmt.Sprintf("http://%s:%s@127.0.0.1:%d", name, password(name), public)
			got, err := exec.Command("curl", "--max-time", "3", "-fsS", "--noproxy", "", "-x", proxy, srv.URL).Output()
			return err == nil && bytes.Equal(got, payload)
		}}
	}
	probe := func(name, network string) bool {
		server := probeObject{"address": host, "port": public}
		outbound := probeObject{"protocol": id, "settings": server}
		switch id {
		case "socks":
			server["users"] = []any{probeObject{"user": name, "pass": password(name)}}
			outbound["settings"] = probeObject{"servers": []any{server}}
		case "hysteria":
			server["version"] = 2
			outbound["streamSettings"] = probeObject{"network": "hysteria", "security": "tls", "hysteriaSettings": probeObject{"version": 2, "auth": password(name)}, "tlsSettings": probeObject{"serverName": "any.test", "alpn": []any{"h3"}, "certificates": []any{probeObject{"usage": "verify", "certificateFile": cert}}}}
		case "shadowsocks", "vless":
			index := 0
			if name == "bob" {
				index = 1
			}
			user := jsonx.Slice(settings, "clients")[index].(probeObject)
			if id == "vless" {
				server["id"] = user["id"]
				server["encryption"] = "none"
			} else {
				server["method"] = shadowsocks.SS2022Method
				server["password"] = jsonx.String(settings, "password") + ":" + jsonx.String(user, "password")
				outbound["settings"] = probeObject{"servers": []any{server}}
			}
		default:
			t.Fatalf("missing wire client for %q", id)
		}
		target := srv.Listener.Addr().(*net.TCPAddr).Port
		if network == "udp" {
			target = echo.LocalAddr().(*net.UDPAddr).Port
		}
		local := port()
		forward := probeObject{"listen": host, "port": local, "protocol": "dokodemo-door", "settings": probeObject{"address": host, "port": target, "network": network}}
		path := a.Paths.TmpDir + "/client.json"
		check(jsonx.WriteObjectAtomic(path, probeObject{"inbounds": []any{forward}, "outbounds": []any{outbound}}, 0600))
		cmd := exec.Command(a.Paths.XrayBin, "run", "-config", path)
		cmd.Stderr = os.Stderr
		cmd.Stdout = os.Stderr
		check(cmd.Start())
		defer func() { cmd.Process.Kill(); cmd.Wait() }()
		addr := fmt.Sprintf("127.0.0.1:%d", local)
		if network == "udp" {
			conn, err := net.Dial("udp4", addr)
			check(err)
			defer conn.Close()
			data := make([]byte, 2048)
			for i := 0; i < 20; i++ {
				conn.SetDeadline(time.Now().Add(2 * time.Second))
				_, err = conn.Write(payload[:1024])
				if err == nil {
					n, e := conn.Read(data)
					if e == nil {
						return bytes.Equal(data[:n], payload[:1024])
					}
					if ne, ok := e.(net.Error); ok && ne.Timeout() {
						return false
					}
				}
				time.Sleep(30 * time.Millisecond)
			}
			t.Fatal("UDP client did not start")
		}
		for i := 0; i < 50; i++ {
			conn, err := net.DialTimeout("tcp4", addr, time.Second)
			if err != nil {
				time.Sleep(30 * time.Millisecond)
				continue
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(4 * time.Second))
			req, err := http.NewRequest("GET", srv.URL, nil)
			check(err)
			req.Close = true
			check(req.Write(conn))
			resp, err := http.ReadResponse(bufio.NewReader(conn), req)
			if err != nil {
				return false
			}
			defer resp.Body.Close()
			b, err := io.ReadAll(resp.Body)
			return err == nil && bytes.Equal(b, payload)
		}
		t.Fatal("TCP client did not start")
		return false
	}
	return trafficProbes{tcp: func(name string) bool { return probe(name, "tcp") }, udp: func(name string) bool { return probe(name, "udp") }}
}
