package cli

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/inbound"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/hysteria2"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/traffic"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

type stubRunner struct{}

func (stubRunner) Run(context.Context, string, ...string) (platform.CmdResult, error) {
	return platform.CmdResult{}, nil
}

func (stubRunner) LookPath(file string) (string, error) {
	if file == "nft" {
		return "/usr/sbin/nft", nil
	}
	return "", os.ErrNotExist
}

// Keep simulated hopping checks independent of live UDP sockets in /proc.
type fixedSocketsRunner struct{ stubRunner }

func (r fixedSocketsRunner) LookPath(name string) (string, error) {
	if name == "ss" {
		return name, nil
	}
	return r.stubRunner.LookPath(name)
}
func (r fixedSocketsRunner) Run(ctx context.Context, name string, args ...string) (platform.CmdResult, error) {
	if name == "ss" {
		return platform.CmdResult{Stdout: "tcp LISTEN 0 128 127.0.0.1:8080 0.0.0.0:*\n"}, nil
	}
	return r.stubRunner.Run(ctx, name, args...)
}

func writeTestCertPair(t *testing.T, dir, name string) (string, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     []string{name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	cPath := filepath.Join(dir, name+".crt")
	kPath := filepath.Join(dir, name+".key")
	if err := os.WriteFile(cPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		t.Fatal(err)
	}
	kDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return cPath, kPath
}

func setupHy2HopApp(t *testing.T, inbounds []map[string]any, hopRanges map[string]string) (*App, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "etc")
	paths := &config.Paths{
		ConfigDir: cfgDir, ConfigFile: filepath.Join(cfgDir, "config.json"),
		MetaFile: filepath.Join(cfgDir, "xrayctl.meta.json"), CertDir: filepath.Join(cfgDir, "certs"),
		BackupDir: filepath.Join(dir, "backup"), BackupOwnershipFile: filepath.Join(dir, "backup", ".xrayctl-owned"),
		TrafficFile: filepath.Join(dir, "lib", "traffic.json"), TrafficLock: filepath.Join(dir, "traffic.lock"),
		LockFile: filepath.Join(dir, "lock"), LogDir: filepath.Join(dir, "log"), TmpDir: dir,
		XrayBin: filepath.Join(dir, "no-xray"), QuickCommand: filepath.Join(dir, "xrayctl"),
		QuickSymlink: filepath.Join(dir, "bin", "xrayctl"), SystemdUnitDir: filepath.Join(dir, "systemd"),
		OpenRCInitDir: filepath.Join(dir, "init.d"), ServiceName: "xray", PlatformOverride: "systemd", Testing: true,
	}
	var out, errBuf bytes.Buffer
	term := &ui.Terminal{In: strings.NewReader(""), Out: &out, Err: &errBuf, NoColor: true}
	app := NewApp(paths, platform.New(paths, fixedSocketsRunner{}), term)
	app.Store.SetupRuntimeAccess = nil
	app.Store.IsServiceActive = nil
	app.Store.RestartService = nil
	if err := app.Store.WriteDefaultConfig(); err != nil {
		t.Fatal(err)
	}
	cfg, _ := app.Store.ReadConfig()
	list := make([]any, 0, len(inbounds))
	for _, inb := range inbounds {
		list = append(list, inb)
	}
	cfg["inbounds"] = list
	if err := app.Store.WriteConfigAtomic(cfg); err != nil {
		t.Fatal(err)
	}
	meta := app.Store.ReadMetaOrEmpty()
	inbMeta := map[string]any{}
	for tag, rng := range hopRanges {
		inbMeta[tag] = map[string]any{
			"hysteria2PortHopping": map[string]any{"enabled": true, "range": rng},
		}
	}
	meta["inbounds"] = inbMeta
	if err := app.Store.WriteMetaAtomic(meta); err != nil {
		t.Fatal(err)
	}
	return app, &out, &errBuf
}

func mustBuildHy2(t *testing.T, tag, listen string, port int, certPath, keyPath string) map[string]any {
	t.Helper()
	inb, err := hysteria2.BuildHysteria(tag, listen, port, "alice", "pw-"+tag, certPath, keyPath, "example.com", "", "")
	if err != nil {
		t.Fatal(err)
	}
	return inb
}

func TestInteractiveRetryFlows(t *testing.T) {
	t.Run("hysteria2_prompt_hopping_retry", func(t *testing.T) {
		c, k := writeTestCertPair(t, t.TempDir(), "example.com")
		app, out, errBuf := setupHy2HopApp(t,
			[]map[string]any{mustBuildHy2(t, "hy2", "2001:db8::1", 24444, c, k)},
			map[string]string{"hy2": "30000-50000"},
		)
		// Overlap -> retry with valid range -> manual port inside range -> valid port.
		app.Term.In = strings.NewReader("30000-50000\n51000-52000\n51500\n24445\n")
		port, hopRange, enabled, err := app.Hy2.PromptHopping("hy2-new", "2001:db8::1")
		if err != nil || !enabled || hopRange != "51000-52000" || port != 24445 {
			t.Fatalf("got (%d, %q, %v, %v)\nout:\n%s\nerr:\n%s", port, hopRange, enabled, err, out.String(), errBuf.String())
		}
		if !strings.Contains(out.String(), "重叠") || !strings.Contains(out.String(), "内部监听端口不能落在此地址的跳跃范围内") {
			t.Fatalf("missing retry warnings:\n%s", out.String())
		}
		if strings.Contains(errBuf.String(), "错误 ·") {
			t.Fatalf("unexpected error output:\n%s", errBuf.String())
		}
	})

	t.Run("hysteria2_configure_hopping_retry", func(t *testing.T) {
		c, k := writeTestCertPair(t, t.TempDir(), "example.com")
		app, out, errBuf := setupHy2HopApp(t,
			[]map[string]any{
				mustBuildHy2(t, "hy1", "127.0.0.1", 24444, c, k),
				mustBuildHy2(t, "hy2", "127.0.0.1", 24445, c, k),
			},
			map[string]string{"hy1": "30000-40000", "hy2": "41000-42000"},
		)
		// Invalid menu option -> 1 (modify) -> overlap with hy1 -> valid range.
		app.Term.In = strings.NewReader("9\n1\n30000-35000\n43000-44000\n")
		if err := app.Hy2.ConfigureHopping("hy2", false); err != nil {
			t.Fatalf("ConfigureHopping: %v\nout:\n%s\nerr:\n%s", err, out.String(), errBuf.String())
		}
		if !strings.Contains(out.String(), "无效选项") || !strings.Contains(out.String(), "重叠") {
			t.Fatalf("missing retry warnings:\n%s", out.String())
		}
		got := jsonx.String(jsonx.Map(jsonx.InboundMeta(app.Store.ReadMetaOrEmpty(), "hy2"), "hysteria2PortHopping"), "range")
		if got != "43000-44000" {
			t.Fatalf("range = %q, want 43000-44000", got)
		}
	})

	t.Run("inbound_modify_port_hy2_hop_retry", func(t *testing.T) {
		c, k := writeTestCertPair(t, t.TempDir(), "example.com")
		app, out, errBuf := setupHy2HopApp(t,
			[]map[string]any{mustBuildHy2(t, "hy1", "127.0.0.1", 24444, c, k)},
			map[string]string{"hy1": "30000-40000"},
		)
		app.Term.In = strings.NewReader("35000\n24446\n")
		if err := app.Inbound.ModifyClientAddress("hy1", "port"); err != nil {
			t.Fatalf("ModifyClientAddress: %v\nout:\n%s\nerr:\n%s", err, out.String(), errBuf.String())
		}
		if !strings.Contains(out.String(), "跳跃范围") {
			t.Fatalf("expected hop range retry warning:\n%s", out.String())
		}
		cfg, _ := app.Store.ReadConfig()
		_, inb := jsonx.FindInbound(cfg, "hy1")
		if p, _ := jsonx.Int(inb, "port"); p != 24446 {
			t.Fatalf("port = %d, want 24446", p)
		}
	})

	t.Run("traffic_set_user_limit_interactive_retry", func(t *testing.T) {
		app, out, errBuf := newTestApp(t)
		app.Paths.LogDir = t.TempDir()
		app.Paths.TrafficNow = "2026-02-08 13:00:00"
		app.Store.SetupRuntimeAccess = nil
		app.Store.IsServiceActive = nil
		app.Store.RestartService = nil
		app.Term.IsTTY = true
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		cfg, _ := app.Store.ReadConfig()
		cfg["inbounds"] = []any{
			map[string]any{
				"tag":      "sk1",
				"listen":   "127.0.0.1",
				"port":     10808,
				"protocol": "socks",
				"settings": map[string]any{
					"auth":     "password",
					"accounts": []any{map[string]any{"user": "alice", "pass": "pw"}},
					"users":    []any{map[string]any{"user": "alice", "pass": "pw"}},
				},
			},
		}
		cfg, err := app.Traffic.PrepareConfig(cfg, "127.0.0.1:10085")
		if err != nil {
			t.Fatal(err)
		}
		if err := app.Store.WriteConfigAtomic(cfg); err != nil {
			t.Fatal(err)
		}
		doc := traffic.DefaultTrafficJSON()
		doc["inbounds"] = map[string]any{
			"sk1": map[string]any{
				"users": map[string]any{
					"alice": map[string]any{
						"limit": map[string]any{
							"enabled":    true,
							"quotaBytes": 100,
							"usedBytes":  0,
							"anchorDay":  1,
							"anchorTime": "00:00:00",
						},
					},
				},
			},
		}
		if err := app.Traffic.WriteTrafficAtomic(doc); err != nil {
			t.Fatal(err)
		}
		// Invalid quota -> valid quota -> invalid reset day -> valid day -> invalid time -> valid time.
		app.Term.In = strings.NewReader("abc\n10\n99\n15\n25:00\n12:30\n")
		if err := app.Traffic.SetUserLimit("sk1", "alice", "", "", ""); err != nil {
			t.Fatalf("SetUserLimit: %v\nout:\n%s\nerr:\n%s", err, out.String(), errBuf.String())
		}
		for _, want := range []string{"请输入大于 0 的数字。", "重置日期必须是 1-31", "重置时间格式应为 HH:MM"} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("missing warning %q:\n%s", want, out.String())
			}
		}
		if strings.Contains(errBuf.String(), "错误 ·") {
			t.Fatalf("unexpected error output:\n%s", errBuf.String())
		}
	})

	t.Run("outbound_domain_retry", func(t *testing.T) {
		app, out, errBuf := newTestApp(t)
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		app.Term.In = strings.NewReader("bad domain\nexample.com\n")
		got, err := app.Outbound.PromptDomainList()
		if err != nil || got != "example.com" {
			t.Fatalf("PromptDomainList = (%q, %v)\nout:\n%s\nerr:\n%s", got, err, out.String(), errBuf.String())
		}
		if !strings.Contains(out.String(), "警告 ·") {
			t.Fatalf("missing domain warning:\n%s", out.String())
		}
	})

	t.Run("outbound_template_duplicate_retry", func(t *testing.T) {
		app, out, _ := newTestApp(t)
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		if err := app.Outbound.CreateTemplate("dup"); err != nil {
			t.Fatal(err)
		}
		app.Term.In = strings.NewReader("dup\nfresh\n")
		if err := app.Outbound.CreateTemplate(""); err != nil {
			t.Fatalf("CreateTemplate: %v\nout:\n%s", err, out.String())
		}
		if !strings.Contains(out.String(), "模板已存在") || !app.Outbound.TemplateExists("fresh") {
			t.Fatalf("expected duplicate warning and created template fresh:\n%s", out.String())
		}
	})

	t.Run("cert_import_mismatch_retry", func(t *testing.T) {
		app, out, errBuf := newTestApp(t)
		app.Paths.LogDir = t.TempDir()
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		c1, k1 := writeTestCertPair(t, dir, "one.example.com")
		_, k2 := writeTestCertPair(t, dir, "two.example.com")

		app.Term.In = strings.NewReader(c1 + "\n" + k2 + "\n" + c1 + "\n" + k1 + "\n")
		if err := app.Cert.Import("one.example.com", "", ""); err != nil {
			t.Fatalf("Cert.Import: %v\nout:\n%s\nerr:\n%s", err, out.String(), errBuf.String())
		}
		if !strings.Contains(out.String(), "证书和私钥不匹配或格式无效") {
			t.Fatalf("expected mismatch retry warning:\n%s", out.String())
		}
		if app.Cert.Count() != 1 {
			t.Fatalf("cert count = %d, want 1", app.Cert.Count())
		}
	})

	t.Run("backup_restore_missing_path_retry", func(t *testing.T) {
		app, out, errBuf := newTestApp(t)
		app.Paths.LogDir = t.TempDir()
		// Use an empty extension registry so RestoreVerify does not invoke real nft/systemctl.
		store := state.New(app.Paths, app.Platform, app.Term, app.Protocols, extension.NewRegistry())
		if err := store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		missing := filepath.Join(dir, "nope.tar.gz")
		valid := filepath.Join(dir, "backup.tar.gz")
		if err := store.BackupAll(valid); err != nil {
			t.Fatal(err)
		}
		app.Term.In = strings.NewReader(missing + "\n" + valid + "\n")
		if err := store.RestoreBackup("", true); err != nil {
			t.Fatalf("RestoreBackup: %v\nout:\n%s\nerr:\n%s", err, out.String(), errBuf.String())
		}
		if !strings.Contains(out.String(), "备份文件不存在或不可读") {
			t.Fatalf("expected missing file retry warning:\n%s", out.String())
		}
	})

	t.Run("user_domain_local_ip_sets_outbound_tag", func(t *testing.T) {
		app, out, errBuf := newTestApp(t)
		app.Paths.LogDir = t.TempDir()
		app.Store.SetupRuntimeAccess = nil
		app.Store.IsServiceActive = nil
		app.Store.RestartService = nil
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		cfg, _ := app.Store.ReadConfig()
		cfg["inbounds"] = []any{
			map[string]any{
				"tag":      "sk1",
				"listen":   "127.0.0.1",
				"port":     10808,
				"protocol": "socks",
				"settings": map[string]any{
					"auth":     "password",
					"accounts": []any{map[string]any{"user": "alice", "pass": "pw"}},
					"users":    []any{map[string]any{"user": "alice", "pass": "pw"}},
				},
			},
		}
		if err := app.Store.WriteConfigAtomic(cfg); err != nil {
			t.Fatal(err)
		}
		if err := app.Outbound.UserDomainAdd("sk1", "alice", "suffix", "example.com", "", "127.0.0.1"); err == nil || !strings.Contains(err.Error(), "未指定目标出站") {
			t.Fatalf("expected empty outboundRef rejection, got: %v", err)
		}
		if err := app.Outbound.UserDomainAdd("sk1", "alice", "suffix", "example.com", "local-127-0-0-1", "127.0.0.1"); err != nil {
			t.Fatalf("UserDomainAdd: %v\nout:\n%s\nerr:\n%s", err, out.String(), errBuf.String())
		}
		cfg, _ = app.Store.ReadConfig()
		found := false
		for _, raw := range jsonx.Slice(jsonx.Map(cfg, "routing"), "rules") {
			r, _ := raw.(map[string]any)
			if strings.HasPrefix(jsonx.String(r, "ruleTag"), "xrayctl-user-domain:") {
				if got := jsonx.String(r, "outboundTag"); got != "local-127-0-0-1" {
					t.Fatalf("outboundTag = %q, want local-127-0-0-1", got)
				}
				found = true
			}
		}
		if !found {
			t.Fatal("user domain rule not found")
		}
		if err := app.Outbound.CreateTemplate("tpl1"); err != nil {
			t.Fatal(err)
		}
		if err := app.Outbound.ApplyUserTemplate("sk1", "alice", "tpl1", "direct", ""); err != nil {
			t.Fatalf("ApplyUserTemplate direct: %v", err)
		}
	})

	t.Run("select_empty_no_pause_and_single_error", func(t *testing.T) {
		app, out, errBuf := newTestApp(t)
		app.Term.IsTTY = true
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		cfg, _ := app.Store.ReadConfig()
		cfg["inbounds"] = []any{}
		if err := app.Store.WriteConfigAtomic(cfg); err != nil {
			t.Fatal(err)
		}
		if _, err := app.Inbound.SelectInbound(inbound.FilterAll); err == nil {
			t.Fatal("expected SelectInbound error")
		}
		if _, err := app.Cert.SelectManaged(false); err == nil {
			t.Fatal("expected SelectManaged error")
		}
		if _, _, err := app.Outbound.SelectOutbound(false, false, false, "", ""); err == nil {
			t.Fatal("expected SelectOutbound error")
		}
		cfg["inbounds"] = []any{
			map[string]any{"tag": "empty", "listen": "127.0.0.1", "port": 10001, "protocol": "socks", "settings": map[string]any{"auth": "noauth"}},
		}
		if err := app.Store.WriteConfigAtomic(cfg); err != nil {
			t.Fatal(err)
		}
		if _, err := app.Inbound.SelectClient("empty"); err == nil {
			t.Fatal("expected SelectClient error")
		}
		if strings.Contains(out.String(), "按回车继续") {
			t.Fatalf("Select* must not call Pause():\n%s", out.String())
		}

		// Empty config CLI dispatch should print exactly one error line without hanging on Pause().
		cfg["inbounds"] = []any{}
		if err := app.Store.WriteConfigAtomic(cfg); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"inbound", "delete"}, {"cert", "delete"}} {
			out.Reset()
			errBuf.Reset()
			if rc := app.Dispatch(args); rc != 1 {
				t.Fatalf("%v rc = %d, want 1", args, rc)
			}
			combined := out.String() + errBuf.String()
			if got := strings.Count(combined, "错误 ·"); got != 1 {
				t.Fatalf("%v expected 1 error line, got %d:\n%s", args, got, combined)
			}
			if strings.Contains(combined, "按回车继续") {
				t.Fatalf("%v must not pause:\n%s", args, combined)
			}
		}
	})

	t.Run("prompt_hopping_omits_conflicting_default", func(t *testing.T) {
		c, k := writeTestCertPair(t, t.TempDir(), "example.com")
		app, out, errBuf := setupHy2HopApp(t,
			[]map[string]any{mustBuildHy2(t, "hy2", "2001:db8::1", 24444, c, k)},
			map[string]string{"hy2": "30000-50000"},
		)
		app.Term.In = strings.NewReader("30000-50000\n51000-52000\n24445\n")
		port, hopRange, enabled, err := app.Hy2.PromptHopping("hy2-new", "2001:db8::1")
		if err != nil || !enabled || hopRange != "51000-52000" || port != 24445 {
			t.Fatalf("got (%d, %q, %v, %v)\nout:\n%s\nerr:\n%s", port, hopRange, enabled, err, out.String(), errBuf.String())
		}
		if strings.Contains(out.String(), "[30000-50000]") {
			t.Fatalf("should omit conflicting default hop range:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "端口跳跃范围: ") || !strings.Contains(out.String(), "重叠") {
			t.Fatalf("expected clean prompt and overlap warning:\n%s", out.String())
		}
	})

	t.Run("suggest_port_avoids_ipv6_hop_range", func(t *testing.T) {
		c, k := writeTestCertPair(t, t.TempDir(), "example.com")
		app, _, _ := setupHy2HopApp(t,
			[]map[string]any{
				mustBuildHy2(t, "hy1", "::1", 2000, c, k),
				mustBuildHy2(t, "hy2", "::1", 2001, c, k),
			},
			map[string]string{"hy1": "10000-29999", "hy2": "50001-65535"},
		)
		if p, err := app.Inbound.SuggestAvailablePort(0); err == nil {
			t.Fatalf("expected no available port when IPv6 hopping covers 10000-65535, got %d", p)
		}
	})

	t.Run("domain_rule_detail_menu_pauses_on_error", func(t *testing.T) {
		app, out, errBuf := newTestApp(t)
		app.Term.IsTTY = true
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		cfg, _ := app.Store.ReadConfig()
		cfg["inbounds"] = []any{
			map[string]any{"tag": "bad", "listen": "127.0.0.1", "port": 1234, "protocol": "bogus"},
		}
		if err := app.Store.WriteConfigAtomic(cfg); err != nil {
			t.Fatal(err)
		}
		// Choice 2 = AddDomainRule (fails before prompting because protocol unsupported) -> Enter for Pause -> 0 to exit.
		app.Term.In = strings.NewReader("2\n\n0\n")
		app.DomainRuleDetailMenu("bad")
		if !strings.Contains(errBuf.String(), "已停止支持") {
			t.Fatalf("expected unsupported protocol error:\n%s", errBuf.String())
		}
		if !strings.Contains(out.String(), "按回车继续") {
			t.Fatalf("expected pause after error before ClearScreen:\n%s", out.String())
		}
	})
}

func TestConfirmAlignment(t *testing.T) {
	t.Run("inbound_delete_enter_confirms", func(t *testing.T) {
		c, k := writeTestCertPair(t, t.TempDir(), "example.com")
		app, out, errBuf := setupHy2HopApp(t,
			[]map[string]any{mustBuildHy2(t, "hy1", "127.0.0.1", 24444, c, k)},
			nil,
		)
		app.Term.In = strings.NewReader("\n")
		if err := app.Inbound.Delete("hy1", false); err != nil {
			t.Fatalf("Inbound.Delete(Enter): %v\nout:\n%s\nerr:\n%s", err, out.String(), errBuf.String())
		}
		if !strings.Contains(out.String(), "[Y/n]") {
			t.Fatalf("expected [Y/n] prompt:\n%s", out.String())
		}
		if app.Inbound.Exists("hy1") {
			t.Fatal("expected Enter on [Y/n] to delete inbound hy1")
		}
	})

	for _, ans := range []string{"n\n", "N\n"} {
		t.Run("inbound_delete_cancel_"+strings.TrimSpace(ans), func(t *testing.T) {
			c, k := writeTestCertPair(t, t.TempDir(), "example.com")
			app, out, errBuf := setupHy2HopApp(t,
				[]map[string]any{mustBuildHy2(t, "hy1", "127.0.0.1", 24444, c, k)},
				nil,
			)
			app.Term.In = strings.NewReader(ans)
			if err := app.Inbound.Delete("hy1", false); err != nil {
				t.Fatalf("Inbound.Delete(%q): %v\nout:\n%s\nerr:\n%s", ans, err, out.String(), errBuf.String())
			}
			if !strings.Contains(out.String(), "[Y/n]") || !strings.Contains(out.String(), "已取消。") {
				t.Fatalf("expected [Y/n] prompt and cancel notice:\n%s", out.String())
			}
			if !app.Inbound.Exists("hy1") {
				t.Fatalf("expected %q to keep inbound hy1", ans)
			}
		})
	}

	t.Run("delete_template_domains_cancel_returns_true_to_pause_once", func(t *testing.T) {
		app, out, _ := newTestApp(t)
		app.Term.In = strings.NewReader("1\nN\n")
		shouldPause := app.deleteTemplateDomainsMenu("tpl1", "exact", []string{"example.com"})
		if !shouldPause {
			t.Fatal("expected deleteTemplateDomainsMenu cancel to return true so caller pauses once")
		}
		if !strings.Contains(out.String(), "[Y/n]") || !strings.Contains(out.String(), "已取消。") {
			t.Fatalf("expected [Y/n] prompt and cancel notice:\n%s", out.String())
		}
	})
}
