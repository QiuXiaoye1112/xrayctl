package state

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	httpproto "github.com/QiuXiaoye1112/xrayctl/internal/protocol/http"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

func newTestStore(t *testing.T) (*Store, *extension.Registry) {
	t.Helper()
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "etc")
	paths := &config.Paths{
		ConfigDir:           cfgDir,
		ConfigFile:          filepath.Join(cfgDir, "config.json"),
		MetaFile:            filepath.Join(cfgDir, "xrayctl.meta.json"),
		CertDir:             filepath.Join(cfgDir, "certs"),
		LogDir:              filepath.Join(dir, "log"),
		BackupDir:           filepath.Join(dir, "backup"),
		BackupOwnershipFile: filepath.Join(dir, "backup", ".xrayctl-owned"),
		TrafficFile:         filepath.Join(dir, "lib", "traffic.json"),
		TrafficLock:         filepath.Join(dir, "traffic.lock"),
		LockFile:            filepath.Join(dir, "xrayctl.lock"),
		TmpDir:              dir,
		XrayBin:             filepath.Join(dir, "no-xray"),
		ServiceName:         "xray",
		PlatformOverride:    "systemd",
		Testing:             true,
	}
	var out bytes.Buffer
	term := &ui.Terminal{Out: &out, Err: &out, NoColor: true}
	plat := platform.New(paths, platform.ExecRunner{})
	extReg := extension.NewRegistry()
	reg := protocol.NewRegistry()
	reg.Register(httpproto.NewProtocol())
	return New(paths, plat, term, reg, extReg), extReg
}

type recordingExt struct {
	extension.BaseExtension
	events []string
}

func (r *recordingExt) Name() string { return "rec" }
func (r *recordingExt) TxPrepare(*extension.TxContext) error {
	r.events = append(r.events, "prepare")
	return nil
}
func (r *recordingExt) TxAfterWrite(*extension.TxContext) error {
	r.events = append(r.events, "after_write")
	return nil
}
func (r *recordingExt) TxAfterRestart(*extension.TxContext) error {
	r.events = append(r.events, "after_restart")
	return nil
}
func (r *recordingExt) TxRollback(*extension.TxContext) error {
	r.events = append(r.events, "rollback")
	return nil
}

func writeSelfSignedCert(t *testing.T, certPath, keyPath, cn string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		DNSNames:     []string{cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(certPath), 0o750); err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, _ := x509.MarshalECPrivateKey(priv)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMetaInitAndIdempotentLegacyMigration(t *testing.T) {
	s, _ := newTestStore(t)
	certFile := filepath.Join(s.Paths.CertDir, "example.com.crt")
	keyFile := filepath.Join(s.Paths.CertDir, "example.com.key")
	writeSelfSignedCert(t, certFile, keyFile, "example.com")
	if err := s.WriteDefaultConfig(); err != nil {
		t.Fatalf("WriteDefaultConfig: %v", err)
	}

	if err := s.EnsureMeta(); err != nil {
		t.Fatalf("EnsureMeta: %v", err)
	}
	meta, err := s.ReadMeta()
	if err != nil {
		t.Fatalf("ReadMeta: %v", err)
	}
	if v, _ := jsonx.Int(meta, "schema"); v != 4 {
		t.Fatalf("schema = %d, want 4", v)
	}
	if !s.MetaCertExists("example.com") {
		t.Fatal("expected legacy cert scan to register example.com")
	}
	// Running EnsureMeta again must be idempotent.
	if err := s.EnsureMeta(); err != nil {
		t.Fatalf("second EnsureMeta: %v", err)
	}
}

func TestCommitExtensionHooksAndRollback(t *testing.T) {
	s, extReg := newTestStore(t)
	ext := &recordingExt{}
	extReg.Register(ext)
	if err := s.EnsureConfig(); err != nil {
		t.Fatal(err)
	}
	origCfg, _ := s.ReadConfig()
	cand := jsonx.Clone(origCfg)
	cand["inbounds"] = []any{
		map[string]any{
			"tag":      "http-1",
			"listen":   "127.0.0.1",
			"port":     10808,
			"protocol": "http",
			"settings": map[string]any{
				"accounts": []any{map[string]any{"user": "u1", "pass": "p1"}},
				"users":    []any{map[string]any{"user": "u1", "pass": "p1"}},
			},
		},
	}
	s.IsServiceActive = func() bool { return true }
	s.RestartService = func(bool) error { return errors.New("restart boom") }

	if err := s.CommitInboundSet(cand, "http-1", "127.0.0.1", nil); err == nil {
		t.Fatal("expected commit error when restart fails")
	}
	// Verify rollback restored empty inbounds and triggered extension rollback.
	afterCfg, _ := s.ReadConfig()
	if len(jsonx.Slice(afterCfg, "inbounds")) != 0 {
		t.Fatalf("expected rollback to restore 0 inbounds, got %#v", afterCfg["inbounds"])
	}
	if len(ext.events) == 0 || ext.events[len(ext.events)-1] != "rollback" {
		t.Fatalf("expected rollback hook event, got %v", ext.events)
	}
}

func TestBackupAndUnsafeArchiveRejection(t *testing.T) {
	s, _ := newTestStore(t)
	if err := s.EnsureConfig(); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "bak.tar.gz")
	if err := s.BackupAll(archive); err != nil {
		t.Fatalf("BackupAll: %v", err)
	}
	fi, err := os.Stat(archive)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode = %o, want 0600", fi.Mode().Perm())
	}

	// Build unsafe archives (path traversal & symlink) and confirm rejection.
	cases := []struct {
		name string
		hdr  *tar.Header
		body string
	}{
		{"abs", &tar.Header{Name: "/etc/passwd", Mode: 0o644, Size: 1}, "x"},
		{"dotdot", &tar.Header{Name: "../escape", Mode: 0o644, Size: 1}, "x"},
		{"symlink", &tar.Header{Name: "evil", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}, ""},
	}
	for _, tc := range cases {
		bad := filepath.Join(t.TempDir(), tc.name+".tar.gz")
		f, _ := os.Create(bad)
		gw := gzip.NewWriter(f)
		tw := tar.NewWriter(gw)
		_ = tw.WriteHeader(tc.hdr)
		if tc.body != "" {
			_, _ = tw.Write([]byte(tc.body))
		}
		_ = tw.Close()
		_ = gw.Close()
		_ = f.Close()
		if err := s.RestoreBackup(bad, true); err == nil {
			t.Errorf("RestoreBackup accepted unsafe %s archive", tc.name)
		}
	}
}

func TestCommitSetsTrafficLockHeld(t *testing.T) {
	s, _ := newTestStore(t)
	if err := s.EnsureConfig(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(s.Paths.TrafficFile), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Paths.TrafficFile, []byte(`{"schema":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s.TrafficAcquireLock = func() (*platform.FileLock, error) {
		return platform.AcquireLock(s.Paths.TrafficLock, 1, 10)
	}
	sawHeld := false
	s.IsServiceActive = func() bool { return true }
	s.RestartService = func(bool) error {
		sawHeld = s.TrafficLockHeld
		return nil
	}
	cfg, _ := s.ReadConfig()
	cand := jsonx.Clone(cfg)
	cand["xrayctlUserStats"] = map[string]any{"enabled": true}
	if err := s.Commit(cand, nil); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if !sawHeld {
		t.Fatal("expected s.TrafficLockHeld to be true inside RestartService during Commit")
	}
	if s.TrafficLockHeld {
		t.Fatal("expected s.TrafficLockHeld to reset to false after Commit returns")
	}
}
