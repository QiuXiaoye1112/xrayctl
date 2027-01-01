package hysteria2

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

const (
	defaultHopRange    = "30000-50000"
	nftTableName       = "xrayctl_hy2_hop"
	iptablesChainName  = "XRAYCTL_HY2_HOP"
	restoreServiceName = "xrayctl-hy2-hop-restore"
)

// HopEntry represents one enabled port-hopping NAT forwarding rule.
type HopEntry struct {
	Tag    string
	Range  string
	Listen string
	Target int
}

// Manager implements the Hysteria2 port-hopping and bandwidth Extension.
type Manager struct {
	extension.BaseExtension
	Paths     *config.Paths
	Platform  *platform.Manager
	Store     *state.Store
	Term      *ui.Terminal
	Protocols *protocol.Registry
	Ext       *extension.Registry

	InstallQuickCommand func() error
}

// New creates a Hysteria2 Extension manager.
func New(paths *config.Paths, plat *platform.Manager, store *state.Store, term *ui.Terminal, protoReg *protocol.Registry, extReg *extension.Registry) *Manager {
	if protoReg == nil {
		protoReg = store.Protocols
	}
	if extReg == nil {
		extReg = extension.DefaultRegistry
	}
	return &Manager{
		Paths:     paths,
		Platform:  plat,
		Store:     store,
		Term:      term,
		Protocols: protoReg,
		Ext:       extReg,
	}
}

func (m *Manager) Name() string { return "hy2_hop" }

// HopRangeForTag reads meta.inbounds[tag].hysteria2PortHopping.range.
func (m *Manager) HopRangeForTag(tag string) string {
	return HopRangeFromMeta(m.Store.ReadMetaOrEmpty(), tag)
}

// HopRangeFromMeta extracts an enabled port-hopping range from metadata.
func HopRangeFromMeta(meta map[string]any, tag string) string {
	hp := jsonx.Map(jsonx.InboundMeta(meta, tag), "hysteria2PortHopping")
	if hp == nil || !jsonx.Bool(hp, "enabled") {
		return ""
	}
	return jsonx.String(hp, "range")
}

// HopRows extracts all enabled Hysteria2 hopping rules from cfg and meta.
func HopRows(cfg, meta map[string]any) []HopEntry {
	inbounds := jsonx.Map(meta, "inbounds")
	if inbounds == nil {
		return nil
	}
	var rows []HopEntry
	for tag, raw := range inbounds {
		entryMeta, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		hp := jsonx.Map(entryMeta, "hysteria2PortHopping")
		if hp == nil || !jsonx.Bool(hp, "enabled") {
			continue
		}
		r := jsonx.String(hp, "range")
		if r == "" {
			continue
		}
		_, inb := jsonx.FindInbound(cfg, tag)
		if inb == nil || jsonx.String(inb, "protocol") != "hysteria" {
			continue
		}
		port, _ := jsonx.Int(inb, "port")
		listen := jsonx.StringOr(inb, "listen", "0.0.0.0")
		rows = append(rows, HopEntry{Tag: tag, Range: r, Listen: listen, Target: port})
	}
	// Keep both the transaction signature and firewall output deterministic.
	sort.Slice(rows, func(i, j int) bool { return rows[i].Tag < rows[j].Tag })
	return rows
}

func rowsSignature(rows []HopEntry) string {
	var b strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&b, "%s\t%s\t%s\t%d\n", r.Tag, r.Range, r.Listen, r.Target)
	}
	return b.String()
}

// PortInAnyHopRange checks whether port overlaps any enabled hop range on address.
func PortInAnyHopRange(port int, address, exceptTag string, cfg, meta map[string]any) bool {
	for _, row := range HopRows(cfg, meta) {
		if row.Tag == exceptTag {
			continue
		}
		if validate.PortInRange(port, row.Range) && validate.AddressesOverlap(address, row.Listen) {
			return true
		}
	}
	return false
}

// CheckConflicts verifies range does not collide with other hop ranges, UDP inbounds, or OS UDP sockets.
func (m *Manager) CheckConflicts(rangeStr, exceptTag, address string, cfg, meta map[string]any) error {
	start, end, ok := validate.ParsePortRange(rangeStr)
	if !ok {
		return errors.New("格式：起始端口-结束端口，起始端口必须小于结束端口。")
	}
	for _, row := range HopRows(cfg, meta) {
		if row.Tag == exceptTag {
			continue
		}
		es, ee, ok := validate.ParsePortRange(row.Range)
		if !ok {
			continue
		}
		if start <= ee && end >= es && validate.AddressesOverlap(address, row.Listen) {
			return fmt.Errorf("此地址的端口跳跃范围与入站 %s 的 %s 重叠。", row.Tag, row.Range)
		}
	}
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		tag := jsonx.String(inb, "tag")
		if tag == exceptTag {
			continue
		}
		netw := m.Protocols.SocketNetwork(inb)
		if !validate.NetworksOverlap("udp", netw) {
			continue
		}
		listen, port := m.Ext.EffectiveSocket(inb, meta)
		if port > 0 && validate.PortInRange(port, rangeStr) && validate.AddressesOverlap(address, listen) {
			return fmt.Errorf("跳跃范围覆盖了入站 %s 的 UDP 监听端口 %d。", tag, port)
		}
	}
	for _, sock := range m.Platform.ListListeningSockets() {
		if sock.Proto != "udp" {
			continue
		}
		if validate.PortInRange(sock.Port, rangeStr) && validate.AddressesOverlap(address, sock.Addr) {
			return errors.New("跳跃范围覆盖了此地址上正在使用的 UDP 端口。")
		}
	}
	return m.checkExternalNAT(address, start, end)
}

func (m *Manager) udpPortInUse(port int, address, exceptTag string, cfg, meta map[string]any) bool {
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := raw.(map[string]any)
		if !ok || jsonx.String(inb, "tag") == exceptTag {
			continue
		}
		if !validate.NetworksOverlap("udp", m.Protocols.SocketNetwork(inb)) {
			continue
		}
		listen, p := m.Ext.EffectiveSocket(inb, meta)
		if p == port && validate.AddressesOverlap(address, listen) {
			return true
		}
	}
	for _, sock := range m.Platform.ListListeningSockets() {
		if sock.Proto == "udp" && sock.Port == port && validate.AddressesOverlap(address, sock.Addr) {
			return true
		}
	}
	return false
}

func (m *Manager) internalPortAvailable(port int, hopRange, address, exceptTag string, cfg, meta map[string]any) bool {
	if port < 1 || port > 65535 {
		return false
	}
	if validate.PortInRange(port, defaultHopRange) || validate.PortInRange(port, hopRange) {
		return false
	}
	if PortInAnyHopRange(port, address, exceptTag, cfg, meta) {
		return false
	}
	return !m.udpPortInUse(port, address, exceptTag, cfg, meta)
}

// PickInternalPort selects an available internal UDP port outside hopping ranges.
func (m *Manager) PickInternalPort(hopRange, address, exceptTag string, cfg, meta map[string]any) (int, error) {
	var b [2]byte
	for i := 0; i < 256; i++ {
		_, _ = rand.Read(b[:])
		cand := 10000 + int(binary.BigEndian.Uint16(b[:]))%55536
		if m.internalPortAvailable(cand, hopRange, address, exceptTag, cfg, meta) {
			return cand, nil
		}
	}
	for cand := 10000; cand <= 65535; cand++ {
		if m.internalPortAvailable(cand, hopRange, address, exceptTag, cfg, meta) {
			return cand, nil
		}
	}
	return 0, errors.New("找不到可用的内部监听端口。")
}

// PromptHopping drives the interactive port-hopping wizard step for Hysteria2.
func (m *Manager) PromptHopping(tag, listen string) (int, string, bool, error) {
	cfg, _ := m.Store.ReadConfig()
	if cfg == nil {
		cfg = map[string]any{"inbounds": []any{}}
	}
	meta := m.Store.ReadMetaOrEmpty()
	defRange := defaultHopRange
	if m.CheckConflicts(defRange, tag, listen, cfg, meta) != nil {
		defRange = ""
	}
	var hopRange string
	for {
		var err error
		hopRange, err = m.Term.Field("range").PromptValue("端口跳跃范围", defRange)
		if err != nil {
			return 0, "", false, err
		}
		if !validate.PortRange(hopRange) {
			m.Term.Warn("格式：起始端口-结束端口，起始端口必须小于结束端口。")
			continue
		}
		if err := m.CheckConflicts(hopRange, tag, listen, cfg, meta); err != nil {
			if errors.Is(err, errFirewallRead) {
				return 0, "", false, err
			}
			m.Term.Warn(err.Error())
			continue
		}
		break
	}
	for {
		raw, err := m.Term.Field("port").PromptOptionalValue("内部监听端口（留空自动选择）")
		if err != nil {
			return 0, "", false, err
		}
		if raw == "" {
			port, err := m.PickInternalPort(hopRange, listen, tag, cfg, meta)
			if err != nil {
				m.Term.Warn("找不到可用的内部监听端口，请手动指定端口。")
				continue
			}
			return port, hopRange, true, nil
		}
		port, ok := validate.ParsePort(raw)
		if !ok {
			m.Term.Warn("端口必须为 1-65535。")
			continue
		}
		if validate.PortInRange(port, hopRange) || PortInAnyHopRange(port, listen, tag, cfg, meta) {
			m.Term.Warn("内部监听端口不能落在此地址的跳跃范围内。")
			continue
		}
		if m.udpPortInUse(port, listen, tag, cfg, meta) {
			m.Term.Warn(fmt.Sprintf("所选监听地址的 UDP 端口 %d 已被占用，请换一个端口。", port))
			continue
		}
		return port, hopRange, true, nil
	}
}

// BuildNftBatch builds the atomic nftables batch script for the active hopping rules.
func BuildNftBatch(rows []HopEntry, deleteExisting bool) (string, error) {
	var b strings.Builder
	if deleteExisting {
		fmt.Fprintf(&b, "delete table inet %s\n", nftTableName)
	}
	fmt.Fprintf(&b, "add table inet %s\n", nftTableName)
	fmt.Fprintf(&b, "add chain inet %s prerouting { type nat hook prerouting priority dstnat; policy accept; }\n", nftTableName)
	for _, r := range rows {
		if r.Target <= 0 {
			continue
		}
		start, end, ok := validate.ParsePortRange(r.Range)
		if !ok {
			return "", fmt.Errorf("invalid hop range: %s", r.Range)
		}
		ip, err := validate.NormalizeSocketIP(r.Listen)
		if err != nil {
			return "", err
		}
		rng := fmt.Sprintf("%d-%d", start, end)
		switch {
		case ip == "0.0.0.0" || ip == "::":
			fmt.Fprintf(&b, "add rule inet %s prerouting udp dport %s redirect to :%d\n", nftTableName, rng, r.Target)
		case strings.Contains(ip, ":"):
			fmt.Fprintf(&b, "add rule inet %s prerouting ip6 daddr %s udp dport %s dnat ip6 to [%s]:%d\n", nftTableName, ip, rng, ip, r.Target)
		default:
			fmt.Fprintf(&b, "add rule inet %s prerouting ip daddr %s udp dport %s dnat ip to %s:%d\n", nftTableName, ip, rng, ip, r.Target)
		}
	}
	return b.String(), nil
}

// ClearRules removes nftables and iptables NAT rules managed by xrayctl.
func (m *Manager) ClearRules() error {
	if m.Platform.CommandExists("nft") {
		if _, err := m.Platform.Run("nft", "list", "table", "inet", nftTableName); err == nil {
			if _, err := m.Platform.Run("nft", "delete", "table", "inet", nftTableName); err != nil {
				return err
			}
		}
	}
	return m.clearIPTablesRules()
}

func (m *Manager) clearIPTablesRules() error {
	for _, cmd := range []string{"iptables", "ip6tables"} {
		if !m.Platform.CommandExists(cmd) {
			continue
		}
		for {
			if _, err := m.Platform.Run(cmd, "-t", "nat", "-C", "PREROUTING", "-p", "udp", "-j", iptablesChainName); err != nil {
				break
			}
			if _, err := m.Platform.Run(cmd, "-t", "nat", "-D", "PREROUTING", "-p", "udp", "-j", iptablesChainName); err != nil {
				return err
			}
		}
		for {
			if _, err := m.Platform.Run(cmd, "-t", "nat", "-C", "PREROUTING", "-j", iptablesChainName); err != nil {
				break
			}
			if _, err := m.Platform.Run(cmd, "-t", "nat", "-D", "PREROUTING", "-j", iptablesChainName); err != nil {
				return err
			}
		}
		if _, err := m.Platform.Run(cmd, "-t", "nat", "-S", iptablesChainName); err == nil {
			if _, err := m.Platform.Run(cmd, "-t", "nat", "-F", iptablesChainName); err != nil {
				return err
			}
			if _, err := m.Platform.Run(cmd, "-t", "nat", "-X", iptablesChainName); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Manager) ensureBackend() error {
	if m.Platform.CommandExists("nft") || m.Platform.CommandExists("iptables") || m.Platform.CommandExists("ip6tables") {
		return nil
	}
	m.Term.Info("端口跳跃需要 nftables/iptables，正在安装 nftables...")
	if err := m.Platform.InstallPackages("nftables"); err != nil || !m.Platform.CommandExists("nft") {
		return errors.New("nftables 安装失败，无法启用 Hysteria2 端口跳跃。")
	}
	return nil
}

// RestoreAll re-applies all active Hysteria2 NAT port-hopping rules from live config/meta.
func (m *Manager) RestoreAll() error {
	if !platform.IsLinux() {
		return nil
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return m.ClearRules()
	}
	meta := m.Store.ReadMetaOrEmpty()
	rows := HopRows(cfg, meta)
	if len(rows) == 0 {
		return m.ClearRules()
	}
	if err := m.ensureBackend(); err != nil {
		return err
	}
	if m.Platform.CommandExists("nft") {
		_, existsErr := m.Platform.Run("nft", "list", "table", "inet", nftTableName)
		script, err := BuildNftBatch(rows, existsErr == nil)
		if err != nil {
			return err
		}
		tmp, err := m.Store.TempJSONFile()
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(tmp) }()
		if err := os.WriteFile(tmp, []byte(script), 0o600); err != nil {
			return err
		}
		if _, err := m.Platform.Run("nft", "-f", tmp); err != nil {
			return err
		}
		return m.clearIPTablesRules()
	}
	// Fallback to iptables/ip6tables.
	for _, r := range rows {
		if r.Target <= 0 {
			continue
		}
		ip, err := validate.NormalizeSocketIP(r.Listen)
		if err != nil {
			return err
		}
		if strings.Contains(ip, ":") && ip != "::" && !m.Platform.CommandExists("ip6tables") {
			return errors.New("IPv6 端口跳跃需要 ip6tables。")
		}
		if !strings.Contains(ip, ":") && ip != "0.0.0.0" && !m.Platform.CommandExists("iptables") {
			return errors.New("IPv4 端口跳跃需要 iptables。")
		}
	}
	for _, cmd := range []string{"iptables", "ip6tables"} {
		if !m.Platform.CommandExists(cmd) {
			continue
		}
		_, _ = m.Platform.Run(cmd, "-t", "nat", "-N", iptablesChainName)
		if _, err := m.Platform.Run(cmd, "-t", "nat", "-F", iptablesChainName); err != nil {
			return err
		}
		if _, err := m.Platform.Run(cmd, "-t", "nat", "-C", "PREROUTING", "-p", "udp", "-j", iptablesChainName); err != nil {
			if _, err := m.Platform.Run(cmd, "-t", "nat", "-A", "PREROUTING", "-p", "udp", "-j", iptablesChainName); err != nil {
				return err
			}
		}
	}
	for _, r := range rows {
		if r.Target <= 0 {
			continue
		}
		start, end, ok := validate.ParsePortRange(r.Range)
		if !ok {
			return fmt.Errorf("invalid hop range: %s", r.Range)
		}
		ip, err := validate.NormalizeSocketIP(r.Listen)
		if err != nil {
			return err
		}
		portRangeArg := fmt.Sprintf("%d:%d", start, end)
		targetStr := strconv.Itoa(r.Target)
		for _, cmd := range []string{"iptables", "ip6tables"} {
			if !m.Platform.CommandExists(cmd) {
				continue
			}
			var args []string
			switch {
			case ip == "0.0.0.0" || ip == "::":
				args = []string{"-t", "nat", "-A", iptablesChainName, "-p", "udp", "--dport", portRangeArg, "-j", "REDIRECT", "--to-ports", targetStr}
			case strings.Contains(ip, ":"):
				if cmd != "ip6tables" {
					continue
				}
				args = []string{"-t", "nat", "-A", iptablesChainName, "-d", ip, "-p", "udp", "--dport", portRangeArg, "-j", "DNAT", "--to-destination", fmt.Sprintf("[%s]:%d", ip, r.Target)}
			default:
				if cmd != "iptables" {
					continue
				}
				args = []string{"-t", "nat", "-A", iptablesChainName, "-d", ip, "-p", "udp", "--dport", portRangeArg, "-j", "DNAT", "--to-destination", fmt.Sprintf("%s:%d", ip, r.Target)}
			}
			if _, err := m.Platform.Run(cmd, args...); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Manager) bootServiceEnsure() error {
	if _, err := os.Stat(m.Paths.QuickCommand); err != nil && m.InstallQuickCommand != nil {
		if err := m.InstallQuickCommand(); err != nil {
			return err
		}
	}
	switch m.Platform.DetectInitSystem() {
	case platform.InitSystemd:
		if err := os.MkdirAll(m.Paths.SystemdUnitDir, 0o755); err != nil {
			return err
		}
		unit := fmt.Sprintf(`[Unit]
Description=Restore xrayctl Hysteria2 port hopping NAT rules
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
ExecStart=%s internal-hy2-hop-restore
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
`, m.Paths.QuickCommand)
		path := filepath.Join(m.Paths.SystemdUnitDir, restoreServiceName+".service")
		if err := os.WriteFile(path, []byte(unit), 0o644); err != nil {
			return err
		}
		m.Platform.DaemonReload()
		return m.Platform.ServiceEnable(restoreServiceName)
	case platform.InitOpenRC:
		if err := os.MkdirAll(m.Paths.OpenRCInitDir, 0o755); err != nil {
			return err
		}
		rc := fmt.Sprintf(`#!/sbin/openrc-run
name="%s"
description="Restore xrayctl Hysteria2 port hopping NAT rules"
depend() { need net; }
start() { "%s" internal-hy2-hop-restore; }
`, restoreServiceName, m.Paths.QuickCommand)
		path := filepath.Join(m.Paths.OpenRCInitDir, restoreServiceName)
		if err := os.WriteFile(path, []byte(rc), 0o755); err != nil {
			return err
		}
		return m.Platform.ServiceEnable(restoreServiceName)
	default:
		return nil
	}
}

func (m *Manager) bootServiceRemove() {
	m.Platform.ServiceDisableNow(restoreServiceName)
	_ = os.Remove(filepath.Join(m.Paths.SystemdUnitDir, restoreServiceName+".service"))
	_ = os.Remove(filepath.Join(m.Paths.OpenRCInitDir, restoreServiceName))
	m.Platform.DaemonReload()
}

// Sync reconciles NAT rules and the boot-time restore service.
func (m *Manager) Sync() error {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		_ = m.ClearRules()
		m.bootServiceRemove()
		return nil
	}
	rows := HopRows(cfg, m.Store.ReadMetaOrEmpty())
	if len(rows) > 0 {
		if err := m.RestoreAll(); err != nil {
			return err
		}
		return m.bootServiceEnsure()
	}
	if err := m.ClearRules(); err != nil {
		return err
	}
	m.bootServiceRemove()
	return nil
}

// ModifyBandwidth interactively updates brutalUp/brutalDown on a Hysteria2 inbound.
func (m *Manager) ModifyBandwidth(tag string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil || jsonx.String(inb, "protocol") != "hysteria" {
		return fmt.Errorf("找不到 Hysteria2 入站：%s", tag)
	}
	qp := jsonx.MapAt(inb, "streamSettings", "finalmask", "quicParams")
	m.Term.Section("修改上下行限速")
	m.Term.KV("当前上行", Hy2BandwidthDisplay(jsonx.String(qp, "brutalUp")), 12)
	m.Term.KV("当前下行", Hy2BandwidthDisplay(jsonx.String(qp, "brutalDown")), 12)
	_, _ = fmt.Fprintln(m.Term.Out, "\n  回车保留当前设置，输入 0 表示不限。")
	up, err := promptNonNegInt(m.Term.Field("up"), "上行限速 (Mbps)")
	if err != nil {
		return err
	}
	down, err := promptNonNegInt(m.Term.Field("down"), "下行限速 (Mbps)")
	if err != nil {
		return err
	}
	if up == "" && down == "" {
		m.Term.Info("上下行限速未更改。")
		return nil
	}
	candidate := jsonx.Clone(cfg)
	_, cinb := jsonx.FindInbound(candidate, tag)
	ss := jsonx.EnsureMap(cinb, "streamSettings")
	fm := jsonx.EnsureMap(ss, "finalmask")
	cqp := jsonx.EnsureMap(fm, "quicParams")
	applyBW(cqp, "brutalUp", up)
	applyBW(cqp, "brutalDown", down)
	if len(cqp) == 0 {
		delete(fm, "quicParams")
		if len(fm) == 0 {
			delete(ss, "finalmask")
		}
	}
	if jsonx.Equal(cfg, candidate) {
		m.Term.Info("上下行限速未更改。")
		return nil
	}
	err = m.Store.Commit(candidate, nil)
	if err != nil {
		return err
	}
	m.Term.Info(fmt.Sprintf("入站 %s 的上下行限速已更新。", tag))
	return nil
}

func promptNonNegInt(term *ui.Terminal, label string) (string, error) {
	for {
		val, err := term.PromptOptionalValue(label)
		if err != nil {
			return "", err
		}
		if val == "" {
			return "", nil
		}
		n, err := strconv.Atoi(val)
		if err == nil && n >= 0 {
			return strconv.Itoa(n), nil
		}
		term.Warn("请输入非负整数，或直接回车保留当前设置。")
	}
}

func applyBW(qp map[string]any, field, val string) {
	if val == "" {
		return
	}
	if val == "0" {
		delete(qp, field)
		return
	}
	qp[field] = val + " mbps"
}

// ConfigureHopping interactively enables, modifies, or disables port hopping on tag.
func (m *Manager) ConfigureHopping(tag string, assumeYes bool) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil || jsonx.String(inb, "protocol") != "hysteria" {
		return errors.New("端口跳跃仅支持 Hysteria2 入站。")
	}
	meta := m.Store.ReadMetaOrEmpty()
	address := jsonx.StringOr(inb, "listen", "0.0.0.0")
	current := HopRangeFromMeta(meta, tag)
	choice := 1
	if m.Term.Has("off") {
		_, _ = m.Term.Answer("off")
		if current == "" {
			return nil
		}
		choice = 2
	} else if current != "" && !assumeYes {
		choice, err = m.Term.Choose("端口跳跃", "修改范围", "关闭端口跳跃")
		if err != nil {
			return err
		}
	}
	port, _ := jsonx.Int(inb, "port")
	oldPort := port
	newRange := ""
	if choice == 1 {
		def := current
		if def == "" && m.CheckConflicts(defaultHopRange, tag, address, cfg, meta) == nil {
			def = defaultHopRange
		}
		for {
			newRange, err = m.Term.Field("range").PromptValue("端口跳跃范围", def)
			if err != nil {
				return err
			}
			if !validate.PortRange(newRange) {
				m.Term.Warn("格式：起始端口-结束端口，起始端口必须小于结束端口。")
				continue
			}
			if err := m.CheckConflicts(newRange, tag, address, cfg, meta); err != nil {
				if errors.Is(err, errFirewallRead) {
					return err
				}
				m.Term.Warn(err.Error())
				continue
			}
			if validate.PortInRange(port, newRange) {
				nextPort, perr := m.PickInternalPort(newRange, address, tag, cfg, meta)
				if perr != nil {
					m.Term.Warn("新跳跃范围导致无法自动分配内部监听端口，请缩小范围。")
					continue
				}
				port = nextPort
			}
			break
		}
	}
	candidate := jsonx.Clone(cfg)
	_, cinb := jsonx.FindInbound(candidate, tag)
	cinb["port"] = port
	err = m.Store.Commit(candidate, &state.MetaMutator{
		Name: "hy2_hop",
		Tag:  tag,
		Apply: func(mObj map[string]any) error {
			inbMeta := jsonx.EnsureMap(jsonx.EnsureMap(mObj, "inbounds"), tag)
			if newRange == "" {
				delete(inbMeta, "hysteria2PortHopping")
			} else {
				inbMeta["hysteria2PortHopping"] = map[string]any{"enabled": true, "range": newRange}
			}
			return nil
		},
	})
	if err != nil {
		return err
	}
	if port != oldPort {
		m.Term.Info(fmt.Sprintf("端口跳跃：%s → UDP %d（原端口 %d 位于新范围内，已自动更换）。", newRange, port, oldPort))
	} else if newRange != "" {
		m.Term.Info(fmt.Sprintf("端口跳跃：%s → UDP %d", newRange, port))
	} else {
		m.Term.Info("端口跳跃已关闭。")
	}
	return nil
}

// --- Extension hook implementations ---

func (m *Manager) PortReserved(port int, address, exceptTag string, cfg, meta map[string]any) bool {
	return PortInAnyHopRange(port, address, exceptTag, cfg, meta)
}

func (m *Manager) ValidatePortConflict(port int, address, network, exceptTag string, cfg, meta map[string]any) error {
	if validate.NetworksOverlap("udp", network) && PortInAnyHopRange(port, address, exceptTag, cfg, meta) {
		return errors.New("该端口已被此地址的 Hysteria2 跳跃范围覆盖。")
	}
	return nil
}

func (m *Manager) ValidateAddressChange(tag, _ string, address string, port int, network string, cfg, meta map[string]any) error {
	if hr := HopRangeFromMeta(meta, tag); hr != "" {
		if err := m.CheckConflicts(hr, tag, address, cfg, meta); err != nil {
			return err
		}
		if port > 0 && validate.PortInRange(port, hr) {
			return errors.New("监听端口不能落在此地址的跳跃范围内。")
		}
	}
	if validate.NetworksOverlap("udp", network) && port > 0 && PortInAnyHopRange(port, address, tag, cfg, meta) {
		return errors.New("监听端口不能落在此地址的跳跃范围内。")
	}
	return nil
}

func (m *Manager) TxPrepare(ctx *extension.TxContext) error {
	ctx.Scratch["hy2_old_rows"] = rowsSignature(HopRows(ctx.ConfigSnapshot, ctx.MetaSnapshot))
	return nil
}

func (m *Manager) TxAfterWrite(ctx *extension.TxContext) error {
	oldSig, _ := ctx.Scratch["hy2_old_rows"].(string)
	newSig := rowsSignature(HopRows(ctx.CandidateCfg, ctx.SourceMeta))
	if oldSig != newSig {
		ctx.Scratch["hy2_changed"] = true
		if err := m.Sync(); err != nil {
			return errors.New("更新端口跳跃规则失败")
		}
	}
	return nil
}

func (m *Manager) TxRollback(ctx *extension.TxContext) error {
	if changed, _ := ctx.Scratch["hy2_changed"].(bool); changed {
		return m.Sync()
	}
	return nil
}

func (m *Manager) RestoreVerify(_, _ map[string]any) error   { return m.Sync() }
func (m *Manager) RestoreRollback(_, _ map[string]any) error { return m.Sync() }

func (m *Manager) Uninstall(phase string, _ map[string]any, step extension.UninstallStep) {
	if phase != "pre_xray" {
		return
	}
	step("清理 Hysteria2 端口跳跃", func() error {
		err := m.ClearRules()
		m.bootServiceRemove()
		return err
	})
}

func (m *Manager) ResidualPaths() []string {
	return []string{
		filepath.Join(m.Paths.SystemdUnitDir, restoreServiceName+".service"),
		filepath.Join(m.Paths.OpenRCInitDir, restoreServiceName),
	}
}
