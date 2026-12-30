package hysteria2

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

var errFirewallRead = errors.New("无法检查外部 UDP 转发规则")

// Inspect numeric rules only. Never change tables or chains owned by other tools.
func (m *Manager) checkExternalNAT(address string, start, end int) error {
	ip, _ := netip.ParseAddr(address)
	for _, backend := range []string{"nft", "iptables", "ip6tables"} {
		if ip.IsValid() && !ip.IsUnspecified() && (backend == "iptables" && ip.Unmap().Is6() || backend == "ip6tables" && ip.Unmap().Is4()) {
			continue
		}
		if !m.Platform.CommandExists(backend) {
			continue
		}
		args := []string{"-t", "nat", "-S"}
		if backend == "nft" {
			args = []string{"-n", "list", "ruleset"}
		}
		res, err := m.Platform.RunTimeout(5*time.Second, backend, args...)
		if err != nil {
			return fmt.Errorf("%w（%s）：%v", errFirewallRead, backend, err)
		}
		if err := externalConflict(backend, res.Stdout, address, start, end); err != nil {
			return err
		}
	}
	return nil
}

var (
	tableHeader = regexp.MustCompile(`^table\s+(inet|ip6|ip)\s+([^\s{]+)`)
	chainHeader = regexp.MustCompile(`\bchain\s+([^\s{]+)\s*\{`)
	nftDest     = regexp.MustCompile(`\b(ip6?)\s+daddr\s+(\{[^}]+\}|[0-9a-fA-F:./]+)`)
	nftPorts    = regexp.MustCompile(`\b(?:udp|th)\s+dport\s+(\{[^}]+\}|[0-9]+(?:-[0-9]+)?)`)
	nftAction   = regexp.MustCompile(`\b(dnat|redirect)\b`)
	quotedText  = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
)

func destinationMatches(address, family, dest string) bool {
	ip, err := netip.ParseAddr(address)
	if err != nil || ip.IsUnspecified() {
		return true
	}
	ip = ip.Unmap()
	if family == "ip" && !ip.Is4() || family == "ip6" && !ip.Is6() {
		return false
	}
	if dest == "" {
		return true
	}
	for _, part := range strings.Split(strings.Trim(dest, "{}"), ",") {
		item := strings.TrimSpace(part)
		if prefix, err := netip.ParsePrefix(item); err == nil {
			if prefix.Contains(ip) {
				return true
			}
		} else if validate.AddressesOverlap(address, item) {
			return true
		}
	}
	return false
}

// externalConflict checks direct UDP DNAT/REDIRECT rules, including numeric
// port sets. A managed table is already accounted for by HopRows.
func externalConflict(backend, rules, address string, start, end int) error {
	var table, chain, family string
	var outputChain bool
	for _, line := range strings.Split(rules, "\n") {
		line = strings.TrimSpace(quotedText.ReplaceAllString(line, ""))
		var dest, ports, source string
		if backend == "nft" {
			if strings.HasPrefix(line, "table ") {
				table, chain, family = "", "", ""
				if header := tableHeader.FindStringSubmatch(line); header != nil {
					family, table = header[1], header[2]
				}
			}
			if header := chainHeader.FindStringSubmatch(line); header != nil {
				chain = header[1]
				outputChain = false
			}
			if strings.Contains(line, "hook output ") {
				outputChain = true
			}
			if outputChain || table == "" || family == "inet" && table == nftTableName || chain == iptablesChainName || !nftAction.MatchString(line) {
				continue
			}
			if !strings.Contains(line, "udp dport") && !strings.Contains(line, "l4proto udp") {
				continue
			}
			match := nftPorts.FindStringSubmatch(line)
			if match == nil {
				continue
			}
			ports = match[1]
			ruleFamily := family
			if d := nftDest.FindStringSubmatch(line); d != nil {
				ruleFamily, dest = d[1], d[2]
			}
			if !destinationMatches(address, ruleFamily, dest) {
				continue
			}
			source = "nftables " + table + "/" + chain
		} else {
			fields := strings.Fields(line)
			if len(fields) < 4 || fields[0] != "-A" || fields[1] == "OUTPUT" || fields[1] == iptablesChainName {
				continue
			}
			family = "ip"
			if backend == "ip6tables" {
				family = "ip6"
			}
			var target, proto string
			for i := 2; i+1 < len(fields); i++ {
				switch fields[i] {
				case "-p":
					proto = fields[i+1]
				case "-j":
					target = fields[i+1]
				case "-d":
					dest = fields[i+1]
				case "--dport", "--dports", "--destination-port":
					ports = fields[i+1]
				}
			}
			if proto != "udp" || (target != "DNAT" && target != "REDIRECT") || !destinationMatches(address, family, dest) {
				continue
			}
			source = backend + " " + fields[1]
		}
		for _, part := range strings.Split(strings.Trim(ports, "{}"), ",") {
			item := strings.ReplaceAll(strings.TrimSpace(part), ":", "-")
			lo, hi, ok := validate.ParsePortRange(item)
			if !ok {
				lo, ok = validate.ParsePort(item)
				hi = lo
			}
			if ok && start <= hi && end >= lo {
				return fmt.Errorf("此地址的端口跳跃范围与外部规则 %s 的 UDP %s 重叠，请更换范围。", source, item)
			}
		}
	}
	return nil
}
