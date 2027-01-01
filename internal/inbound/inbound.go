package inbound

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

// SelectFilter constrains SelectInbound without hardcoding protocol names.
type SelectFilter int

const (
	FilterAll SelectFilter = iota
	FilterSupported
	FilterTransportEditable
)

// Manager handles protocol- and extension-agnostic inbound and client lifecycles.
type Manager struct {
	Paths     *config.Paths
	Platform  *platform.Manager
	Store     *state.Store
	Term      *ui.Terminal
	Protocols *protocol.Registry
	Ext       *extension.Registry

	// Optional collaborators injected at wiring time.
	PromptTLSCert       func() (cert, key, sni string, err error)
	UpdateTLSCert       func(tag, cert, key, sni string) error
	PromptHy2Hopping    func(tag, listen string) (port int, hopRange string, enabled bool, err error)
	EnsureObfsInstalled func() error
	SetupObfsService    func(tag string) error
	StopObfsService     func(tag string)
	RemoveObfsService   func(tag string)
	IsObfsActive        func(tag string) bool
	PrintLinks          func(tag, filter string) error
	ScopedAccounts      func() bool
	AfterConfigChange   func(oldTag, newTag string)
	ForgetClientTraffic func(tag, id string) error
	TrafficRenameCheck  func(tag, oldLabel, newLabel string, scoped bool) error
	TrafficRenameLock   func() (*platform.FileLock, error)
}

// New creates an inbound Manager.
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

// Exists reports whether tag exists in config.json.
func (m *Manager) Exists(tag string) bool {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return false
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	return inb != nil
}

// OutboundExists reports whether an outbound with tag exists.
func (m *Manager) OutboundExists(tag string) bool {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return false
	}
	_, out := jsonx.FindOutbound(cfg, tag)
	return out != nil
}

// ConfigurationSupported verifies inbound uses a supported protocol and valid schema.
func (m *Manager) ConfigurationSupported(tag string) bool {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return false
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return false
	}
	return m.Protocols.ValidateInbound(inb) == nil
}

// RequireSupported returns an error if tag uses an unsupported protocol/transport.
func (m *Manager) RequireSupported(tag string) error {
	if !m.ConfigurationSupported(tag) {
		return errors.New("该入站使用已停止支持的协议或传输；仅允许查看或删除。")
	}
	return nil
}

// EffectiveSocket returns the externally-facing listen address and port (applying extensions).
func (m *Manager) EffectiveSocket(inb, meta map[string]any) (string, int) {
	return m.Ext.EffectiveSocket(inb, meta)
}

// EffectivePort returns the effective public port of tag.
func (m *Manager) EffectivePort(tag string) int {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return 0
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return 0
	}
	_, port := m.EffectiveSocket(inb, m.Store.ReadMetaOrEmpty())
	return port
}

// EffectiveListen returns the effective public bind IP of tag.
func (m *Manager) EffectiveListen(tag string) string {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return "0.0.0.0"
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return "0.0.0.0"
	}
	listen, _ := m.EffectiveSocket(inb, m.Store.ReadMetaOrEmpty())
	return listen
}

// PortInConfig checks whether port/listen/network conflicts with another inbound in cfg.
func (m *Manager) PortInConfig(port int, exceptTag, listen, network string, cfg, meta map[string]any) bool {
	if listen == "" {
		listen = "0.0.0.0"
	}
	if network == "" {
		network = "tcp,udp"
	}
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if jsonx.String(inb, "tag") == exceptTag {
			continue
		}
		inbNet := m.Protocols.SocketNetwork(inb)
		if !validate.NetworksOverlap(network, inbNet) {
			continue
		}
		rawListen := jsonx.StringOr(inb, "listen", "0.0.0.0")
		rawPort, _ := jsonx.Int(inb, "port")
		effListen, effPort := m.EffectiveSocket(inb, meta)
		if rawPort == port && validate.AddressesOverlap(listen, rawListen) {
			return true
		}
		if effPort == port && validate.AddressesOverlap(listen, effListen) {
			return true
		}
	}
	return false
}

// PortInUseOS checks OS listening sockets for conflicts, ignoring own sockets during edit.
func (m *Manager) PortInUseOS(port int, listen, network, exceptTag string, cfg, meta map[string]any) bool {
	if listen == "" {
		listen = "0.0.0.0"
	}
	if network == "" {
		network = "tcp,udp"
	}
	var currentPort int
	var currentListen string
	if exceptTag != "" && m.Platform.ServiceIsActive("") {
		if _, inb := jsonx.FindInbound(cfg, exceptTag); inb != nil {
			currentListen, currentPort = m.EffectiveSocket(inb, meta)
		}
	}
	ownBin := filepath.Base(m.Paths.XrayBin)
	for _, sock := range m.Platform.ListListeningSockets() {
		if sock.Port != port {
			continue
		}
		if !validate.NetworksOverlap(network, sock.Proto) {
			continue
		}
		if exceptTag != "" && sock.Port == currentPort {
			isOwn := strings.Contains(sock.Details, `"`+ownBin+`"`) ||
				strings.Contains(sock.Details, "/"+ownBin) ||
				m.Ext.OwnSocketMatch(exceptTag, sock.Details, meta)
			if isOwn {
				normAddr, err1 := validate.NormalizeSocketIP(sock.Addr)
				normCur, err2 := validate.NormalizeSocketIP(currentListen)
				if (err1 == nil && err2 == nil && normAddr == normCur) ||
					((sock.Addr == "*" || sock.Addr == "::" || sock.Addr == "0.0.0.0") &&
						(currentListen == "0.0.0.0" || currentListen == "::")) {
					continue
				}
			}
		}
		if sock.Addr == "0.0.0.0" && strings.Contains(listen, ":") && listen != "::" {
			continue
		}
		if sock.Addr == "::" && sock.V6Only && listen != "0.0.0.0" && !strings.Contains(listen, ":") {
			continue
		}
		if validate.AddressesOverlap(listen, sock.Addr) {
			return true
		}
	}
	return false
}

// SuggestAvailablePort finds a free port outside the default hopping range (30000-50000).
func (m *Manager) SuggestAvailablePort(excluded int) (int, error) {
	cfg, _ := m.Store.ReadConfig()
	meta := m.Store.ReadMetaOrEmpty()
	var b [2]byte
	for i := 0; i < 128; i++ {
		_, _ = rand.Read(b[:])
		offset := int(binary.BigEndian.Uint16(b[:])) % 35535
		cand := 10000 + offset
		if offset >= 20000 {
			cand = 50001 + offset - 20000
		}
		if cand == excluded {
			continue
		}
		if m.Ext.PortReserved(cand, "0.0.0.0", "", cfg, meta) || m.Ext.PortReserved(cand, "::", "", cfg, meta) {
			continue
		}
		if m.PortInConfig(cand, "", "0.0.0.0", "tcp,udp", cfg, meta) {
			continue
		}
		if m.PortInUseOS(cand, "0.0.0.0", "tcp,udp", "", cfg, meta) {
			continue
		}
		return cand, nil
	}
	for cand := 10000; cand < 10128; cand++ {
		if cand == excluded {
			continue
		}
		if m.Ext.PortReserved(cand, "0.0.0.0", "", cfg, meta) || m.Ext.PortReserved(cand, "::", "", cfg, meta) {
			continue
		}
		if m.PortInConfig(cand, "", "0.0.0.0", "tcp,udp", cfg, meta) {
			continue
		}
		if m.PortInUseOS(cand, "0.0.0.0", "tcp,udp", "", cfg, meta) {
			continue
		}
		return cand, nil
	}
	return 0, errors.New("无法分配可用端口。")
}

// PromptTag prompts a unique valid inbound tag.
func (m *Manager) PromptTag(defaultTag string) (string, error) {
	for {
		val, err := m.Term.Field("tag").PromptValue("入站标签", defaultTag)
		if err != nil {
			return "", err
		}
		if !validate.Tag(val) {
			m.Term.Warn("标签格式不正确。")
			continue
		}
		if m.Exists(val) || m.OutboundExists(val) {
			m.Term.Warn("名称已被入站或出站使用，请重新输入。")
			continue
		}
		return val, nil
	}
}

// PromptRenamedTag prompts a valid tag unused by any other inbound or outbound.
func (m *Manager) PromptRenamedTag(oldTag string) (string, error) {
	for {
		val, err := m.Term.PromptValidated("新的入站名称", oldTag, validate.Tag, "名称只能包含字母、数字、点、下划线和横线。")
		if err != nil {
			return "", err
		}
		if val != oldTag && (m.Exists(val) || m.OutboundExists(val)) {
			m.Term.Warn("名称已被入站或出站使用，请重新输入。")
			continue
		}
		return val, nil
	}
}

// PromptPort prompts a conflict-free port for bindAddress/bindNetwork.
func (m *Manager) PromptPort(defaultPort int, exceptTag, bindAddress, bindNetwork string) (int, error) {
	if defaultPort <= 0 {
		if p, err := m.SuggestAvailablePort(0); err == nil {
			defaultPort = p
		} else {
			defaultPort = 443
		}
	}
	if bindAddress == "" {
		bindAddress = "0.0.0.0"
	}
	if bindNetwork == "" {
		bindNetwork = "tcp,udp"
	}
	cfg, _ := m.Store.ReadConfig()
	meta := m.Store.ReadMetaOrEmpty()
	defStr := strconv.Itoa(defaultPort)
	for {
		raw, err := m.Term.Field("port").PromptValue("监听端口", defStr)
		if err != nil {
			return 0, err
		}
		port, ok := validate.ParsePort(raw)
		if !ok {
			m.Term.Warn("端口必须是 1-65535。")
			continue
		}
		if m.PortInConfig(port, exceptTag, bindAddress, bindNetwork, cfg, meta) ||
			m.PortInUseOS(port, bindAddress, bindNetwork, exceptTag, cfg, meta) {
			m.Term.Warn(fmt.Sprintf("所选监听地址的端口 %d 已被占用，请换一个端口。", port))
			continue
		}
		if err := m.Ext.ValidatePortConflict(port, bindAddress, bindNetwork, exceptTag, cfg, meta); err != nil {
			m.Term.Warn(err.Error())
			continue
		}
		return port, nil
	}
}

// PromptInboundIP detects usable local IPs and prompts family + address selection.
func (m *Manager) PromptInboundIP(label string) (string, error) {
	if label == "" {
		label = "选择要绑定的本机"
	}
	seen := map[string]bool{}
	var v4s, v6s []string
	var netV4, netV6 bool
	for _, lip := range platform.DetectLocalIPs("inbound") {
		canon, err := validate.NormalizeSocketIP(lip.IP)
		if err != nil || canon == "0.0.0.0" || canon == "::" || strings.HasPrefix(canon, "fe8") || strings.HasPrefix(canon, "fe9") || strings.HasPrefix(canon, "fea") || strings.HasPrefix(canon, "feb") {
			continue
		}
		if seen[canon] {
			continue
		}
		seen[canon] = true
		if lip.IsV6 {
			v6s = append(v6s, lip.IP)
			if canon != "0000:0000:0000:0000:0000:0000:0000:0001" {
				netV6 = true
			}
		} else {
			v4s = append(v4s, canon)
			if !strings.HasPrefix(canon, "127.") {
				netV4 = true
			}
		}
	}
	if netV4 || netV6 {
		if !netV4 {
			v4s = nil
		}
		if !netV6 {
			v6s = nil
		}
	}
	if len(v4s) == 0 && len(v6s) == 0 {
		return "", errors.New("未检测到可绑定的本机 IPv4 或 IPv6 地址。")
	}
	if m.Term.Batch != nil {
		list := append(v4s, v6s...)
		i, e := m.Term.Select("address", "", nil, list...)
		if e != nil {
			return "", e
		}
		return list[i-1], nil
	}
	family := 1
	if len(v4s) > 0 && len(v6s) > 0 {
		var err error
		family, err = m.Term.Choose("选择客户端连接地址类型", "IPv4", "IPv6")
		if err != nil {
			return "", err
		}
	} else if len(v4s) == 0 {
		family = 2
	}
	list := v4s
	familyName := "IPv4"
	if family == 2 {
		list = v6s
		familyName = "IPv6"
	}
	idx, err := m.Term.Choose(label+" "+familyName, list...)
	if err != nil {
		return "", err
	}
	return list[idx-1], nil
}

// A certificate identifies the client destination, which may differ from
// the local listener behind NAT or a reverse proxy.
func (m *Manager) tlsListenIP(host string) (string, error) {
	var targets []net.IP
	if ip := net.ParseIP(host); ip != nil {
		targets = []net.IP{ip}
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		answers, _ := net.DefaultResolver.LookupIP(ctx, "ip", host)
		// Only an explicit loopback IP certificate should select loopback automatically.
		for _, ip := range answers {
			if ip.IsGlobalUnicast() {
				targets = append(targets, ip)
			}
		}
	}
	return m.chooseTLSListener(platform.DetectLocalIPs("inbound"), targets)
}

func (m *Manager) chooseTLSListener(local []platform.LocalIP, targets []net.IP) (string, error) {
	var options, matches []string
	seen := map[string]bool{}
	for _, addr := range local {
		ip := net.ParseIP(addr.IP)
		if ip == nil || seen[ip.String()] {
			continue
		}
		seen[ip.String()] = true
		if ip.IsGlobalUnicast() {
			options = append(options, ip.String())
		}
		for _, target := range targets {
			if ip.Equal(target) && (ip.IsGlobalUnicast() || ip.IsLoopback()) {
				matches = append(matches, ip.String())
				break
			}
		}
	}
	if m.Term.Has("address") {
		for _, ip := range matches {
			if net.ParseIP(ip).IsLoopback() {
				options = append(options, ip)
			}
		}
		i, e := m.Term.Select("address", "", nil, options...)
		if e != nil {
			return "", e
		}
		return options[i-1], nil
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		options = matches
	} else {
		m.Term.Warn("证书地址未直接匹配本机地址，请确认 DNS 或端口转发，并选择本机监听地址。")
	}
	if len(options) == 0 {
		return "", errors.New("未检测到可用的本机监听地址。")
	}
	idx, err := m.Term.Select("address", "选择本机监听地址", nil, options...)
	if err != nil {
		return "", err
	}
	return options[idx-1], nil
}

// BuildInbound drives the dynamic protocol selection menu and dispatches to Protocol.Wizard.
func (m *Manager) BuildInbound() (*protocol.InboundBuildResult, error) {
	protos := m.Protocols.All()
	if len(protos) == 0 {
		return nil, errors.New("没有已注册的入站协议。")
	}
	labels := make([]string, len(protos))
	for i, p := range protos {
		labels[i] = p.Capabilities().DisplayName
	}
	m.Term.WizardStep(1, 0, "选择入站协议")
	codes := make([]string, len(protos))
	for i, p := range protos {
		codes[i] = p.Capabilities().ID
	}
	choice, err := m.Term.Select("protocol", "", codes, labels...)
	if err != nil {
		return nil, err
	}
	chosen := protos[choice-1]
	var tlsHost, certName string
	wctx := &protocol.WizardContext{
		Term:      m.Term,
		CertDir:   m.Paths.CertDir,
		XrayBin:   m.Paths.XrayBin,
		PromptTag: m.PromptTag,
		PromptIP: func(label string) (string, error) {
			if tlsHost != "" {
				return m.tlsListenIP(tlsHost)
			}
			return m.PromptInboundIP(label)
		},
		PromptPort:          m.PromptPort,
		PromptClientLabel:   m.PromptClientLabel,
		AccountExistsGlobal: m.ClientAccountIdentityExistsGlobally,
		PromptTLSCert: func() (string, string, string, error) {
			cert, key, name, err := m.PromptTLSCert()
			if err == nil {
				tlsHost, certName = name, filepath.Base(cert)
			}
			return cert, key, name, err
		},
		ReportListener: func(address string, port int) {
			msg := "实际监听：" + net.JoinHostPort(address, strconv.Itoa(port))
			if tlsHost != "" {
				msg += " · 证书：" + certName
				if tlsHost != address {
					msg += " · SNI：" + tlsHost
				}
			}
			m.Term.Info(msg)
		},
		SuggestPortExcluding: m.SuggestAvailablePort,
		PromptHy2Hopping:     m.PromptHy2Hopping,
		GenerateUUID:         func() (string, error) { return protocol.GenerateUUID(m.Paths.XrayBin), nil },
		RandomHex:            protocol.RandomHex,
		RandomPassword:       randomPassword,
	}
	res, err := chosen.Wizard(wctx)
	if err == nil && res != nil && tlsHost != "" {
		res.Host = tlsHost
	}
	return res, err
}

// Add runs the interactive wizard, runs extension PreAdd/PostAdd hooks, and commits transactionally.
func (m *Manager) Add() error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	res, err := m.BuildInbound()
	if err != nil {
		return err
	}
	if err := m.Term.CheckAnswers(); err != nil {
		return err
	}
	tag := jsonx.String(res.Inbound, "tag")
	for _, ext := range m.Ext.All() {
		if m.Store.Preview {
			break
		}
		if err := ext.PreAdd(tag, res.MetaPatch); err != nil {
			return err
		}
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	candidate := jsonx.Clone(cfg)
	candidate["inbounds"] = append(jsonx.Slice(candidate, "inbounds"), res.Inbound)
	candidate, err = m.Store.PrepareCandidateWithUserStats(candidate)
	if err != nil {
		return err
	}
	err = m.Store.CommitInboundSet(candidate, tag, res.Host, res.MetaPatch)
	if err != nil {
		return err
	}
	for _, ext := range m.Ext.All() {
		ext.PostAdd(tag, res.Inbound, res.MetaPatch)
	}
	if m.AfterConfigChange != nil {
		m.AfterConfigChange("", "")
	}
	m.Term.Info(fmt.Sprintf("入站 %s 已创建并部署生效。", tag))
	if m.PrintLinks != nil {
		_ = m.PrintLinks(tag, "")
	}
	return nil
}

// List prints the formatted inbound inventory table using Protocol.Summarize.
func (m *Manager) List() error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	inbounds := jsonx.Slice(cfg, "inbounds")
	if len(inbounds) == 0 {
		_, _ = fmt.Fprintln(m.Term.Out, "  "+m.Term.Badge("muted", "暂无入站"))
		return nil
	}
	meta := m.Store.ReadMetaOrEmpty()
	rows := [][]string{{"标签", "协议", "端口", "传输", "安全", "用户", "监听"}}
	for _, raw := range inbounds {
		inb, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		sum := m.Protocols.Summarize(inb, meta, m.Ext.EffectiveSocket)
		rows = append(rows, []string{sum.Tag, sum.ShortName, strconv.Itoa(sum.Port), sum.Transport, sum.Security, strconv.Itoa(sum.UserCount), sum.Listen})
	}
	m.Term.InboundTable(rows, 18)
	return nil
}

// Show prints the raw JSON of an inbound.
func (m *Manager) Show(tag string) error {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return fmt.Errorf("找不到入站：%s", tag)
	}
	data, err := jsonx.MarshalPretty(inb)
	if err != nil {
		return err
	}
	_, err = m.Term.Out.Write(data)
	return err
}

// SelectInbound prompts the user to select an inbound matching filter.
func (m *Manager) SelectInbound(filter SelectFilter) (string, error) {
	if err := m.Store.EnsureConfig(); err != nil {
		return "", err
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return "", err
	}
	var tags []string
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		protoID := jsonx.String(inb, "protocol")
		switch filter {
		case FilterSupported:
			if !m.Protocols.IsKnown(protoID) {
				continue
			}
		case FilterTransportEditable:
			p, ok := m.Protocols.Get(protoID)
			if !ok || !p.Capabilities().SupportsTransportEdit {
				continue
			}
		}
		tags = append(tags, jsonx.String(inb, "tag"))
	}
	if len(tags) == 0 {
		return "", errors.New("没有可选入站。")
	}
	if len(tags) == 1 {
		return tags[0], nil
	}
	choice, err := m.Term.Choose("选择入站", tags...)
	if err != nil {
		return "", err
	}
	return tags[choice-1], nil
}

// Rename renames an inbound across config, routing rules, metadata, extensions, and traffic.
func (m *Manager) Rename(oldTag, newTag string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	var err error
	if oldTag == "" {
		oldTag, err = m.SelectInbound(FilterAll)
		if err != nil {
			return err
		}
	}
	if !m.Exists(oldTag) {
		return fmt.Errorf("找不到入站：%s", oldTag)
	}
	if err := m.RequireSupported(oldTag); err != nil {
		return err
	}
	if newTag == "" {
		newTag, err = m.PromptRenamedTag(oldTag)
		if err != nil {
			return err
		}
	}
	if !validate.Tag(newTag) {
		return errors.New("入站名称格式无效。")
	}
	if newTag == oldTag {
		m.Term.Info("入站名称未更改。")
		return nil
	}
	if m.Exists(newTag) || m.OutboundExists(newTag) {
		return fmt.Errorf("名称已被入站或出站使用：%s", newTag)
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	candidate := jsonx.Clone(cfg)
	_, inb := jsonx.FindInbound(candidate, oldTag)
	inb["tag"] = newTag
	routing := jsonx.EnsureMap(candidate, "routing")
	if routing["domainStrategy"] == nil {
		routing["domainStrategy"] = "IPIfNonMatch"
	}
	for _, raw := range jsonx.Slice(routing, "rules") {
		r, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if tags := jsonx.Slice(r, "inboundTag"); tags != nil {
			for i, t := range tags {
				if s, ok := t.(string); ok && s == oldTag {
					tags[i] = newTag
				}
			}
		} else if s, ok := r["inboundTag"].(string); ok && s == oldTag {
			r["inboundTag"] = newTag
		}
		rt := jsonx.String(r, "ruleTag")
		if rt == "xrayctl-outbound:"+oldTag {
			r["ruleTag"] = "xrayctl-outbound:" + newTag
		} else if strings.HasPrefix(rt, "xrayctl-user-limit:xctl:") {
			inbTags := jsonx.StringSlice(r, "inboundTag")
			users := jsonx.StringSlice(r, "user")
			if len(inbTags) == 1 && inbTags[0] == newTag && len(users) == 1 {
				r["ruleTag"] = "xrayctl-user-limit:xctl:" + base64.StdEncoding.EncodeToString([]byte(newTag)) + ":" + base64.StdEncoding.EncodeToString([]byte(users[0]))
			}
		}
	}
	candidate, err = m.Store.PrepareCandidateWithUserStats(candidate)
	if err != nil {
		return err
	}
	err = m.Store.CommitInboundRename(candidate, oldTag, newTag)
	if err != nil {
		return err
	}
	for _, ext := range m.Ext.All() {
		ext.PostRename(oldTag, newTag)
	}
	if m.AfterConfigChange != nil {
		m.AfterConfigChange(oldTag, newTag)
	}
	m.Term.Info(fmt.Sprintf("入站已重命名：%s → %s。", oldTag, newTag))
	return nil
}

// ModifyClientAddress updates an inbound's listen IP, port, or both.
func (m *Manager) ModifyClientAddress(tag, editMode string) error {
	if editMode == "" {
		editMode = "address"
	}
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	var err error
	if editMode == "both" && tag == "" {
		tag, err = m.SelectInbound(FilterAll)
		if err != nil {
			return err
		}
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return fmt.Errorf("找不到入站：%s", tag)
	}
	if err := m.RequireSupported(tag); err != nil {
		return err
	}
	if protocol.UsesTLS(inb) {
		if editMode == "basic" {
			editMode = "port"
		}
		if editMode != "port" {
			return errors.New("TLS 入站的客户端连接地址由证书决定，请通过更换证书修改。")
		}
	}
	meta := m.Store.ReadMetaOrEmpty()
	oldListen, oldPort := m.EffectiveSocket(inb, meta)
	address := oldListen
	port := oldPort
	shareAddr := ""
	currentHost := jsonx.String(jsonx.InboundMeta(meta, tag), "host")

	netw := m.Protocols.SocketNetwork(inb)
	for {
		address = oldListen
		port = oldPort
		shareAddr = ""
		if editMode != "port" {
			address, err = m.PromptInboundIP("")
			if err != nil {
				return err
			}
			shareAddr = address
		}
		if editMode != "address" {
			port, err = m.PromptPort(oldPort, tag, address, netw)
			if err != nil {
				return err
			}
		} else if address != oldListen &&
			(m.PortInConfig(port, tag, address, netw, cfg, meta) || m.PortInUseOS(port, address, netw, tag, cfg, meta)) {
			m.Term.Warn(fmt.Sprintf("所选监听地址的端口 %d 已被占用，请重新选择地址或先修改端口。", port))
			continue
		}
		if err := m.Ext.ValidateAddressChange(tag, editMode, address, port, netw, cfg, meta); err != nil {
			m.Term.Warn(err.Error())
			continue
		}
		break
	}

	candidate := jsonx.Clone(cfg)
	_, cinb := jsonx.FindInbound(candidate, tag)
	metaPatch := map[string]any{}
	req := &extension.AddressChangeRequest{
		Tag:      tag,
		EditMode: editMode,
		Address:  address,
		Port:     port,
		Network:  netw,
		Cfg:      candidate,
		Meta:     meta,
		MetaOut:  metaPatch,
	}
	extMutated := false
	for _, ext := range m.Ext.All() {
		mut, err := ext.PrepareAddressChange(req)
		if err != nil {
			return err
		}
		if mut {
			extMutated = true
		}
	}
	protoMutated := false
	if p, ok := m.Protocols.Get(jsonx.String(cinb, "protocol")); ok {
		protoMutated = p.PrepareAddressChange(editMode, cinb)
	}

	if address == oldListen && port == oldPort && len(metaPatch) == 0 && !protoMutated && !extMutated {
		if editMode == "port" {
			m.Term.Info("监听端口未更改。")
			return nil
		}
		if address == currentHost {
			m.Term.Info("客户端连接地址未更改。")
			return nil
		}
		return m.Store.CommitMetadata(func(mm map[string]any) error {
			state.ApplyInboundClientAddress(mm, tag, address, nil, "")
			return nil
		})
	}

	if port < 1 || port > 65535 {
		return errors.New("此入站的端口无法自动切换监听，请检查现有配置。")
	}
	if m.PortInConfig(port, tag, address, netw, cfg, meta) ||
		m.PortInUseOS(port, address, netw, tag, cfg, meta) {
		return fmt.Errorf("新监听地址与端口 %d 上的其他监听冲突，入站未更改。", port)
	}
	if !extMutated {
		if editMode != "port" {
			cinb["listen"] = address
		}
		if editMode != "address" {
			cinb["port"] = port
		}
	}
	candidate, err = m.Store.PrepareCandidateWithUserStats(candidate)
	if err != nil {
		return err
	}
	err = m.Store.Commit(candidate, &state.MetaMutator{
		Name:           "inbound_client_address",
		Tag:            tag,
		MetaPatch:      metaPatch,
		ListenerChange: true,
		Apply: func(mm map[string]any) error {
			state.ApplyInboundClientAddress(mm, tag, shareAddr, metaPatch, "")
			return nil
		},
	})
	if err != nil {
		return err
	}
	m.Term.Info("监听已更新：" + net.JoinHostPort(address, strconv.Itoa(port)) + "。请刷新订阅或重新获取分享链接。")
	return nil
}

// ModifyTransport dispatches transport/security editing to the inbound's Protocol implementation.
func (m *Manager) ModifyTransport(tag string) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	var err error
	if tag == "" {
		tag, err = m.SelectInbound(FilterTransportEditable)
		if err != nil {
			return err
		}
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return fmt.Errorf("找不到入站：%s", tag)
	}
	if err := m.RequireSupported(tag); err != nil {
		return err
	}
	protoID := jsonx.String(inb, "protocol")
	p, ok := m.Protocols.Get(protoID)
	if !ok || !p.Capabilities().SupportsTransportEdit {
		return fmt.Errorf("%s 已停止支持或没有可修改的流式传输。", protoID)
	}
	meta := m.Store.ReadMetaOrEmpty()
	pubHost, err := m.PublicHostForTag(tag)
	if errors.Is(err, ui.ErrCancelled) {
		return err
	}
	effListen, effPort := m.EffectiveSocket(inb, meta)
	ectx := &protocol.EditContext{
		UpdateShareMeta: func(patch map[string]any) error {
			return m.Store.CommitMetadata(func(meta map[string]any) error {
				cur := jsonx.EnsureMap(jsonx.EnsureMap(meta, "inbounds"), tag)
				jsonx.MergePatch(cur, patch)
				return nil
			})
		},
		Term:                 m.Term,
		Tag:                  tag,
		Inbound:              inb,
		Meta:                 meta,
		PublicHost:           pubHost,
		EffectiveListen:      effListen,
		EffectivePort:        effPort,
		PromptTLSCert:        m.PromptTLSCert,
		SuggestPortExcluding: m.SuggestAvailablePort,
		EnsureObfsInstalled:  m.EnsureObfsInstalled,
		SetupObfsService:     m.SetupObfsService,
		StopObfsService:      m.StopObfsService,
		RemoveObfsService:    m.RemoveObfsService,
		IsObfsActive:         m.IsObfsActive,
		UpdateTLSCert:        m.UpdateTLSCert,
		XrayBin:              m.Paths.XrayBin,
		CommitInboundSet: func(cfgMutate func(cfg map[string]any) error, host string, metaPatch map[string]any) error {
			curCfg, err := m.Store.ReadConfig()
			if err != nil {
				return err
			}
			cand := jsonx.Clone(curCfg)
			if err := cfgMutate(cand); err != nil {
				return err
			}
			cand, err = m.Store.PrepareCandidateWithUserStats(cand)
			if err != nil {
				return err
			}
			return m.Store.CommitInboundSet(cand, tag, host, metaPatch)
		},
		AfterConfigChange: func() {
			if m.AfterConfigChange != nil {
				m.AfterConfigChange("", "")
			}
		},
	}
	if m.Store.Preview {
		ectx.EnsureObfsInstalled = nil
		ectx.SetupObfsService = nil
		ectx.StopObfsService = nil
		ectx.RemoveObfsService = nil
		ectx.AfterConfigChange = nil
	}
	err = p.ModifyTransport(ectx)
	if err != nil {
		return err
	}
	return m.Term.CheckAnswers()
}

// Delete removes an inbound, its routing rules, metadata, extension sidecars, and traffic records.
func (m *Manager) Delete(tag string, assumeYes bool) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	var err error
	if tag == "" {
		tag, err = m.SelectInbound(FilterAll)
		if err != nil {
			return err
		}
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return fmt.Errorf("找不到入站：%s", tag)
	}
	userCount := m.Protocols.UserCount(inb)
	if !assumeYes {
		ok, err := m.Term.Confirm(fmt.Sprintf("删除入站 %s 及其 %d 个用户？", tag, userCount), true)
		if err != nil {
			return err
		}
		if !ok {
			m.Term.Info("已取消。")
			return nil
		}
	}
	candidate := jsonx.Clone(cfg)
	var keptInbounds []any
	for _, raw := range jsonx.Slice(candidate, "inbounds") {
		if im, ok := raw.(map[string]any); ok && jsonx.String(im, "tag") == tag {
			continue
		}
		keptInbounds = append(keptInbounds, raw)
	}
	if keptInbounds == nil {
		keptInbounds = []any{}
	}
	candidate["inbounds"] = keptInbounds

	ruleTag := "xrayctl-outbound:" + tag
	routing := jsonx.EnsureMap(candidate, "routing")
	var keptRules []any
	for _, raw := range jsonx.Slice(routing, "rules") {
		r, ok := raw.(map[string]any)
		if !ok {
			keptRules = append(keptRules, raw)
			continue
		}
		if jsonx.String(r, "ruleTag") == ruleTag {
			continue
		}
		if arr := jsonx.Slice(r, "inboundTag"); arr != nil {
			var filtered []any
			for _, item := range arr {
				if s, ok := item.(string); ok && s == tag {
					continue
				}
				filtered = append(filtered, item)
			}
			if len(filtered) == 0 {
				continue
			}
			r["inboundTag"] = filtered
		} else if s, ok := r["inboundTag"].(string); ok && s == tag {
			continue
		}
		keptRules = append(keptRules, r)
	}
	if keptRules == nil {
		keptRules = []any{}
	}
	routing["rules"] = keptRules

	err = m.Store.CommitInboundDelete(candidate, tag)
	if err != nil {
		return err
	}
	for _, ext := range m.Ext.All() {
		ext.PostDelete(tag)
	}
	if m.AfterConfigChange != nil {
		m.AfterConfigChange(tag, "")
	}
	m.Term.Info(fmt.Sprintf("已删除入站 %s 及其 %d 个用户。", tag, userCount))
	return nil
}

// PublicHostForTag returns the shareable host for tag (metadata -> env -> TLS name -> concrete listen IP -> prompt).
func (m *Manager) PublicHostForTag(tag string) (string, error) {
	meta := m.Store.ReadMetaOrEmpty()
	host := jsonx.String(jsonx.InboundMeta(meta, tag), "host")
	if host == "" {
		host = m.Paths.PublicHost
	}
	if host == "" {
		cfg, err := m.Store.ReadConfig()
		if err != nil {
			return "", err
		}
		_, inb := jsonx.FindInbound(cfg, tag)
		if protocol.UsesTLS(inb) {
			if name := jsonx.String(jsonx.MapAt(inb, "streamSettings", "tlsSettings"), "serverName"); name != "" {
				return name, nil
			}
		}
		listen, _ := m.EffectiveSocket(inb, meta)
		if canon, err := validate.NormalizeSocketIP(listen); err == nil && canon != "0.0.0.0" && canon != "::" {
			return listen, nil
		}
		if protocol.UsesTLS(inb) {
			return "", fmt.Errorf("入站 %s 缺少客户端连接地址，请重新选择 TLS 证书。", tag)
		}
		if m.Term.IsTTY {
			return m.PromptInboundIP("选择分享链接使用的本机")
		}
		return "", fmt.Errorf("缺少客户端连接地址。请在入站 %s 的「修改入站信息」中设置，或指定 XRAYCTL_PUBLIC_HOST。", tag)
	}
	return host, nil
}

func randomPassword() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
