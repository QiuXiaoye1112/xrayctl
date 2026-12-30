package service

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/builtin"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

func TestSetupRuntimeAccessParentDirMode(t *testing.T) {
	base := t.TempDir()
	cfgParent := filepath.Join(base, "local", "etc")
	cfgDir := filepath.Join(cfgParent, "xray")
	logParent := filepath.Join(base, "var", "log")
	logDir := filepath.Join(logParent, "xray")

	paths := &config.Paths{
		ConfigDir:          cfgDir,
		ConfigFile:         filepath.Join(cfgDir, "config.json"),
		MetaFile:           filepath.Join(cfgDir, "xrayctl.meta.json"),
		CertDir:            filepath.Join(cfgDir, "certs"),
		LogDir:             logDir,
		LockFile:           filepath.Join(base, "lock"),
		TmpDir:             base,
		ServiceName:        "xray",
		RuntimeOwner:       "",
		RuntimeGroup:       "",
		RuntimeUser:        "",
		PlatformOverride:   "openrc",
		Testing:            true,
		SystemdOverrideDir: filepath.Join(base, "override"),
	}
	var out bytes.Buffer
	term := &ui.Terminal{Out: &out, Err: &out, NoColor: true}
	plat := platform.New(paths, nil)
	store := state.New(paths, plat, term, builtin.NewRegistry(), extension.NewRegistry())
	mgr := New(paths, plat, store, term, store.Protocols, extension.NewRegistry())

	if err := mgr.SetupRuntimeAccess(); err != nil {
		t.Fatalf("SetupRuntimeAccess: %v", err)
	}
	// Parent dirs must remain traversable (0755), while managed dirs are 0750.
	if fi, err := os.Stat(cfgParent); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("cfg parent mode = %o (err=%v), want 0755", fi.Mode().Perm(), err)
	}
	if fi, err := os.Stat(logParent); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("log parent mode = %o (err=%v), want 0755", fi.Mode().Perm(), err)
	}
	for _, d := range []string{cfgDir, paths.CertDir, logDir} {
		if fi, err := os.Stat(d); err != nil || fi.Mode().Perm() != 0o750 {
			t.Fatalf("managed dir %s mode = %o (err=%v), want 0750", d, fi.Mode().Perm(), err)
		}
	}
}
