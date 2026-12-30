package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	httpproto "github.com/QiuXiaoye1112/xrayctl/internal/protocol/http"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/shadowsocks"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/socks"
	"github.com/QiuXiaoye1112/xrayctl/internal/traffic"
)

// Only the service manager is simulated. Each restart launches a new Xray
// process and all requests, counter queries and rule checks use loopback.
func TestRealScopedUserQuota(t *testing.T) {
	bin := os.Getenv("XRAYCTL_REAL_XRAY_BIN")
	if bin == "" {
		t.Skip("set XRAYCTL_REAL_XRAY_BIN to the scoped core")
	}
	t.Setenv("XRAY_BUF_SPLICE", "disable")
	a, out, stderr := newTestApp(t)
	p := a.Paths
	m := a.Traffic
	s := a.Store
	p.XrayBin = bin
	p.LogDir = p.TmpDir + "/log"
	p.TrafficNow = "2026-02-28 23:59:59"
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e, stderr.String(), out.String())
		}
	}
	port := func() int {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		check(e)
		defer l.Close()
		return l.Addr().(*net.TCPAddr).Port
	}
	h, k := port(), port()
	api := fmt.Sprintf("127.0.0.1:%d", port())
	hi, e := httpproto.BuildHTTP("http", "127.0.0.1", h, "shared", "secret")
	check(e)
	sk, e := socks.BuildSOCKS("socks", "127.0.0.1", k, "shared", "secret")
	check(e)
	check(s.EnsureConfig())
	cfg, e := m.PrepareConfig(map[string]any{"inbounds": []any{sk, hi}, "outbounds": []any{map[string]any{"protocol": "freedom", "tag": "direct"}}, "routing": map[string]any{"rules": []any{}}}, api)
	check(e)
	check(s.WriteConfigAtomic(cfg))
	check(m.InitFile())
	s.SetupRuntimeAccess = nil
	startRealCore(t, a, api, check)
	// Leave the upstream connection open after sending the response. With
	// splice, Xray can defer downlink accounting until the connection closes.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "4096")
		fmt.Fprint(w, strings.Repeat("x", 4096))
		w.(http.Flusher).Flush()
	}))
	defer srv.Close()
	req := func(scheme string, port int) bool {
		body, err := exec.Command("curl", "--max-time", "3", "-fsS", "--noproxy", "", "-x", fmt.Sprintf("%s://shared:secret@127.0.0.1:%d", scheme, port), srv.URL).Output()
		t.Log(scheme, len(body), err)
		return err == nil && string(body) == strings.Repeat("x", 4096)
	}
	if !req("http", h) {
		t.Fatal("http request failed")
	}

	user := func(tag, id string) map[string]any {
		doc, e := jsonx.ReadObject(p.TrafficFile)
		check(e)
		return jsonx.MapAt(doc, "inbounds", tag, "users", id)
	}
	used := func(tag string) int64 {
		v, _ := jsonx.Int64(jsonx.Map(user(tag, "shared"), "cycles"), p.TrafficNow[:7]+"-01 00:00:00")
		return v
	}
	check(m.CollectSerialized())
	n := used("http")
	if n < 8192 || used("socks") != 0 {
		t.Fatal("isolation", n, user("socks", "shared"), stderr.String())
	}
	check(m.CollectSerialized())
	if used("http") != n {
		t.Fatal("repeat sample")
	}
	t.Log("HTTP only, billed", n, "SOCKS 0, no double count")
	check(m.SetUserLimit("http", "shared", "0.000001", "15", "18:30"))
	v, _ := jsonx.Int64(jsonx.Map(user("http", "shared"), "limit"), "usedBytes")
	if v != n || req("http", h) || !req("socks5", k) {
		t.Fatal("quota", v, n, stderr.String())
	}
	t.Log("initial quota inherited month and blocked only HTTP")
	a.Term.In = strings.NewReader("2\n0\n")
	a.Term.IsTTY = true
	out.Reset()
	a.TrafficUserMenu()
	a.Term.IsTTY = false
	if !strings.Contains(out.String(), "重置：每月 15 日 18:30") {
		t.Error("menu", out.String())
	}
	migrate := s.TrafficMigrateRenamed
	failure := errors.New("simulated migration error")
	s.TrafficMigrateRenamed = func(_, _, _, _, _ string) error { return failure }
	before, e := s.ReadConfig()
	check(e)
	if e := a.Inbound.RenameClient("http", "shared", "alice"); !errors.Is(e, failure) {
		t.Fatal("migration", e, stderr.String())
	}
	after, e := s.ReadConfig()
	check(e)
	if !jsonx.Equal(before, after) || user("http", "shared") == nil || req("http", h) {
		t.Fatal("failed to preserve blocked account after rollback", stderr.String())
	}
	t.Log("migration rollback passed")
	s.TrafficMigrateRenamed = migrate
	check(a.Inbound.RenameClient("http", "shared", "alice"))
	if user("http", "alice") == nil || user("http", "shared") != nil {
		t.Fatal("migration failed")
	}
	check(a.Inbound.RenameClient("http", "alice", "shared"))
	check(a.Inbound.Rename("http", "moved"))
	cfg, e = s.ReadConfig()
	check(e)
	if !jsonx.Equal(cfg, traffic.BuildLimitConfig(cfg, jsonx.ReadObjectOrEmpty(p.TrafficFile), m.Inventory(cfg))) {
		t.Error("rule tags mismatch")
	}
	if req("http", h) || !req("socks5", k) {
		t.Fatal("rename isolation")
	}
	t.Log("rename isolation passed")
	check(m.CollectSerialized())
	p.TrafficNow = "2026-03-01 00:00:00"
	check(m.CollectSerialized())
	if used("socks") != 0 {
		t.Fatal("calendar reset")
	}
	t.Log("month reset passed")
	p.TrafficNow = "2026-03-15 18:29:59"
	check(m.Collect())
	if req("http", h) {
		t.Fatal("early unblock")
	}
	check(m.Collect())
	p.TrafficNow = "2026-03-15 18:30:00"
	check(m.Collect())
	if !req("http", h) {
		t.Fatal("failed to unblock", user("moved", "shared"))
	}
	t.Log("quota reset actually unblocked HTTP")
	if !req("socks5", k) {
		t.Fatal("socks request")
	}
	check(m.Collect())
	if used("socks") < 8192 {
		t.Fatal("SOCKS download missing before restart", user("socks", "shared"))
	}
	check(m.SetUserLimit("socks", "shared", "0.000001", "19", "00:00"))
	if req("http", h) || req("socks5", k) {
		t.Fatal("expected both blocked")
	}
	check(a.Inbound.DeleteClient("moved", "shared", true))
	if user("moved", "shared") != nil || user("socks", "shared") == nil || req("socks5", k) {
		t.Fatal("delete isolation")
	}
	t.Log("delete isolation passed")
	check(m.ResetUser("socks", "shared", true))
	if !req("socks5", k) {
		t.Fatal("reset failed to unblock SOCKS")
	}
	check(m.RemoveUserLimit("socks", "shared", true))
	if user("socks", "shared")["limit"] != nil {
		t.Fatal("limit retained")
	}
}

// Compare raw payload bytes with the core's user counters before applying the
// manager's two-leg multiplier. Neither fallback nor the relay is another user.
func TestRealSingleAccounting(t *testing.T) {
	bin := os.Getenv("XRAYCTL_REAL_XRAY_BIN")
	if bin == "" {
		t.Skip("set XRAYCTL_REAL_XRAY_BIN to the scoped core")
	}
	t.Setenv("XRAY_BUF_SPLICE", "disable")
	for _, mode := range []string{"fallback", "obfs"} {
		t.Run(mode, func(t *testing.T) {
			a, _, _ := newTestApp(t)
			a.Paths.XrayBin = bin
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			listener := func() net.Listener { l, e := net.Listen("tcp4", "127.0.0.1:0"); must(e); return l }
			free := func() int { l := listener(); defer l.Close(); return l.Addr().(*net.TCPAddr).Port }
			run := func(name string, cfg map[string]any, addr string) {
				cfg["log"] = map[string]any{"loglevel": "warning"}
				path := a.Paths.TmpDir + "/" + name + ".json"
				must(jsonx.WriteObjectAtomic(path, cfg, 0600))
				cmd := exec.Command(bin, "run", "-c", path)
				cmd.Stdout = os.Stderr
				cmd.Stderr = os.Stderr
				must(cmd.Start())
				t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
				for range 60 {
					c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
					if err == nil {
						c.Close()
						return
					}
					time.Sleep(50 * time.Millisecond)
				}
				t.Fatal("core did not start", name)
			}
			target := listener()
			defer target.Close()
			api := fmt.Sprintf("127.0.0.1:%d", free())
			proxy := free()
			host := "dual.test"
			cfg, err := jsonx.ReadObject("../../tests/fixtures/local-fallback.json")
			must(err)
			in, err := socks.BuildSOCKS("in", "127.0.0.1", proxy, "alice", "test")
			must(err)
			cfg["inbounds"] = []any{in}
			if mode == "obfs" {
				host = "127.0.0.1"
				backend := free()
				ss, err := shadowsocks.BuildShadowsocks("in", "127.0.0.1", backend, "alice", "tcp", "", "")
				must(err)
				// The pinned core blocks private SS destinations by default.
				local, err := jsonx.ReadObject("../../tests/fixtures/user-traffic/server.json")
				must(err)
				cfg = map[string]any{"inbounds": []any{ss}, "outbounds": local["outbounds"]}
				relay := listener()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				go func() { _ = shadowsocks.Serve(ctx, relay, backend, shadowsocks.RelayConfig{}) }()
				settings := jsonx.Map(ss, "settings")
				password := jsonx.String(settings, "password") + ":" + jsonx.String(jsonx.Slice(settings, "clients")[0].(map[string]any), "password")
				server := map[string]any{"address": "127.0.0.1", "port": relay.Addr().(*net.TCPAddr).Port, "method": shadowsocks.SS2022Method, "password": password}
				outbound := map[string]any{"protocol": "shadowsocks", "settings": map[string]any{"servers": []any{server}},
					"streamSettings": map[string]any{"network": "raw", "rawSettings": map[string]any{"header": map[string]any{"type": "http"}}}}
				run("client", map[string]any{"inbounds": []any{in}, "outbounds": []any{outbound}}, fmt.Sprintf("127.0.0.1:%d", proxy))
			}
			cfg, err = a.Traffic.PrepareConfig(cfg, api)
			must(err)
			run("server", cfg, api)
			const body = "accounting-test"
			response := "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: 15\r\n\r\n" + body
			type received struct {
				peer string
				size int
			}
			request := make(chan received, 1)
			go func() {
				c, e := target.Accept()
				if e != nil {
					return
				}
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				reader := bufio.NewReader(c)
				var header string
				for {
					line, e := reader.ReadString('\n')
					if e != nil {
						return
					}
					header += line
					if line == "\r\n" {
						break
					}
				}
				request <- received{c.RemoteAddr().(*net.TCPAddr).IP.String(), len(header)}
				_, _ = io.WriteString(c, response)
			}()
			url := fmt.Sprintf("http://%s:%d/", host, target.Addr().(*net.TCPAddr).Port)
			got, err := exec.Command("curl", "--max-time", "6", "--noproxy", "", "-fsS", "--socks5-hostname", fmt.Sprintf("127.0.0.1:%d", proxy), "--proxy-user", "alice:test", url).Output()
			must(err)
			if string(got) != body {
				t.Fatal(string(got))
			}
			req := <-request
			if mode == "fallback" && req.peer != "127.0.0.2" {
				t.Fatal("wrong source", req.peer)
			}
			inv := a.Traffic.Inventory(cfg)
			if len(inv) != 1 {
				t.Fatal(inv)
			}
			id := inv[0].StatID
			if id == "" {
				id = inv[0].ID
			}
			samples, err := a.Traffic.ReadSamples(api)
			must(err)
			if len(samples) != 1 || samples[id].Downlink != int64(len(response)) || samples[id].Uplink != int64(req.size) {
				t.Fatalf("want %d up, %d down; got %v", req.size, len(response), samples)
			}
		})
	}
}

func startRealCore(t *testing.T, a *App, api string, check func(error)) {
	t.Helper()
	p, s, m := a.Paths, a.Store, a.Traffic
	var proc *exec.Cmd
	stop := func() {
		if proc != nil {
			_ = proc.Process.Kill()
			_ = proc.Wait()
			proc = nil
		}
	}
	t.Cleanup(stop)
	t.Setenv("PATH", p.TmpDir+":"+os.Getenv("PATH"))
	start := func(bool) error {
		stop()
		proc = exec.Command(p.XrayBin, "run", "-config", p.ConfigFile)
		proc.Stdout = os.Stderr
		proc.Stderr = os.Stderr
		if err := proc.Start(); err != nil {
			proc = nil
			return err
		}
		check(os.WriteFile(p.TmpDir+"/systemctl", []byte(fmt.Sprintf("#!/bin/sh\necho %d\n", proc.Process.Pid)), 0700))
		for i := 0; i < 40; i++ {
			if _, e := m.ReadSamples(api); e == nil {
				return nil
			}
			time.Sleep(50 * time.Millisecond)
		}
		return errors.New("start failed")
	}
	s.RestartService = start
	s.IsServiceActive = func() bool { return proc != nil }
	check(start(false))
}
