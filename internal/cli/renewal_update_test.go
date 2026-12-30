package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
)

type renewalRunner struct {
	stubRunner
	calls []string
	fail  string
}

func (r *renewalRunner) Run(_ context.Context, name string, args ...string) (platform.CmdResult, error) {
	cmd := name + " " + strings.Join(args, " ")
	r.calls = append(r.calls, cmd)
	if cmd == r.fail {
		return platform.CmdResult{}, errors.New("simulated failure")
	}
	return platform.CmdResult{}, nil
}

func renewalApp(t *testing.T, auto bool) (*App, *renewalRunner) {
	t.Helper()
	a, _, _ := newTestApp(t)
	p := a.Paths
	p.SystemdUnitDir = p.TmpDir
	p.QuickCommand = filepath.Join(p.TmpDir, "xrayctl")
	p.QuickSymlink = filepath.Join(p.TmpDir, "link")
	r := &renewalRunner{}
	a.Platform.Runner = r
	if err := a.Store.MetaCertSet("ip6", "2001:db8::1", "ip6", "letsencrypt", "http-standalone", auto); err != nil {
		t.Fatal(err)
	}
	return a, r
}

func TestUpdateRenewalTimer(t *testing.T) {
	a, r := renewalApp(t, true)
	timer := a.Paths.CertRenewSystemdTimer()
	if err := os.WriteFile(timer, []byte("[Timer]\nOnCalendar=daily\nRandomizedDelaySec=1h\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		r.calls = nil
		if a.Dispatch([]string{"internal-script-update"}) != 0 {
			t.Fatal("update failed")
		}
		data, err := os.ReadFile(timer)
		if err != nil || !strings.Contains(string(data), "OnCalendar=*-*-* 00,06,12,18:00:00\nPersistent=true") || strings.Contains(string(data), "daily") {
			t.Fatalf("timer: %s %v", data, err)
		}
		svc, err := os.ReadFile(a.Paths.CertRenewSystemdService())
		if err != nil || !strings.Contains(string(svc), "ExecStart="+a.Paths.QuickCommand+" cert renew-auto\n") {
			t.Fatalf("service: %s %v", svc, err)
		}
		if !strings.Contains(strings.Join(r.calls, "\n"), "systemctl daemon-reload\nsystemctl enable xrayctl-certbot-renew.timer\nsystemctl restart xrayctl-certbot-renew.timer") {
			t.Fatal(r.calls)
		}
	}
}

func TestRenewalUpdateSkipsDisabledAndReportsFailures(t *testing.T) {
	a, r := renewalApp(t, false)
	if err := a.Cert.SyncRenewalTimer(); err != nil || len(r.calls) != 0 {
		t.Fatal(err, r.calls)
	}
	for _, cmd := range []string{"systemctl daemon-reload", "systemctl enable xrayctl-certbot-renew.timer", "systemctl restart xrayctl-certbot-renew.timer"} {
		a, r := renewalApp(t, true)
		r.fail = cmd
		if err := a.Service.UpdateScriptResources(); err == nil || !strings.Contains(err.Error(), "simulated failure") {
			t.Fatalf("%s: %v", cmd, err)
		}
	}
}

func TestOpenRCRenewalMigration(t *testing.T) {
	a, _ := renewalApp(t, true)
	p := a.Paths
	p.PlatformOverride = "openrc"
	p.CertRenewHook = filepath.Join(p.TmpDir, "hourly", "xrayctl-certbot-renew")
	old := filepath.Join(p.TmpDir, "daily", "xrayctl-certbot-renew")
	if err := os.MkdirAll(filepath.Dir(old), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("#!/bin/sh\nexec "+p.QuickCommand+" cert renew-auto\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := a.Cert.SyncRenewalTimer(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("daily hook remains")
	}
	if err := os.WriteFile(p.QuickCommand, []byte("#!/bin/sh\necho \"$@\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.TmpDir, "date"), []byte("#!/bin/sh\necho \"$HOUR\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, hour := range []string{"00", "01", "06", "11", "12", "18", "23"} {
		cmd := exec.Command(p.CertRenewHook)
		cmd.Env = []string{"PATH=" + p.TmpDir, "HOUR=" + hour}
		want := ""
		switch hour {
		case "00", "06", "12", "18":
			want = "cert renew-auto\n"
		}
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
			t.Fatalf("%s: %s %v", hour, out, err)
		}
	}
}
