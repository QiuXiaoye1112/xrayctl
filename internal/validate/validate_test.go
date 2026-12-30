package validate

import (
	"strings"
	"testing"
)

func TestTagAndLabels(t *testing.T) {
	for _, ok := range []string{"vless-node", "ss_1", "a.b-c", "node01"} {
		if !Tag(ok) {
			t.Errorf("Tag(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", "bad tag", "中文", "-start", "a/b"} {
		if Tag(bad) {
			t.Errorf("Tag(%q) = true, want false", bad)
		}
	}
	if !EmailLabel("alice") || !EmailLabel("user-1.test") || EmailLabel("") || EmailLabel("bad user") {
		t.Error("unexpected EmailLabel result")
	}
	if !EmailAddress("admin@example.com") || EmailAddress("bad-email") {
		t.Error("unexpected EmailAddress result")
	}
}

func TestPortsAndRanges(t *testing.T) {
	if !Port("443") || Port("0") || Port("65536") || Port("abc") {
		t.Error("unexpected Port result")
	}
	if p, ok := ParsePort("8443"); !ok || p != 8443 {
		t.Fatalf("ParsePort(8443) = (%d, %v)", p, ok)
	}
	if s, e, ok := ParsePortRange("30000-50000"); !ok || s != 30000 || e != 50000 {
		t.Fatalf("ParsePortRange failed: %d %d %v", s, e, ok)
	}
	if PortRange("50000-30000") || PortRange("0-100") || PortRange("100") {
		t.Error("invalid port ranges should be rejected")
	}
	if !PortInRange(35000, "30000-50000") || PortInRange(29999, "30000-50000") {
		t.Error("unexpected PortInRange result")
	}
}

func TestIPNormalizationAndOverlap(t *testing.T) {
	if got, err := NormalizeSocketIP("2001:db8::1"); err != nil || got != "2001:0db8:0000:0000:0000:0000:0000:0001" {
		t.Fatalf("NormalizeSocketIP IPv6 = (%q, %v)", got, err)
	}
	if got, err := NormalizeSocketIP("1.2.3.4"); err != nil || got != "1.2.3.4" {
		t.Fatalf("NormalizeSocketIP IPv4 = (%q, %v)", got, err)
	}
	if !AddressesOverlap("0.0.0.0", "127.0.0.1") || !AddressesOverlap("::", "127.0.0.1") || AddressesOverlap("127.0.0.1", "127.0.0.2") {
		t.Error("unexpected AddressesOverlap result")
	}
	if !NetworksOverlap("tcp,udp", "udp") || !NetworksOverlap("tcp", "tcp") || NetworksOverlap("tcp", "udp") {
		t.Error("unexpected NetworksOverlap result")
	}
	if got := FormatHostPort("2001:db8::1", "443"); got != "[2001:db8::1]:443" {
		t.Fatalf("FormatHostPort IPv6 = %q", got)
	}
	if got := FormatHostPort("example.com", "443"); got != "example.com:443" {
		t.Fatalf("FormatHostPort domain = %q", got)
	}
}

func TestDomainUUIDAndSS2022Key(t *testing.T) {
	if !Domain("example.com") || !Domain("sub.example.com") || Domain("bad_domain") || Domain("1.2.3.4") {
		t.Error("unexpected Domain result")
	}
	if !DomainOrIP("1.2.3.4") || !DomainOrIP("2001:db8::1") || !DomainOrIP("example.com") {
		t.Error("unexpected DomainOrIP result")
	}
	if !UUID("123e4567-e89b-12d3-a456-426614174000") || UUID("not-a-uuid") {
		t.Error("unexpected UUID result")
	}
	if !SS2022Key("AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=") || SS2022Key("short") {
		t.Error("unexpected SS2022Key result")
	}
}

func TestChineseEmailLabel(t *testing.T) {
	for _, name := range []string{"张三", "用户_01-test+家@example.com", strings.Repeat("中", 42) + "ab"} {
		if !EmailLabel(name) || !SafeStatsLabel(name) {
			t.Errorf("expected valid username and stats label %q", name)
		}
	}
	for _, name := range []string{"张 三", "张/三", "张>>>三", "张\n三", "张🙂", strings.Repeat("中", 43)} {
		if EmailLabel(name) {
			t.Errorf("unexpected valid username %q", name)
		}
	}
}
