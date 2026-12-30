package cert

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/builtin"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/hysteria2"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

func genSelfSignedPair(t *testing.T, dir, cn string) (string, string) {
	t.Helper()
	return genPairWithSAN(t, dir, cn, []string{cn, "alt." + cn}, nil)
}

func genPairWithSAN(t *testing.T, dir, cn string, dns []string, ips []net.IP) (string, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		DNSNames:     dns, IPAddresses: ips,
		NotBefore: time.Now().Add(-time.Hour),
		NotAfter:  time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	cPath := filepath.Join(dir, cn+".crt")
	kPath := filepath.Join(dir, cn+".key")
	_ = os.WriteFile(cPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
	kDER, _ := x509.MarshalECPrivateKey(priv)
	_ = os.WriteFile(kPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kDER}), 0o600)
	return cPath, kPath
}

func TestCertParsingImportAndTLSUpdate(t *testing.T) {
	dir := t.TempDir()
	cfgDir := filepath.Join(dir, "etc")
	paths := &config.Paths{
		ConfigDir: cfgDir, ConfigFile: filepath.Join(cfgDir, "config.json"),
		MetaFile: filepath.Join(cfgDir, "xrayctl.meta.json"), CertDir: filepath.Join(cfgDir, "certs"),
		LockFile: filepath.Join(dir, "lock"), LogDir: filepath.Join(dir, "log"), TmpDir: dir, XrayBin: filepath.Join(dir, "no-xray"),
		ServiceName: "xray", PlatformOverride: "systemd", Testing: true,
	}
	var out bytes.Buffer
	term := &ui.Terminal{Out: &out, Err: &out, NoColor: true}
	plat := platform.New(paths, nil)
	store := state.New(paths, plat, term, builtin.NewRegistry(), extension.NewRegistry())
	mgr := New(paths, plat, store, term, store.Protocols)
	if err := store.EnsureConfig(); err != nil {
		t.Fatal(err)
	}

	cPath, kPath := genSelfSignedPair(t, dir, "example.com")
	if err := ValidatePair(cPath, kPath); err != nil {
		t.Fatalf("ValidatePair: %v", err)
	}
	_, otherKey := genSelfSignedPair(t, dir, "other.com")
	if err := ValidatePair(cPath, otherKey); err == nil {
		t.Fatal("expected mismatched key error")
	}
	names, err := ServerNames(cPath)
	if err != nil || len(names) != 2 {
		t.Fatalf("ServerNames = (%v, %v)", names, err)
	}
	if id := IdentifierForSubject("1.2.3.4"); id[:4] != "ip4-" {
		t.Fatalf("IdentifierForSubject IPv4 = %q", id)
	}
	if id := IdentifierForSubject("2001:db8::1"); id[:4] != "ip6-" {
		t.Fatalf("IdentifierForSubject IPv6 = %q", id)
	}

	if err := mgr.Import("example.com", cPath, kPath); err != nil {
		t.Fatalf("Import: %v", err)
	}
	if mgr.Count() != 1 {
		t.Fatalf("Count = %d, want 1", mgr.Count())
	}
	if src := store.MetaCertGetField("example.com", "source"); src != "imported" {
		t.Fatalf("cert source = %q, want imported", src)
	}
	if fi, err := os.Stat(filepath.Join(paths.CertDir, "example.com.crt")); err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("crt mode = %o (err=%v), want 0644", fi.Mode().Perm(), err)
	}
	if fi, err := os.Stat(filepath.Join(paths.CertDir, "example.com.key")); err != nil || fi.Mode().Perm() != 0o640 {
		t.Fatalf("key mode = %o (err=%v), want 0640", fi.Mode().Perm(), err)
	}

	// UpdateTLSInboundCertificate preserves protocol ALPN (h3 for hysteria).
	hy, _ := hysteria2.BuildHysteria("hy1", "0.0.0.0", 443, "alice", "pw", cPath, kPath, "example.com", "", "")
	cfg, _ := store.ReadConfig()
	cfg["inbounds"] = []any{hy}
	_ = store.WriteConfigAtomic(cfg)
	managedCert := filepath.Join(paths.CertDir, "example.com.crt")
	managedKey := filepath.Join(paths.CertDir, "example.com.key")
	if err := mgr.UpdateTLSInboundCertificate("hy1", managedCert, managedKey, "example.com"); err != nil {
		t.Fatalf("UpdateTLSInboundCertificate: %v", err)
	}
	after, _ := store.ReadConfig()
	_, inb := jsonx.FindInbound(after, "hy1")
	alpn := jsonx.StringSlice(jsonx.MapAt(inb, "streamSettings", "tlsSettings"), "alpn")
	if len(alpn) != 1 || alpn[0] != "h3" {
		t.Fatalf("expected Hysteria2 ALPN [h3], got %v", alpn)
	}
}

func TestCertificateServerName(t *testing.T) {
	for _, tt := range []struct {
		name        string
		dns         []string
		ips         []net.IP
		input, want string
	}{
		{"dns", []string{"Node.example.com", "node.example.com"}, nil, "", "node.example.com"},
		{"ipv4", nil, []net.IP{net.ParseIP("192.0.2.3")}, "", "192.0.2.3"},
		{"ipv6", nil, []net.IP{net.ParseIP("2001:db8::1")}, "", "2001:db8::1"},
		{"mixed", []string{"node.example.com"}, []net.IP{net.ParseIP("2001:db8::2")}, "2\n", "2001:db8::2"},
		{"wildcard", []string{"*.example.com"}, nil, "example.com\na.b.example.com\na.example.net\nnode.example.com\n", "node.example.com"},
		{"legacy", nil, nil, "manual.example.com\n", "manual.example.com"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path, _ := genPairWithSAN(t, t.TempDir(), "legacy.example.com", tt.dns, tt.ips)
			var out bytes.Buffer
			m := Manager{Term: &ui.Terminal{In: strings.NewReader(tt.input), Out: &out, Err: &out}}
			got, err := m.PromptServerName(path)
			if err != nil || got != tt.want || (tt.input == "" && out.Len() != 0) {
				t.Fatalf("got %q, %v: %s", got, err, out.String())
			}
		})
	}
}
