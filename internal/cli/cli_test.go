package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

func newTestApp(t *testing.T) (*App, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "etc")
	paths := &config.Paths{
		ConfigDir: cfgDir, ConfigFile: filepath.Join(cfgDir, "config.json"),
		MetaFile: filepath.Join(cfgDir, "xrayctl.meta.json"), CertDir: filepath.Join(cfgDir, "certs"),
		BackupDir: filepath.Join(dir, "backup"), BackupOwnershipFile: filepath.Join(dir, "backup", ".xrayctl-owned"),
		TrafficFile: filepath.Join(dir, "lib", "traffic.json"), TrafficLock: filepath.Join(dir, "traffic.lock"),
		LockFile: filepath.Join(dir, "lock"), TmpDir: dir, XrayBin: filepath.Join(dir, "no-xray"),
		ServiceName: "xray", PlatformOverride: "systemd", Testing: true,
	}
	var out, errBuf bytes.Buffer
	term := &ui.Terminal{In: strings.NewReader(""), Out: &out, Err: &errBuf, NoColor: true}
	plat := platform.New(paths, nil)
	return NewApp(paths, plat, term), &out, &errBuf
}

func TestHelpAndVersionMatchFixtures(t *testing.T) {
	app, out, _ := newTestApp(t)
	if rc := app.Dispatch([]string{"help"}); rc != 0 {
		t.Fatalf("help rc = %d", rc)
	}
	wantHelp, err := os.ReadFile(filepath.Join("..", "..", "tests", "fixtures", "cli", "help.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != string(wantHelp) {
		t.Fatalf("help mismatch:\ngot:\n%s\nwant:\n%s", out.String(), string(wantHelp))
	}

	out.Reset()
	if rc := app.Dispatch([]string{"version"}); rc != 0 {
		t.Fatalf("version rc = %d", rc)
	}
	wantVer, err := os.ReadFile(filepath.Join("..", "..", "tests", "fixtures", "cli", "version.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != string(wantVer) {
		t.Fatalf("version mismatch: got %q want %q", out.String(), string(wantVer))
	}
}

func TestSafetyFlagsAndErrors(t *testing.T) {
	app, out, errBuf := newTestApp(t)
	if rc := app.Dispatch([]string{"unknown-cmd"}); rc != 2 {
		t.Fatalf("unknown cmd rc = %d, want 2", rc)
	}
	out.Reset()
	errBuf.Reset()
	if rc := app.Dispatch([]string{"traffic", "disable"}); rc != 0 || !strings.Contains(out.String(), "不支持关闭") {
		t.Fatalf("traffic disable rc=%d out=%q err=%q", rc, out.String(), errBuf.String())
	}
	if rc := app.Dispatch([]string{"client", "rotate", "a", "b", "--bogus"}); rc != 1 {
		t.Fatalf("client rotate bogus flag rc = %d, want 1", rc)
	}
	if rc := app.Dispatch([]string{"outbound", "user", "restore", "a", "b", "--bogus"}); rc != 1 {
		t.Fatalf("outbound user restore bogus flag rc = %d, want 1", rc)
	}
	if rc := app.Dispatch([]string{"internal-obfs-serve", "-p", "0"}); rc != 2 {
		t.Fatalf("internal-obfs-serve invalid port rc = %d, want 2", rc)
	}
}

func TestSingleErrorReporting(t *testing.T) {
	t.Run("hysteria2_hop_overlap", func(t *testing.T) {
		app, out, errBuf := newTestApp(t)
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		cfg, _ := app.Store.ReadConfig()
		cfg["inbounds"] = []any{
			map[string]any{
				"tag":      "hy2",
				"listen":   "2001:db8::1",
				"port":     24444,
				"protocol": "hysteria",
			},
		}
		if err := app.Store.WriteConfigAtomic(cfg); err != nil {
			t.Fatal(err)
		}
		meta := app.Store.ReadMetaOrEmpty()
		meta["inbounds"] = map[string]any{
			"hy2": map[string]any{
				"hysteria2PortHopping": map[string]any{"enabled": true, "range": "30000-50000"},
			},
		}
		if err := app.Store.WriteMetaAtomic(meta); err != nil {
			t.Fatal(err)
		}
		app.Term.In = strings.NewReader("30000-50000\n")
		ok := app.runAction(func() error {
			_, _, _, err := app.Hy2.PromptHopping("hysteria2-efc3", "2001:db8::1")
			return err
		})
		if ok {
			t.Fatal("expected cancel after overlap EOF")
		}
		combined := out.String() + errBuf.String()
		const msg = "此地址的端口跳跃范围与入站 hy2 的 30000-50000 重叠。"
		if got := strings.Count(combined, msg); got != 1 {
			t.Fatalf("expected overlap message exactly once, got %d:\n%s", got, combined)
		}
		if got := strings.Count(combined, "警告 ·"); got != 1 {
			t.Fatalf("expected exactly one warning line, got %d:\n%s", got, combined)
		}
		if strings.Contains(combined, "错误 ·") {
			t.Fatalf("expected no duplicate error line after in-place warning:\n%s", combined)
		}
	})

	t.Run("traffic_user_set_invalid_reset_day", func(t *testing.T) {
		app, out, errBuf := newTestApp(t)
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		cfg, _ := app.Store.ReadConfig()
		cfg["xrayctlUserStats"] = map[string]any{"enabled": true}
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
		rc := app.Dispatch([]string{"traffic", "user", "set", "sk1", "alice", "10", "99", "00:00"})
		if rc != 1 {
			t.Fatalf("rc = %d, want 1", rc)
		}
		combined := out.String() + errBuf.String()
		if got := strings.Count(combined, "重置日期无效。"); got != 1 {
			t.Fatalf("expected single Chinese error, got %d:\n%s", got, combined)
		}
		if strings.Contains(combined, "invalid reset day") || strings.Contains(combined, "警告 ·") {
			t.Fatalf("unexpected duplicate/English output:\n%s", combined)
		}
	})

	t.Run("config_check_unsupported_protocol", func(t *testing.T) {
		app, out, errBuf := newTestApp(t)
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
		rc := app.Dispatch([]string{"config", "check"})
		if rc != 1 {
			t.Fatalf("rc = %d, want 1", rc)
		}
		combined := out.String() + errBuf.String()
		if got := strings.Count(combined, "错误 ·"); got != 1 {
			t.Fatalf("expected exactly one error line, got %d:\n%s", got, combined)
		}
	})

	t.Run("obfs_uninstall_in_use", func(t *testing.T) {
		app, out, errBuf := newTestApp(t)
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		cfg, _ := app.Store.ReadConfig()
		cfg["inbounds"] = []any{
			map[string]any{"tag": "ss1", "listen": "127.0.0.1", "port": 10001, "protocol": "shadowsocks"},
		}
		if err := app.Store.WriteConfigAtomic(cfg); err != nil {
			t.Fatal(err)
		}
		meta := app.Store.ReadMetaOrEmpty()
		meta["inbounds"] = map[string]any{
			"ss1": map[string]any{
				"obfs": map[string]any{"enabled": true, "type": "http", "host": "example.com"},
			},
		}
		if err := app.Store.WriteMetaAtomic(meta); err != nil {
			t.Fatal(err)
		}
		rc := app.Dispatch([]string{"obfs", "uninstall", "--yes"})
		if rc != 1 {
			t.Fatalf("rc = %d, want 1", rc)
		}
		combined := out.String() + errBuf.String()
		if got := strings.Count(combined, "错误 ·"); got != 1 {
			t.Fatalf("expected exactly one error line, got %d:\n%s", got, combined)
		}
		if strings.Contains(combined, "obfs still in use") {
			t.Fatalf("unexpected English duplicate error:\n%s", combined)
		}
	})

	t.Run("commit_rollback_single_error", func(t *testing.T) {
		app, out, errBuf := newTestApp(t)
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		cfg, err := app.Store.ReadConfig()
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		app.Store.SetupRuntimeAccess = nil
		app.Store.IsServiceActive = func() bool { return true }
		app.Store.RestartService = func(bool) error {
			calls++
			if calls == 1 {
				return errors.New("boom")
			}
			return nil
		}
		ok := app.runAction(func() error {
			return app.Store.Commit(cfg, nil)
		})
		if ok {
			t.Fatal("expected rollback error")
		}
		combined := out.String() + errBuf.String()
		if !strings.Contains(combined, "操作失败，已回滚") || !strings.Contains(combined, "boom") {
			t.Fatalf("expected rollback status and root cause:\n%s", combined)
		}
		if got := strings.Count(combined, "boom"); got != 1 {
			t.Fatalf("expected root cause exactly once, got %d:\n%s", got, combined)
		}
		if got := strings.Count(combined, "错误 ·"); got != 1 {
			t.Fatalf("expected exactly one error line, got %d:\n%s", got, combined)
		}
	})
}
