package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
)

type reloadRecorder struct {
	platform.ExecRunner
	calls int
}

func (r *reloadRecorder) Run(_ context.Context, name string, args ...string) (platform.CmdResult, error) {
	if name == "systemctl" && len(args) == 1 && args[0] == "daemon-reload" {
		r.calls++
	}
	return platform.CmdResult{}, nil
}

func TestAccountingServiceEnvironment(t *testing.T) {
	dir := t.TempDir()
	p := &config.Paths{PlatformOverride: "systemd", RuntimeGroup: "testgroup", SystemdOverrideDir: dir, OpenRCService: filepath.Join(dir, "xray")}
	r := &reloadRecorder{}
	m := &Manager{Paths: p, Platform: platform.New(p, r)}
	verify := func(path, expected string) {
		t.Helper()
		for range 2 {
			if err := m.configureAccounting(); err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != expected {
			t.Fatalf("%s: %s, %v", path, data, err)
		}
	}
	verify(filepath.Join(dir, "20-xrayctl-access.conf"), "[Service]\nSupplementaryGroups=testgroup\nEnvironment=XRAY_BUF_SPLICE=disable\n")
	if r.calls != 1 {
		t.Fatal("unexpected reload count", r.calls)
	}
	p.PlatformOverride = "openrc"
	for _, script := range []string{"#!/sbin/openrc-run\n# local service\n", "#!/sbin/openrc-run\ndescription=\"Xray Service managed by xrayctl\"\nexport XRAY_BUF_SPLICE=enable\n"} {
		if err := os.WriteFile(p.OpenRCService, []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
		verify(p.OpenRCService, script)
	}
	if err := m.writeOpenRCService(); err != nil {
		t.Fatal(err)
	}
	generated, err := os.ReadFile(p.OpenRCService)
	if err != nil {
		t.Fatal(err)
	}
	line := "export XRAY_BUF_SPLICE=disable\n"
	if strings.Count(string(generated), line) != 1 {
		t.Fatal("new service missing accounting setting")
	}
	legacy := strings.Replace(string(generated), line, "", 1)
	if err := os.WriteFile(p.OpenRCService, []byte(legacy), 0755); err != nil {
		t.Fatal(err)
	}
	verify(p.OpenRCService, strings.Replace(legacy, "\ncommand=", "\n"+line+"command=", 1))
}

func TestScopedInstallRequiresBothGeoAssets(t *testing.T) {
	dir := t.TempDir()
	m := &Manager{Paths: &config.Paths{XrayShareDir: dir}}
	for _, name := range []string{"geoip.dat", "geosite.dat"} {
		if m.hasGeoAssets() {
			t.Fatal("skipped repair without", name)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if m.hasGeoAssets() {
			t.Fatal("skipped repair with empty", name)
		}
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !m.hasGeoAssets() {
		t.Fatal("both files present")
	}
}
