package platform

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

// LocalIP describes a detected local interface address.
type LocalIP struct {
	Label string
	IP    string
	Iface string
	IsV6  bool
}

var virtualIfacePrefixes = []string{"docker", "br-", "veth", "virbr", "lo", "lxc", "cali", "flannel", "cilium"}

func isVirtualIface(name string) bool {
	for _, p := range virtualIfacePrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// DetectLocalIPs lists usable local IPv4/IPv6 addresses.
// When scope == "inbound", loopback and virtual interfaces are included;
// otherwise (outbound selector), only non-loopback non-virtual addresses are returned.
func DetectLocalIPs(scope string) []LocalIP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []LocalIP
	for _, iface := range ifaces {
		if scope != "inbound" && isVirtualIface(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP
			if v4 := ip.To4(); v4 != nil {
				s := v4.String()
				if scope != "inbound" && strings.HasPrefix(s, "127.") {
					continue
				}
				out = append(out, LocalIP{
					Label: s + " (IPv4)",
					IP:    s,
					Iface: iface.Name,
					IsV6:  false,
				})
				continue
			}
			if ip.IsLinkLocalUnicast() {
				continue
			}
			if scope != "inbound" && ip.IsLoopback() {
				continue
			}
			s := ip.String()
			out = append(out, LocalIP{
				Label: s + " (IPv6)",
				IP:    s,
				Iface: iface.Name,
				IsV6:  true,
			})
		}
	}
	return out
}

func probeURL(network, url string, timeout time.Duration) (string, error) {
	dialer := &net.Dialer{Timeout: timeout}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
	}
	client := &http.Client{Transport: tr, Timeout: timeout}
	resp, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func extractCFTraceIP(body string) string {
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(line, "ip=") {
			return strings.TrimSpace(strings.TrimPrefix(line, "ip="))
		}
	}
	return ""
}

// DetectPublicIPv4 probes public IPv4 endpoints.
func DetectPublicIPv4() (string, bool) {
	for _, u := range []string{"https://api.ipify.org", "https://checkip.amazonaws.com"} {
		body, err := probeURL("tcp4", u, 5*time.Second)
		if err == nil {
			ip := strings.TrimSpace(body)
			if validate.IPv4(ip) {
				return ip, true
			}
		}
	}
	if body, err := probeURL("tcp4", "https://www.cloudflare.com/cdn-cgi/trace", 5*time.Second); err == nil {
		ip := extractCFTraceIP(body)
		if validate.IPv4(ip) {
			return ip, true
		}
	}
	return "", false
}

// DetectPublicIPv6 probes public IPv6 endpoints.
func DetectPublicIPv6() (string, bool) {
	if body, err := probeURL("tcp6", "https://api6.ipify.org", 5*time.Second); err == nil {
		ip := strings.TrimSpace(body)
		if validate.IPLiteral(ip) && !validate.IPv4(ip) {
			return ip, true
		}
	}
	if body, err := probeURL("tcp6", "https://www.cloudflare.com/cdn-cgi/trace", 5*time.Second); err == nil {
		ip := extractCFTraceIP(body)
		if validate.IPLiteral(ip) && !validate.IPv4(ip) {
			return ip, true
		}
	}
	return "", false
}

// DetectPublicIP tries IPv4 first then IPv6.
func DetectPublicIP() (string, bool) {
	if ip, ok := DetectPublicIPv4(); ok {
		return ip, true
	}
	return DetectPublicIPv6()
}

// ListeningSocket represents a listening TCP or UDP socket on the host.
type ListeningSocket struct {
	Proto   string // "tcp" or "udp"
	Addr    string // normalized IP or "*"
	Port    int
	V6Only  bool
	Details string
}

// ListListeningSockets inspects active listeners using `ss` when available
// (for process ownership details) and falls back to /proc/net/{tcp,tcp6,udp,udp6}.
func (m *Manager) ListListeningSockets() []ListeningSocket {
	if m.CommandExists("ss") {
		res, err := m.Run("ss", "-H", "-lntupe")
		if err != nil || strings.TrimSpace(res.Stdout) == "" {
			res, err = m.Run("ss", "-H", "-lntup")
		}
		if err == nil && strings.TrimSpace(res.Stdout) != "" {
			return parseSSOutput(res.Stdout)
		}
	}
	var sockets []ListeningSocket
	for _, entry := range []struct {
		path  string
		proto string
		v6    bool
	}{
		{"/proc/net/tcp", "tcp", false},
		{"/proc/net/tcp6", "tcp", true},
		{"/proc/net/udp", "udp", false},
		{"/proc/net/udp6", "udp", true},
	} {
		sockets = append(sockets, parseProcNet(entry.path, entry.proto, entry.v6)...)
	}
	return sockets
}

func parseSSOutput(output string) []ListeningSocket {
	var sockets []ListeningSocket
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		proto := strings.ToLower(fields[0])
		if strings.HasPrefix(proto, "tcp") {
			proto = "tcp"
		} else if strings.HasPrefix(proto, "udp") {
			proto = "udp"
		} else {
			continue
		}
		endpoint := fields[4]
		idx := strings.LastIndex(endpoint, ":")
		if idx <= 0 || idx == len(endpoint)-1 {
			continue
		}
		port, ok := validate.ParsePort(endpoint[idx+1:])
		if !ok {
			continue
		}
		addr := endpoint[:idx]
		addr = strings.TrimPrefix(strings.TrimSuffix(addr, "]"), "[")
		if zoneIdx := strings.Index(addr, "%"); zoneIdx >= 0 {
			addr = addr[:zoneIdx]
		}
		sockets = append(sockets, ListeningSocket{
			Proto:   proto,
			Addr:    addr,
			Port:    port,
			V6Only:  strings.Contains(line, "v6only:1"),
			Details: line,
		})
	}
	return sockets
}

func parseProcNet(path, proto string, v6 bool) []ListeningSocket {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	var sockets []ListeningSocket
	scanner := bufio.NewScanner(f)
	first := true
	for scanner.Scan() {
		if first {
			first = false
			continue
		}
		fields := strings.Fields(scanner.Text())
		if len(fields) < 4 {
			continue
		}
		state := fields[3]
		if proto == "tcp" && state != "0A" {
			continue
		}
		if proto == "udp" && state != "07" {
			continue
		}
		parts := strings.Split(fields[1], ":")
		if len(parts) != 2 {
			continue
		}
		portVal, err := strconv.ParseUint(parts[1], 16, 16)
		if err != nil || portVal == 0 {
			continue
		}
		addr := decodeProcHexIP(parts[0], v6)
		sockets = append(sockets, ListeningSocket{
			Proto: proto,
			Addr:  addr,
			Port:  int(portVal),
		})
	}
	return sockets
}

func decodeProcHexIP(hexStr string, v6 bool) string {
	if !v6 && len(hexStr) == 8 {
		v, err := strconv.ParseUint(hexStr, 16, 32)
		if err != nil {
			return "*"
		}
		return fmt.Sprintf("%d.%d.%d.%d", byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
	}
	if v6 && len(hexStr) == 32 {
		var b [16]byte
		for w := 0; w < 4; w++ {
			chunk, err := strconv.ParseUint(hexStr[w*8:w*8+8], 16, 32)
			if err != nil {
				return "*"
			}
			b[w*4] = byte(chunk)
			b[w*4+1] = byte(chunk >> 8)
			b[w*4+2] = byte(chunk >> 16)
			b[w*4+3] = byte(chunk >> 24)
		}
		return net.IP(b[:]).String()
	}
	return "*"
}

// PortInUseLocal reports whether a local port is currently bound in /proc/net/{tcp,tcp6}.
func PortInUseLocal(port int) bool {
	hexPort := fmt.Sprintf(":%04X", port)
	for _, p := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		first := true
		for scanner.Scan() {
			if first {
				first = false
				continue
			}
			fields := strings.Fields(scanner.Text())
			if len(fields) >= 2 && strings.HasSuffix(fields[1], hexPort) {
				_ = f.Close()
				return true
			}
		}
		_ = f.Close()
	}
	return false
}
