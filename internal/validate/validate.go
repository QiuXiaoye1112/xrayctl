package validate

import (
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const maxLabelBytes = 128

var (
	reTag            = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	rePortRange      = regexp.MustCompile(`^([0-9]{1,5})-([0-9]{1,5})$`)
	reDomainLabel    = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	reDomainTLD      = regexp.MustCompile(`^[A-Za-z]{2,63}$`)
	reEmailLabel     = regexp.MustCompile(`^[A-Za-z0-9\p{Han}_.@+-]+$`)
	reEmailAddress   = regexp.MustCompile(`^[^[:space:]@]+@[^[:space:]@]+\.[^[:space:]@]+$`)
	reUUID           = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	reCertIdentifier = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)
	reCertLabel      = regexp.MustCompile(`^(\*\.)?[A-Za-z0-9.-]+$`)
	reIPv6Chars      = regexp.MustCompile(`^[0-9A-Fa-f:]+$`)
	reBase64Key44    = regexp.MustCompile(`^[A-Za-z0-9+/]{43}=$`)
	reControlOrTab   = regexp.MustCompile(`[\r\n\t]`)
)

// Tag validates an inbound or outbound tag name.
func Tag(v string) bool {
	return reTag.MatchString(v)
}

// Port validates a TCP/UDP port number string (1..65535).
func Port(v string) bool {
	_, ok := ParsePort(v)
	return ok
}

// ParsePort parses a TCP/UDP port string (1..65535).
func ParsePort(v string) (int, bool) {
	if v == "" || len(v) > 5 {
		return 0, false
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 65535 {
		return 0, false
	}
	return n, true
}

// ParsePortRange parses "start-end" where 1 <= start < end <= 65535.
func ParsePortRange(v string) (int, int, bool) {
	m := rePortRange.FindStringSubmatch(v)
	if m == nil {
		return 0, 0, false
	}
	start, ok1 := ParsePort(m[1])
	end, ok2 := ParsePort(m[2])
	if !ok1 || !ok2 || start >= end {
		return 0, 0, false
	}
	return start, end, true
}

// PortRange validates a port range "start-end" where start < end.
func PortRange(v string) bool {
	_, _, ok := ParsePortRange(v)
	return ok
}

// PortInRange checks whether port lies within "start-end" inclusive.
func PortInRange(port int, rangeStr string) bool {
	start, end, ok := ParsePortRange(rangeStr)
	if !ok || port < 1 || port > 65535 {
		return false
	}
	return port >= start && port <= end
}

// IPv4 validates a strict dotted-quad IPv4 literal.
func IPv4(v string) bool {
	addr, err := netip.ParseAddr(v)
	return err == nil && addr.Is4()
}

// IPLiteral validates an IPv4 or IPv6 literal (without zone or brackets).
func IPLiteral(v string) bool {
	if IPv4(v) {
		return true
	}
	if !strings.Contains(v, ":") || len(v) > 45 || !reIPv6Chars.MatchString(v) {
		// Also accept IPv4-mapped IPv6 literals via netip.
		addr, err := netip.ParseAddr(v)
		return err == nil && addr.Is6() && addr.Zone() == ""
	}
	addr, err := netip.ParseAddr(v)
	return err == nil && addr.Is6() && addr.Zone() == ""
}

// NormalizeSocketIP canonicalizes IPv4, IPv6, and IPv4-mapped IPv6 addresses
// for equality and overlap comparisons. Matches Bash normalize_socket_ip output.
func NormalizeSocketIP(address string) (string, error) {
	if address == "" {
		return "", fmt.Errorf("empty address")
	}
	addr, err := netip.ParseAddr(address)
	if err != nil || addr.Zone() != "" {
		return "", fmt.Errorf("invalid IP address: %q", address)
	}
	if addr.Is4() {
		return addr.String(), nil
	}
	if addr.Is4In6() {
		return addr.Unmap().String(), nil
	}
	if addr.IsUnspecified() {
		return "::", nil
	}
	// Format as full 8x4 lowercase hex groups to match legacy nft/test expectations.
	b := addr.As16()
	return fmt.Sprintf("%02x%02x:%02x%02x:%02x%02x:%02x%02x:%02x%02x:%02x%02x:%02x%02x:%02x%02x",
		b[0], b[1], b[2], b[3], b[4], b[5], b[6], b[7],
		b[8], b[9], b[10], b[11], b[12], b[13], b[14], b[15]), nil
}

// AddressesOverlap reports whether two listener bind addresses can conflict.
// Wildcards (0.0.0.0, ::, or unparseable) overlap with any address.
func AddressesOverlap(first, second string) bool {
	n1, err1 := NormalizeSocketIP(first)
	if err1 != nil {
		n1 = "*"
	}
	n2, err2 := NormalizeSocketIP(second)
	if err2 != nil {
		n2 = "*"
	}
	switch n1 {
	case "0.0.0.0", "::", "*":
		return true
	}
	switch n2 {
	case "0.0.0.0", "::", "*":
		return true
	}
	return n1 == n2
}

// NetworksOverlap reports whether two comma-separated network specs share tcp or udp.
func NetworksOverlap(first, second string) bool {
	f := "," + first + ","
	s := "," + second + ","
	return (strings.Contains(f, ",tcp,") && strings.Contains(s, ",tcp,")) ||
		(strings.Contains(f, ",udp,") && strings.Contains(s, ",udp,"))
}

// Domain validates a DNS domain name (no leading wildcard, must have at least one dot).
func Domain(v string) bool {
	if len(v) == 0 || len(v) > 253 || !strings.Contains(v, ".") {
		return false
	}
	if strings.HasPrefix(v, ".") || strings.HasSuffix(v, ".") || strings.Contains(v, "..") {
		return false
	}
	labels := strings.Split(v, ".")
	for _, label := range labels {
		if !reDomainLabel.MatchString(label) {
			return false
		}
	}
	return reDomainTLD.MatchString(labels[len(labels)-1])
}

// DomainOrIP validates a DNS domain or IPv4/IPv6 literal.
func DomainOrIP(v string) bool {
	return Domain(v) || IPLiteral(v)
}

// EmailLabel validates a client label / username (1..128 UTF-8 bytes).
func EmailLabel(v string) bool {
	return len(v) <= maxLabelBytes && reEmailLabel.MatchString(v)
}

// SafeStatsLabel checks that a user label or email can safely be encoded in
// Xray StatsService metric names ("user>>><id>>>>traffic>>>...").
func SafeStatsLabel(v string) bool {
	if len(v) == 0 || len(v) > maxLabelBytes {
		return false
	}
	if reControlOrTab.MatchString(v) || strings.Contains(v, ">>>") {
		return false
	}
	return true
}

// EmailAddress validates a Let's Encrypt contact email address.
func EmailAddress(v string) bool {
	return reEmailAddress.MatchString(v)
}

// Path validates a URL transport path (starts with '/', no whitespace).
func Path(v string) bool {
	if !strings.HasPrefix(v, "/") {
		return false
	}
	for _, r := range v {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			return false
		}
	}
	return true
}

// UUID validates a standard 8-4-4-4-12 hexadecimal UUID.
func UUID(v string) bool {
	return reUUID.MatchString(v)
}

// RealityTarget validates "host:port" for REALITY destination.
func RealityTarget(v string) bool {
	idx := strings.LastIndex(v, ":")
	if idx <= 0 || idx == len(v)-1 {
		return false
	}
	host := v[:idx]
	port := v[idx+1:]
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	return DomainOrIP(host) && Port(port)
}

// ProxyAddress validates a non-empty outbound proxy server address without whitespace.
func ProxyAddress(v string) bool {
	if v == "" {
		return false
	}
	for _, r := range v {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			return false
		}
	}
	return true
}

// CertIdentifier validates a managed certificate identifier (alphanumeric, dot, dash).
func CertIdentifier(v string) bool {
	if v == "" || strings.Contains(v, "..") || strings.HasPrefix(v, ".") || strings.HasPrefix(v, "-") {
		return false
	}
	return reCertIdentifier.MatchString(v)
}

// CertLabel validates a certificate subject/wildcard label.
func CertLabel(v string) bool {
	return reCertLabel.MatchString(v)
}

// SS2022Key validates a base64-encoded 32-byte SS2022 key (44 chars ending with '=').
func SS2022Key(v string) bool {
	return reBase64Key44.MatchString(v)
}

// ReadableFile checks that path points to an existing regular readable file.
func ReadableFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// FormatHostPort formats an IP or hostname with port, bracketing IPv6 addresses.
func FormatHostPort(host string, port string) string {
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		return "[" + host + "]:" + port
	}
	return host + ":" + port
}
