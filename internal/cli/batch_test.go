package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
)

type noRead struct{ t *testing.T }

func (n noRead) Read([]byte) (int, error) { n.t.Fatal("unexpected stdin read"); return 0, nil }
func TestBatchWizard(t *testing.T) {
	ip := ""
	for _, a := range platform.DetectLocalIPs("inbound") {
		if !a.IsV6 && !strings.HasPrefix(a.IP, "127.") {
			ip = a.IP
			break
		}
	}
	if ip == "" {
		t.Skip("no non-loopback ipv4")
	}
	for _, proto := range []string{"naive", "anytls", "vless", "hy2", "ss2022", "tsubasa", "http", "socks5"} {
		t.Run(proto, func(t *testing.T) {
			a, out, diag := setupHy2HopApp(t, nil, nil)
			a.Inbound.AfterConfigChange = nil
			a.Term.In = noRead{t}
			c, k := writeTestCertPair(t, a.Paths.TmpDir, "node.invalid")
			args := []string{"inbound", "add", proto, "--tag", "node", "--address", ip, "--port", "39421", "--user", "alice"}
			switch proto {
			case "naive", "anytls", "hy2":
				args = append(args, "--cert-file", c, "--key-file", k)
			case "vless":
				args = append(args, "--network", "raw", "--security", "none")
			case "socks5", "http":
				a.Term.In = strings.NewReader("password\n")
				args = append(args, "--password-file", "-")
			}
			if a.Dispatch(args) != 0 {
				t.Fatalf("%s %s", diag, out)
			}
			cfg, _ := a.Store.ReadConfig()
			_, in := jsonx.FindInbound(cfg, "node")
			if in == nil {
				t.Fatal("missing inbound")
			}
			a.Term.In = noRead{t}
			if a.Dispatch([]string{"client", "add", "node", "bob"}) != 0 {
				t.Fatalf("%s %s", diag, out)
			}
			if a.Dispatch([]string{"inbound", "modify", "node", "--port", "39422"}) != 0 {
				t.Fatalf("%s %s", diag, out)
			}
			cfg, _ = a.Store.ReadConfig()
			_, in = jsonx.FindInbound(cfg, "node")
			if p, _ := jsonx.Int(in, "port"); p != 39422 {
				t.Fatal("wrong port", p)
			}
			out.Reset()
			if a.Dispatch([]string{"client", "list", "node", "--json"}) != 0 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "bob") || strings.Contains(out.String(), "password") {
				t.Fatal(out, diag)
			}
			if proto == "naive" {
				if a.Dispatch([]string{"cert", "import", "managed", c, k}) != 0 {
					t.Fatal(out, diag)
				}
				if a.Dispatch([]string{"inbound", "cert", "node", "managed", "--sni", "wrong.invalid"}) == 0 {
					t.Fatal("accepted unrelated sni")
				}
				if a.Dispatch([]string{"inbound", "cert", "node", "managed", "--sni", "node.invalid"}) != 0 {
					t.Fatal(out, diag)
				}
				if a.Dispatch([]string{"inbound", "website", "node", "http://example.org/path"}) == 0 {
					t.Fatal("accepted URL path")
				}
				if a.Dispatch([]string{"inbound", "camouflage", "node", "https://example.org", "--dry-run"}) != 0 {
					t.Fatal(out, diag)
				}
				out.Reset()
				if a.Dispatch([]string{"inbound", "website", "node", "show"}) != 0 || strings.TrimSpace(out.String()) != "builtin" {
					t.Fatal(out, diag)
				}

				for _, site := range []string{"https://example.org", "builtin"} {
					if a.Dispatch([]string{"inbound", "website", "node", site}) != 0 {
						t.Fatal(diag)
					}
					out.Reset()
					if a.Dispatch([]string{"inbound", "website", "node", "show"}) != 0 || strings.TrimSpace(out.String()) != site {
						t.Fatal(out, diag)
					}
				}
			}
			if proto == "tsubasa" || proto == "ss2022" {
				orig, _ := os.ReadFile(a.Paths.MetaFile)
				a.Inbound.EnsureObfsInstalled = func() error { t.Fatal("preview installed extension"); return nil }
				args := []string{"inbound", "transport", "node", "--dry-run"}
				if proto == "tsubasa" {
					args = append(args, "--mode", "quic")
				} else {
					args = append(args, "--obfs", "on", "--obfs-host", "example.com")
				}
				if a.Dispatch(args) != 0 {
					t.Fatal(out, diag)
				}
				after, _ := os.ReadFile(a.Paths.MetaFile)
				if !bytes.Equal(orig, after) {
					t.Fatal("preview wrote metadata")
				}
			}
			if proto == "hy2" {
				for _, value := range []string{"51000-52000", "off"} {
					if a.Dispatch([]string{"inbound", "hopping", "node", value}) != 0 {
						t.Fatal(out, diag)
					}
				}
			}
			if proto == "hy2" && a.Dispatch([]string{"inbound", "bandwidth", "node", "0", "80"}) != 0 {
				t.Fatal(diag)
			}
			if proto == "naive" {
				for _, cmd := range []string{
					"outbound template create docs",
					"outbound template add docs suffix example.org",
					"outbound template apply node docs direct",
					"outbound template bindings node",
					"outbound template unbind node docs",
					"outbound template user-apply node bob docs direct",
					"outbound template bindings node bob",
					"outbound template user-unbind node bob docs",
				} {
					out.Reset()
					diag.Reset()
					if a.Dispatch(strings.Fields(cmd)) != 0 {
						t.Fatalf("%s %s %s", cmd, out, diag)
					}
				}
			}
			if proto == "vless" && a.Dispatch([]string{"inbound", "transport", "node", "--security", "none", "--network", "ws", "--yes"}) != 0 {
				t.Fatal(diag)
			}
		})
	}
}
func TestBatchCommands(t *testing.T) {
	a, out, diag := setupHy2HopApp(t, nil, nil)
	a.Term.In = noRead{t}
	run := func(want bool, cmd string) {
		t.Helper()
		out.Reset()
		diag.Reset()
		if rc := a.Dispatch(strings.Fields(cmd)); (rc == 0) != want {
			t.Fatalf("%s rc=%d %s %s", cmd, rc, diag, out)
		}
	}
	run(true, "--version")
	before, _ := os.ReadFile(a.Paths.ConfigFile)
	run(true, "outbound add socks5 --tag test --address example.org --port 1080 --dry-run")
	if !strings.Contains(out.String(), "outbounds/test") {
		t.Fatal(out)
	}
	run(false, "inbound add --non-interactive")
	run(false, "inbound add naive --cert-file nowhere --non-interactive")
	run(false, "inbound modify unknown --port 111 --port 333")
	run(false, "inbound modify node 443")
	run(false, "outbound add socks --port 80 --user only --address localhost --tag test")
	run(false, "inbound add --json")
	if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), `"ok":false`) {
		t.Fatal(out)
	}
	run(true, "inbound website --help")
	if !strings.Contains(out.String(), "website") {
		t.Fatal(out)
	}
	run(false, "inbound modify unknown --bad 1")
	run(false, "outbound add http --tag test --address example.org --port 0")
	run(false, "outbound delete test --dry-run --yes")
	after, _ := os.ReadFile(a.Paths.ConfigFile)
	if !bytes.Equal(before, after) {
		t.Fatal("preview or rejected operation wrote config")
	}
	run(true, "outbound add socks5 --tag test --address example.org --port 1080")
	run(true, "outbound modify test --port 1081 --address example.net")
	cfg, _ := a.Store.ReadConfig()
	_, o := jsonx.FindOutbound(cfg, "test")
	if jsonx.String(jsonx.Map(o, "settings"), "address") != "example.net" {
		t.Fatal(o)
	}
	run(false, "outbound delete test --non-interactive")
	run(true, "outbound delete test --yes")
	run(true, "traffic default-reset 12 08:30")
	run(false, "traffic default-reset 32 22:30")
	run(false, "outbound template create invalid/name")
	run(true, "outbound template create office")
	run(true, "outbound template add office suffix example.org")
	run(true, "outbound template list --json")
	if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), "office") {
		t.Fatal(out)
	}
	run(true, "outbound template show office")
	if !strings.Contains(out.String(), "example.org") {
		t.Fatal(out)
	}
	run(true, "outbound template delete office --yes")
	run(true, "bbr status")
	run(false, "cert cloudflare set test@example.com --non-interactive")
	a.Paths.CloudflareINI = a.Paths.TmpDir + "/cf.ini"
	a.Term.In = strings.NewReader("superSecretKey\n")
	run(true, "cert cloudflare set test@example.com --key-stdin --json")
	if strings.Contains(out.String(), "superSecretKey") {
		t.Fatal("secret leaked")
	}
	run(true, "cert cloudflare status --json")
	run(true, "cert cloudflare delete --yes")
}
