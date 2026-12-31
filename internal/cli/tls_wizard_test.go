package cli

import (
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
)

func TestManagedTLSWizard(t *testing.T) {
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl required to generate certificate")
	}
	for _, tc := range []struct{ protocol, host, input string }{
		{"anytls", "127.0.0.1", "2\ny\ntest\n\nalice\npassword\n"},
		{"naive", "127.0.0.1", "3\ny\ntest\n\n1\nalice\npassword\n"},
		{"naive-proxy", "127.0.0.1", "3\ny\ntest\n\n2\nfile:///tmp\nhttps://www.example.com\nalice\npassword\n"},
		{"vless", "127.0.0.1", "1\n2\n1\ny\ntest\n\nalice\n"},
		{"hysteria2", "::1", "5\ny\ntest\n1\n\nalice\npassword\n\n\n"},
		{"hysteria2-hopping", "::1", "5\ny\ntest\n2\n\n\nalice\npassword\n\n\n"},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			if tc.host == "::1" {
				conn, err := net.ListenPacket("udp6", "[::1]:0")
				if err != nil {
					t.Skip("IPv6 unavailable")
				}
				conn.Close()
			}
			proxy := tc.protocol == "naive-proxy"
			isNaive := tc.protocol == "naive" || proxy
			app, out, stderr := newTestApp(t)
			app.Hy2.Platform = platform.New(app.Paths, stubRunner{}) // Isolate firewall probes from the real Xray config check.
			app.Paths.LogDir = t.TempDir()
			if tc.protocol == "anytls" || isNaive {
				app.Paths.SystemdUnitDir = t.TempDir()
				app.Paths.QuickCommand = "/usr/local/sbin/xrayctl"
				app.Store.Platform = platform.New(app.Paths, stubRunner{})
			}
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatalf("%v\n%s\n%s", err, out.String(), stderr.String())
				}
			}
			check(app.Store.EnsureConfig())
			check(os.MkdirAll(app.Paths.CertDir, 0700))
			base := filepath.Join(app.Paths.CertDir, "managed")
			cmd := exec.Command("openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes", "-keyout", base+".key", "-out", base+".crt", "-subj", "/CN=ignored.example.com", "-addext", "subjectAltName=IP:"+tc.host)
			if msg, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, msg)
			}
			check(app.Store.MetaCertSet("managed", tc.host, "managed", "import", "", false))
			app.Term.In = strings.NewReader(tc.input)
			res, err := app.Inbound.BuildInbound()
			check(err)
			if isNaive {
				_, menu, found := strings.Cut(out.String(), "[4/5] 网站设置")
				want := ""
				if proxy {
					want = "https://www.example.com"
				}
				menu, _, userStep := strings.Cut(menu, "[5/5] 创建初始访问用户")
				if !found || !userStep || strings.Contains(menu, "返回") || strings.Contains(menu, "网站后端地址") != proxy || jsonx.String(jsonx.Map(res.Inbound, "streamSettings"), "websiteUpstream") != want {
					t.Fatal(out.String())
				}
			}
			if got, _, _ := strings.Cut(out.String(), "[4/5] 网站设置"); strings.Count(got, tc.host) != 1 || strings.Count(got, "信息 · ") != 1 || !strings.Contains(got, "managed.crt") {
				t.Fatalf("expected a single listener and certificate notice: %s", got)
			}
			if res.Host != tc.host || jsonx.String(res.Inbound, "listen") != res.Host || jsonx.String(jsonx.MapAt(res.Inbound, "streamSettings", "tlsSettings"), "serverName") != res.Host {
				t.Fatal(out.String())
			}
			cfg, err := app.Store.ReadConfig()
			check(err)
			cfg["inbounds"] = []any{res.Inbound}
			delete(cfg, "routing") // Avoid depending on an external geoip.dat in this TLS test.
			app.Store.IsServiceActive = nil
			app.Store.SetupRuntimeAccess = nil
			app.Store.RestartService = nil
			if bin := os.Getenv("XRAYCTL_REAL_XRAY_BIN"); bin != "" {
				app.Paths.XrayBin = bin
			}
			if tc.protocol == "hysteria2-hopping" {
				if jsonx.String(jsonx.Map(res.MetaPatch, "hysteria2PortHopping"), "range") != "30000-50000" {
					t.Fatal("missing hop range")
				}
				check(app.Store.ValidateCandidate(cfg))
				legacy := jsonx.Clone(res.Inbound)
				legacy["tag"] = "hy2"
				legacy["port"] = 16866
				delete(jsonx.Map(legacy, "streamSettings"), "hysteriaSettings")
				settings := jsonx.Map(legacy, "settings")
				delete(settings, "clients")
				settings["users"] = []any{map[string]any{"auth": "old-secret", "email": "old-user"}}
				cfg["inbounds"] = []any{legacy, res.Inbound}
				cfg, err = app.Store.PrepareCandidateWithUserStats(cfg)
				check(err)
				check(app.Store.ValidateCandidate(cfg))
				if app.Protocols.UserCount(legacy) != 1 || len(app.Traffic.Inventory(cfg)) != 2 {
					t.Fatal("lost user")
				}
				return
			}
			check(app.Store.CommitInboundSet(cfg, "test", res.Host, res.MetaPatch))
			check(app.Share.PrintLinks("test", ""))
			if !strings.Contains(out.String(), "@"+net.JoinHostPort(tc.host, "")) || (!isNaive && !strings.Contains(out.String(), "sni="+url.QueryEscape(tc.host))) || (isNaive && !strings.Contains(out.String(), "naive+https://alice:password@")) {
				t.Fatal(out.String())
			}
		})
	}
}
