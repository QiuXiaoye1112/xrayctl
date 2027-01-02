package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nulleaf/flubox/internal/config"
	"github.com/nulleaf/flubox/internal/platform"
)

func TestPinnedCoreOnly(t *testing.T) {
	for _, v := range []string{"", config.XrayCorePinnedVersion, "v" + config.XrayCorePinnedVersion} {
		if err := checkCoreVersion(v); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range []string{"latest", "26.1.1", "v"} {
		if checkCoreVersion(v) == nil {
			t.Fatalf("unexpected version accepted: %s", v)
		}
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "wrong")
	if err := os.WriteFile(src, []byte("not a release"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLUBOX_CORE_FILE", src)
	m := &Manager{Paths: &config.Paths{XrayBin: filepath.Join(dir, "xray")}}
	if err := m.installFirstCore(); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("wrong digest: %v", err)
	}
	if _, err := os.Stat(m.Paths.XrayBin); !os.IsNotExist(err) {
		t.Fatal("installed unverified core")
	}
}

func TestFluBoxSystemd(t *testing.T) {
	p := config.LoadFromEnv()
	p.PlatformOverride = "systemd"
	p.SystemdUnitDir = t.TempDir()
	m := &Manager{Paths: p, Platform: platform.New(p, &reloadRecorder{})}
	if err := m.writeSystemdService(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(p.SystemdUnitDir, p.SystemdUnit))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"User=" + p.RuntimeUser, "Group=" + p.RuntimeGroup, `ExecStart="` + p.XrayBin + `" run -config "` + p.ConfigFile + `"`} {
		if !strings.Contains(string(b), want) {
			t.Fatal("missing", want)
		}
	}
}

func TestVerifiedReleaseCore(t *testing.T) {
	src := os.Getenv("FLUBOX_REAL_XRAY_BIN")
	if src == "" {
		t.Skip("requires Linux release binary")
	}
	t.Setenv("FLUBOX_CORE_FILE", src)
	p := &config.Paths{XrayBin: filepath.Join(t.TempDir(), "xray")}
	m := &Manager{Paths: p, Platform: platform.New(p, nil)}
	if err := m.installFirstCore(); err != nil {
		t.Fatal(err)
	}
	if sum, err := fileSHA256(p.XrayBin); err != nil || sum != config.XrayScopedSHA256 {
		t.Fatal("installed core mismatch", err)
	}
}
