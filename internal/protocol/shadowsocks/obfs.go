package shadowsocks

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

const udpServiceName = "xrayctl-ss2022-udp"

// Manager implements the HTTP obfuscation + SS2022 UDP relay Extension.
type Manager struct {
	extension.BaseExtension
	Paths    *config.Paths
	Platform *platform.Manager
	Store    *state.Store
	Term     *ui.Terminal

	InstallQuickCommand func() error
	SuggestPortExcl     func(excluded int) (int, error)
}

// New creates an obfs Extension manager.
func New(paths *config.Paths, plat *platform.Manager, store *state.Store, term *ui.Terminal) *Manager {
	return &Manager{
		Paths:    paths,
		Platform: plat,
		Store:    store,
		Term:     term,
	}
}

func (m *Manager) Name() string { return "obfs" }

func (m *Manager) serviceName(tag string) string { return "xrayctl-obfs-" + tag }

func (m *Manager) systemdUnitPath(tag string) string {
	return filepath.Join(m.Paths.SystemdUnitDir, m.serviceName(tag)+".service")
}

func (m *Manager) openrcServicePath(tag string) string {
	return filepath.Join(m.Paths.OpenRCInitDir, m.serviceName(tag))
}

func (m *Manager) udpSystemdUnitPath() string {
	return filepath.Join(m.Paths.SystemdUnitDir, udpServiceName+".service")
}

func (m *Manager) udpOpenrcServicePath() string {
	return filepath.Join(m.Paths.OpenRCInitDir, udpServiceName)
}

// Enabled reports whether tag has HTTP obfuscation enabled in meta.
func Enabled(meta map[string]any, tag string) bool {
	return jsonx.Bool(jsonx.Map(jsonx.InboundMeta(meta, tag), "obfs"), "enabled")
}

// Field reads a string field from meta.inbounds[tag].obfs.
func Field(meta map[string]any, tag, key string) string {
	return jsonx.String(jsonx.Map(jsonx.InboundMeta(meta, tag), "obfs"), key)
}

// EffectiveSocket overrides listen/port for obfs-enabled SS2022 inbounds.
func (m *Manager) EffectiveSocket(inbound, meta map[string]any) (string, int, bool) {
	if jsonx.String(inbound, "protocol") != "shadowsocks" {
		return "", 0, false
	}
	tag := jsonx.String(inbound, "tag")
	obfs := jsonx.Map(jsonx.InboundMeta(meta, tag), "obfs")
	if obfs == nil || !jsonx.Bool(obfs, "enabled") {
		return "", 0, false
	}
	listen := jsonx.StringOr(obfs, "listen", "0.0.0.0")
	port, ok := jsonx.Int(obfs, "port")
	if !ok || port <= 0 {
		port, _ = jsonx.Int(inbound, "port")
	}
	return listen, port, true
}

// OwnSocketMatch recognizes obfs relay sockets belonging to the inbound being edited.
func (m *Manager) OwnSocketMatch(tag, details string, meta map[string]any) bool {
	if !Enabled(meta, tag) {
		return false
	}
	binBase := filepath.Base(m.Paths.ObfsServerBin)
	quickBase := filepath.Base(m.Paths.QuickCommand)
	return strings.Contains(details, `"`+binBase+`"`) ||
		strings.Contains(details, "/"+binBase) ||
		strings.Contains(details, `"obfs-server"`) ||
		strings.Contains(details, "/obfs-server") ||
		strings.Contains(details, `"`+quickBase+`"`)
}

// TransformMetaOnRename rewrites obfs.service to track the renamed inbound tag.
func (m *Manager) TransformMetaOnRename(inboundMeta map[string]any, _, newTag string) {
	obfs := jsonx.Map(inboundMeta, "obfs")
	if obfs != nil && jsonx.Bool(obfs, "enabled") {
		obfs["service"] = m.serviceName(newTag)
	}
}

// ServerInstalled reports whether the relay runtime is ready (built into Go binary).
func (m *Manager) ServerInstalled() bool {
	if m.Paths.Testing {
		return true
	}
	if _, err := os.Stat(m.Paths.QuickCommand); err == nil {
		return true
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		return true
	}
	return false
}

// EnsureInstalled ensures the xrayctl executable is installed so systemd/OpenRC units can invoke it.
func (m *Manager) EnsureInstalled() error {
	if m.Paths.Testing {
		return nil
	}
	if _, err := os.Stat(m.Paths.QuickCommand); err == nil {
		return nil
	}
	if m.InstallQuickCommand != nil {
		return m.InstallQuickCommand()
	}
	return nil
}

// ConfiguredTags returns inbound tags with obfs enabled.
func (m *Manager) ConfiguredTags() []string {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return nil
	}
	meta := m.Store.ReadMetaOrEmpty()
	var tags []string
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		tag := jsonx.String(inb, "tag")
		if jsonx.String(inb, "protocol") == "shadowsocks" && Enabled(meta, tag) {
			tags = append(tags, tag)
		}
	}
	return tags
}

// ServiceExists reports whether the obfs unit file exists for tag.
func (m *Manager) ServiceExists(tag string) bool {
	switch m.Platform.DetectInitSystem() {
	case platform.InitSystemd:
		_, err := os.Stat(m.systemdUnitPath(tag))
		return err == nil
	case platform.InitOpenRC:
		_, err := os.Stat(m.openrcServicePath(tag))
		return err == nil
	default:
		return false
	}
}

// ServiceIsActive reports whether the obfs relay service is running.
func (m *Manager) ServiceIsActive(tag string) bool {
	return m.Platform.ServiceIsActive(m.serviceName(tag))
}

func (m *Manager) udpServiceExists() bool {
	switch m.Platform.DetectInitSystem() {
	case platform.InitSystemd:
		_, err := os.Stat(m.udpSystemdUnitPath())
		return err == nil
	case platform.InitOpenRC:
		_, err := os.Stat(m.udpOpenrcServicePath())
		return err == nil
	default:
		return false
	}
}

func (m *Manager) udpServiceIsActive() bool {
	return m.Platform.ServiceIsActive(udpServiceName)
}

func (m *Manager) udpEntries(excludeTag string) []map[string]any {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return nil
	}
	meta := m.Store.ReadMetaOrEmpty()
	var entries []map[string]any
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		tag := jsonx.String(inb, "tag")
		if tag == excludeTag || jsonx.String(inb, "protocol") != "shadowsocks" {
			continue
		}
		if jsonx.String(jsonx.Map(inb, "settings"), "network") != "tcp,udp" {
			continue
		}
		obfs := jsonx.Map(jsonx.InboundMeta(meta, tag), "obfs")
		if obfs == nil || !jsonx.Bool(obfs, "enabled") {
			continue
		}
		listen := jsonx.StringOr(obfs, "listen", "0.0.0.0")
		port, ok1 := jsonx.Int(obfs, "port")
		localPort, ok2 := jsonx.Int(obfs, "localPort")
		if !ok1 || !ok2 {
			continue
		}
		entries = append(entries, map[string]any{
			"tag":       tag,
			"listen":    listen,
			"port":      port,
			"localPort": localPort,
		})
	}
	return entries
}

// WriteUDPConfig writes the Xray dokodemo-door UDP relay config for obfs SS2022 inbounds.
func (m *Manager) WriteUDPConfig(excludeTag string) error {
	entries := m.udpEntries(excludeTag)
	inbounds := make([]any, 0, len(entries))
	for _, e := range entries {
		inbounds = append(inbounds, map[string]any{
			"tag":      "obfs-udp-" + jsonx.String(e, "tag"),
			"listen":   jsonx.String(e, "listen"),
			"port":     e["port"],
			"protocol": "dokodemo-door",
			"settings": map[string]any{
				"address": "127.0.0.1",
				"port":    e["localPort"],
				"network": "udp",
			},
		})
	}
	cfg := map[string]any{
		"log":      map[string]any{"loglevel": "warning"},
		"inbounds": inbounds,
		"outbounds": []any{
			map[string]any{
				"tag":      "loopback",
				"protocol": "freedom",
				"settings": map[string]any{
					"finalRules": []any{
						map[string]any{"ip": []any{"127.0.0.1/32"}, "action": "allow"},
					},
				},
			},
		},
	}
	if m.Store.XrayInstalled() {
		tmp, err := m.Store.TempJSONFile()
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(tmp) }()
		data, err := jsonx.MarshalPretty(cfg)
		if err != nil {
			return err
		}
		if err := os.WriteFile(tmp, data, 0o600); err != nil {
			return err
		}
		if _, err := m.Platform.Run(m.Paths.XrayBin, "run", "-test", "-format", "json", "-config", tmp); err != nil {
			return fmt.Errorf("生成的 SS2022 UDP 转发配置未通过 Xray 检查：%w", err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(m.Paths.ObfsUDPConfig), 0o750); err != nil {
		return err
	}
	return jsonx.WriteObjectAtomic(m.Paths.ObfsUDPConfig, cfg, 0o640)
}

func (m *Manager) udpServiceStop() {
	_ = m.Platform.ServiceStop(udpServiceName)
}

func (m *Manager) udpServiceRemove() {
	m.Platform.ServiceDisableNow(udpServiceName)
	_ = os.Remove(m.udpSystemdUnitPath())
	_ = os.Remove(m.udpOpenrcServicePath())
	_ = os.Remove(m.Paths.ObfsUDPConfig)
	m.Platform.DaemonReload()
}

// UDPServiceSync creates/restarts or removes the SS2022 UDP relay service.
func (m *Manager) UDPServiceSync(applyRuntime bool, excludeTag string) error {
	if len(m.udpEntries(excludeTag)) == 0 {
		if excludeTag != "" {
			m.udpServiceStop()
		} else {
			m.udpServiceRemove()
		}
		return nil
	}
	if err := m.WriteUDPConfig(excludeTag); err != nil {
		return err
	}
	switch m.Platform.DetectInitSystem() {
	case platform.InitSystemd:
		if err := os.MkdirAll(m.Paths.SystemdUnitDir, 0o755); err != nil {
			return err
		}
		unit := fmt.Sprintf(`# managed by xrayctl
[Unit]
Description=xrayctl SS2022 obfs UDP relay
After=network.target %s

[Service]
Type=simple
Environment=GOGC=20
Environment=GOMEMLIMIT=32MiB
ExecStart=%s run -format json -config %s
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
`, m.Paths.SystemdUnit, m.Paths.XrayBin, m.Paths.ObfsUDPConfig)
		if err := os.WriteFile(m.udpSystemdUnitPath(), []byte(unit), 0o644); err != nil {
			return err
		}
		m.Platform.DaemonReload()
		if m.Platform.ServiceExists("") || m.Platform.ServiceIsActive("") {
			_ = m.Platform.ServiceEnable(udpServiceName)
		}
		if applyRuntime && m.Platform.ServiceIsActive("") {
			return m.Platform.ServiceRestart(udpServiceName, true)
		}
		return nil
	case platform.InitOpenRC:
		if err := os.MkdirAll(m.Paths.OpenRCInitDir, 0o755); err != nil {
			return err
		}
		_ = os.MkdirAll(m.Paths.LogDir, 0o755)
		rc := fmt.Sprintf(`#!/sbin/openrc-run
# managed by xrayctl
name="xrayctl SS2022 obfs UDP relay"
description="xrayctl SS2022 obfs UDP relay"
command="%s"
command_args="run -format json -config %s"
command_background=true
pidfile="/run/%s.pid"
output_log="%s/ss2022-udp.log"
error_log="%s/ss2022-udp-error.log"
export GOGC=20
export GOMEMLIMIT=32MiB

depend() { need net; after %s; }
`, m.Paths.XrayBin, m.Paths.ObfsUDPConfig, udpServiceName, m.Paths.LogDir, m.Paths.LogDir, m.Paths.ServiceName)
		if err := os.WriteFile(m.udpOpenrcServicePath(), []byte(rc), 0o755); err != nil {
			return err
		}
		if m.Platform.ServiceExists("") || m.Platform.ServiceIsActive("") {
			_ = m.Platform.ServiceEnable(udpServiceName)
		}
		if applyRuntime && m.Platform.ServiceIsActive("") {
			return m.Platform.ServiceRestart(udpServiceName, false)
		}
		return nil
	default:
		return fmt.Errorf("未检测到受支持的 init 系统。")
	}
}

// ServiceSetup creates/updates the relay unit for tag using the built-in Go relay subcommand.
func (m *Manager) ServiceSetup(tag string, applyRuntime bool) error {
	meta := m.Store.ReadMetaOrEmpty()
	obfs := jsonx.Map(jsonx.InboundMeta(meta, tag), "obfs")
	if obfs == nil || !jsonx.Bool(obfs, "enabled") {
		return fmt.Errorf("入站 %s 未开启 HTTP 混淆。", tag)
	}
	listen := jsonx.StringOr(obfs, "listen", "0.0.0.0")
	port, ok1 := jsonx.Int(obfs, "port")
	localPort, ok2 := jsonx.Int(obfs, "localPort")
	if _, err := validate.NormalizeSocketIP(listen); err != nil || !ok1 || !ok2 || port < 1 || port > 65535 || localPort < 1 || localPort > 65535 {
		return fmt.Errorf("入站 %s 的混淆监听地址或端口无效。", tag)
	}
	if err := m.EnsureInstalled(); err != nil {
		return err
	}
	bindArg := fmt.Sprintf("-s %s ", listen)
	if listen == "::" && jsonx.Bool(obfs, "dualStack") {
		bindArg = ""
	}
	svc := m.serviceName(tag)
	existing := m.ServiceExists(tag)
	execCmd := fmt.Sprintf("%s internal-obfs-serve %s-p %d --backend-port %d", m.Paths.QuickCommand, bindArg, port, localPort)
	switch m.Platform.DetectInitSystem() {
	case platform.InitSystemd:
		if err := os.MkdirAll(m.Paths.SystemdUnitDir, 0o755); err != nil {
			return err
		}
		unit := fmt.Sprintf(`# managed by xrayctl
[Unit]
Description=xrayctl HTTP obfuscation relay (%s)
After=network.target %s

[Service]
Type=simple
ExecStart=%s
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
`, tag, m.Paths.SystemdUnit, execCmd)
		if err := os.WriteFile(m.systemdUnitPath(tag), []byte(unit), 0o644); err != nil {
			return err
		}
		m.Platform.DaemonReload()
		if !existing && (m.Platform.ServiceExists("") || m.Platform.ServiceIsActive("")) {
			_ = m.Platform.ServiceEnable(svc)
		}
		if applyRuntime && m.Platform.ServiceIsActive("") {
			if err := m.Platform.ServiceRestart(svc, true); err != nil {
				return err
			}
		}
	case platform.InitOpenRC:
		if err := os.MkdirAll(m.Paths.OpenRCInitDir, 0o755); err != nil {
			return err
		}
		_ = os.MkdirAll(m.Paths.LogDir, 0o755)
		rc := fmt.Sprintf(`#!/sbin/openrc-run
# managed by xrayctl
name="xrayctl HTTP obfuscation relay (%s)"
description="xrayctl HTTP obfuscation relay (%s)"
command="%s"
command_args="internal-obfs-serve %s-p %d --backend-port %d"
command_background=true
pidfile="/run/%s.pid"
output_log="%s/obfs-%s.log"
error_log="%s/obfs-%s-error.log"

depend() { need net; after %s; }
`, tag, tag, m.Paths.QuickCommand, bindArg, port, localPort, svc, m.Paths.LogDir, tag, m.Paths.LogDir, tag, m.Paths.ServiceName)
		if err := os.WriteFile(m.openrcServicePath(tag), []byte(rc), 0o755); err != nil {
			return err
		}
		if !existing && (m.Platform.ServiceExists("") || m.Platform.ServiceIsActive("")) {
			_ = m.Platform.ServiceEnable(svc)
		}
		if applyRuntime && m.Platform.ServiceIsActive("") {
			if err := m.Platform.ServiceRestart(svc, false); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("未检测到受支持的 init 系统。")
	}
	return m.UDPServiceSync(applyRuntime, "")
}

// ServiceStop stops the obfs relay service for tag.
func (m *Manager) ServiceStop(tag string) {
	_ = m.Platform.ServiceStop(m.serviceName(tag))
	_ = m.UDPServiceSync(true, tag)
}

// ServiceRemove deletes the obfs relay unit for tag and syncs the UDP relay.
func (m *Manager) ServiceRemove(tag string) {
	svc := m.serviceName(tag)
	m.Platform.ServiceDisableNow(svc)
	_ = os.Remove(m.systemdUnitPath(tag))
	_ = os.Remove(m.openrcServicePath(tag))
	m.Platform.DaemonReload()
	_ = m.UDPServiceSync(true, "")
}

// RemoveAllServices removes every xrayctl-obfs-* unit and the UDP relay.
func (m *Manager) RemoveAllServices() error {
	for _, tag := range m.ConfiguredTags() {
		m.ServiceRemove(tag)
	}
	for _, dir := range []string{m.Paths.SystemdUnitDir, m.Paths.OpenRCInitDir} {
		matches, _ := filepath.Glob(filepath.Join(dir, "xrayctl-obfs-*"))
		for _, p := range matches {
			name := strings.TrimSuffix(filepath.Base(p), ".service")
			m.Platform.ServiceDisableNow(name)
			_ = os.Remove(p)
		}
	}
	m.udpServiceRemove()
	return nil
}

// SyncAction applies start/stop/restart/enable/disable across all configured obfs units.
func (m *Manager) SyncAction(action string) error {
	tags := m.ConfiguredTags()
	var firstErr error
	for _, tag := range tags {
		svc := m.serviceName(tag)
		var err error
		switch action {
		case "start":
			err = m.Platform.ServiceStart(svc)
		case "stop":
			err = m.Platform.ServiceStop(svc)
		case "restart":
			err = m.ServiceSetup(tag, true)
		case "enable":
			_ = m.Platform.ServiceEnable(svc)
			err = m.Platform.ServiceStart(svc)
		case "disable":
			_ = m.Platform.ServiceStop(svc)
			err = m.Platform.ServiceDisable(svc)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if len(m.udpEntries("")) > 0 {
		var err error
		switch action {
		case "start":
			err = m.Platform.ServiceStart(udpServiceName)
		case "stop":
			err = m.Platform.ServiceStop(udpServiceName)
		case "restart":
			err = m.UDPServiceSync(true, "")
		case "enable":
			_ = m.Platform.ServiceEnable(udpServiceName)
			err = m.Platform.ServiceStart(udpServiceName)
		case "disable":
			_ = m.Platform.ServiceStop(udpServiceName)
			err = m.Platform.ServiceDisable(udpServiceName)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Reconcile synchronizes obfs services with current config/meta.
func (m *Manager) Reconcile() error {
	activeSet := map[string]bool{}
	var firstErr error
	for _, tag := range m.ConfiguredTags() {
		activeSet[tag] = true
		if err := m.ServiceSetup(tag, true); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, dir := range []string{m.Paths.SystemdUnitDir, m.Paths.OpenRCInitDir} {
		matches, _ := filepath.Glob(filepath.Join(dir, "xrayctl-obfs-*"))
		for _, p := range matches {
			base := filepath.Base(p)
			tag := strings.TrimSuffix(strings.TrimPrefix(base, "xrayctl-obfs-"), ".service")
			if !activeSet[tag] {
				m.ServiceRemove(tag)
			}
		}
	}
	if err := m.UDPServiceSync(true, ""); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// StateSummary summarizes obfs service health for status cards.
func (m *Manager) StateSummary() string {
	tags := m.ConfiguredTags()
	if len(tags) == 0 {
		return "未启用"
	}
	active := 0
	for _, tag := range tags {
		if m.ServiceIsActive(tag) {
			active++
		}
	}
	udpDown := len(m.udpEntries("")) > 0 && !m.udpServiceIsActive()
	if active == len(tags) && !udpDown {
		return "全部运行"
	}
	if active == 0 {
		return "已停止"
	}
	return "部分运行"
}

// ShowStatus renders the HTTP obfuscation status cards.
func (m *Manager) ShowStatus() {
	m.Term.Heading("HTTP 混淆插件 (simple-obfs) 状态")
	m.ShowStatusBody()
}

// ShowStatusBody renders the HTTP obfuscation status cards without a top Heading.
func (m *Manager) ShowStatusBody() {
	tags := m.ConfiguredTags()
	m.Term.CardOpen("obfs-server 概览")
	m.Term.CardKV("obfs-server", "内置 Go 中继（无需 Python）", 14)
	m.Term.CardKV("整体状态", m.Term.StateBadge(m.StateSummary()), 14)
	m.Term.CardClose()

	cfg, _ := m.Store.ReadConfig()
	meta := m.Store.ReadMetaOrEmpty()
	for _, tag := range tags {
		_, inb := jsonx.FindInbound(cfg, tag)
		obfs := jsonx.Map(jsonx.InboundMeta(meta, tag), "obfs")
		badge := m.Term.Badge("muted", "未创建")
		if m.ServiceIsActive(tag) {
			badge = m.Term.Badge("ok", "运行中")
		} else if m.ServiceExists(tag) {
			badge = m.Term.Badge("err", "已停止")
		}
		m.Term.CardOpen(m.serviceName(tag))
		m.Term.CardKV("状态", badge, 12)
		m.Term.CardKV("外部监听", fmt.Sprintf("%s:%d", jsonx.StringOr(obfs, "listen", "0.0.0.0"), mustInt(obfs, "port")), 12)
		m.Term.CardKV("内部端口", fmt.Sprintf("127.0.0.1:%d", mustInt(obfs, "localPort")), 12)
		m.Term.CardKV("obfs-host", jsonx.StringOr(obfs, "host", "-"), 12)
		m.Term.CardKV("网络", jsonx.StringOr(jsonx.Map(inb, "settings"), "network", "tcp"), 12)
		m.Term.CardClose()
	}
	if len(m.udpEntries("")) > 0 {
		badge := m.Term.Badge("muted", "未创建")
		if m.udpServiceIsActive() {
			badge = m.Term.Badge("ok", "运行中")
		} else if m.udpServiceExists() {
			badge = m.Term.Badge("err", "已停止")
		}
		m.Term.CardOpen(udpServiceName)
		m.Term.CardKV("状态", badge, 12)
		m.Term.CardKV("配置", m.Paths.ObfsUDPConfig, 12)
		m.Term.CardClose()
	}
}

func mustInt(m map[string]any, key string) int {
	n, _ := jsonx.Int(m, key)
	return n
}

// ShowLogsForTag displays logs for obfs relay units (optionally filtered by tag) and the UDP relay.
func (m *Manager) ShowLogsForTag(lines int, filterTag string) error {
	tags := m.ConfiguredTags()
	found := false
	var firstErr error
	for _, tag := range tags {
		if filterTag != "" && tag != filterTag {
			continue
		}
		found = true
		svc := m.serviceName(tag)
		m.Term.Heading("obfs-server 日志 · " + svc)
		out, err := m.Platform.ServiceLogs(svc, lines)
		if out != "" {
			_, _ = fmt.Fprint(m.Term.Out, out)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if filterTag == "" && m.udpServiceExists() {
		found = true
		m.Term.Heading("obfs-udp 日志 · " + udpServiceName)
		out, err := m.Platform.ServiceLogs(udpServiceName, lines)
		if out != "" {
			_, _ = fmt.Fprint(m.Term.Out, out)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if !found {
		if filterTag != "" {
			m.Term.Warn("未找到启用 HTTP 混淆的入站：" + filterTag)
		} else {
			m.Term.Info("当前没有启用 HTTP 混淆的入站，暂无 obfs-server 日志。")
		}
	}
	return firstErr
}

// UninstallComponent removes obfs services (refusing if still in use) and legacy Python relay binary.
func (m *Manager) UninstallComponent(assumeYes bool) error {
	if tags := m.ConfiguredTags(); len(tags) > 0 {
		return fmt.Errorf("仍有入站正在使用 HTTP 混淆（%s），请先删除对应入站或关闭混淆后再卸载组件。", strings.Join(tags, ", "))
	}
	if !assumeYes {
		ok, err := m.Term.Confirm("卸载 HTTP 混淆组件？", true)
		if err != nil {
			return err
		}
		if !ok {
			m.Term.Info("已取消。")
			return nil
		}
	}
	_ = m.RemoveAllServices()
	m.uninstallLegacyBinary(m.Store.ReadMetaOrEmpty())
	m.Term.Info("HTTP 混淆组件已清理。")
	return nil
}

func (m *Manager) uninstallLegacyBinary(meta map[string]any) {
	managed := jsonx.String(jsonx.Map(meta, "managedResources"), "obfsServerBin")
	if managed != "" && managed == m.Paths.ObfsServerBin {
		_ = os.Remove(managed)
		_ = m.Store.MetaResourceRemoveExisting("obfsServerBin")
	}
}

// --- Extension hook implementations ---

func (m *Manager) PreAdd(_ string, metaPatch map[string]any) error {
	if obfs := jsonx.Map(metaPatch, "obfs"); obfs != nil && jsonx.Bool(obfs, "enabled") {
		return m.EnsureInstalled()
	}
	return nil
}

func (m *Manager) PostAdd(tag string, _ map[string]any, metaPatch map[string]any) {
	if obfs := jsonx.Map(metaPatch, "obfs"); obfs != nil && jsonx.Bool(obfs, "enabled") {
		if err := m.ServiceSetup(tag, true); err != nil {
			m.Term.Warn("入站已创建，但 obfs-server 服务创建或启动失败，请检查 HTTP 混淆状态。")
		}
	}
}

func (m *Manager) PostRename(oldTag, newTag string) {
	meta := m.Store.ReadMetaOrEmpty()
	if Enabled(meta, newTag) || m.ServiceExists(oldTag) {
		m.ServiceRemove(oldTag)
		if Enabled(meta, newTag) {
			if err := m.ServiceSetup(newTag, true); err != nil {
				m.Term.Warn("入站已重命名，但新 obfs-server 服务更新失败，请检查 HTTP 混淆状态。")
			}
		}
	}
}

func (m *Manager) PostDelete(tag string) {
	if m.ServiceExists(tag) {
		m.ServiceRemove(tag)
	}
}

func (m *Manager) PrepareAddressChange(req *extension.AddressChangeRequest) (bool, error) {
	if !Enabled(req.Meta, req.Tag) {
		return false, nil
	}
	oldObfs := jsonx.Clone(jsonx.Map(jsonx.InboundMeta(req.Meta, req.Tag), "obfs"))
	if req.EditMode != "port" {
		oldObfs["listen"] = req.Address
		delete(oldObfs, "dualStack")
	}
	var localPort int
	if req.EditMode != "address" {
		lp, ok := jsonx.Int(oldObfs, "localPort")
		if !ok || lp <= 0 || lp == req.Port {
			if m.SuggestPortExcl == nil {
				return false, fmt.Errorf("无法分配内部转发端口。")
			}
			var err error
			lp, err = m.SuggestPortExcl(req.Port)
			if err != nil {
				return false, fmt.Errorf("无法分配内部转发端口。")
			}
		}
		localPort = lp
		oldObfs["port"] = req.Port
		oldObfs["localPort"] = localPort
	}
	req.MetaOut["obfs"] = oldObfs
	if localPort > 0 {
		_, inb := jsonx.FindInbound(req.Cfg, req.Tag)
		if inb != nil {
			inb["port"] = localPort
			if req.EditMode != "port" {
				inb["listen"] = "127.0.0.1"
				jsonx.EnsureMap(inb, "settings")["network"] = "tcp,udp"
			}
		}
		return true, nil
	}
	return true, nil
}

func (m *Manager) TxPrepare(ctx *extension.TxContext) error {
	if (ctx.MetaMutator == "inbound_set" || ctx.ListenerChange) && ctx.MetaPatch != nil {
		if obfs := jsonx.Map(ctx.MetaPatch, "obfs"); obfs != nil && jsonx.Bool(obfs, "enabled") {
			ctx.Scratch["obfs_tag"] = ctx.MutatorTag
			if extPort, ok := jsonx.Int(obfs, "port"); ok {
				for _, raw := range jsonx.Slice(ctx.ConfigSnapshot, "inbounds") {
					if inb, ok := raw.(map[string]any); ok {
						if p, _ := jsonx.Int(inb, "port"); p == extPort {
							ctx.Scratch["obfs_port_bound_before"] = true
							break
						}
					}
				}
			}
		}
	}
	return nil
}

func (m *Manager) TxAfterWrite(ctx *extension.TxContext) error {
	tag, _ := ctx.Scratch["obfs_tag"].(string)
	if tag == "" || ctx.ListenerChange {
		return nil
	}
	boundBefore, _ := ctx.Scratch["obfs_port_bound_before"].(bool)
	_ = m.ServiceSetup(tag, !boundBefore)
	return nil
}

func (m *Manager) TxAfterRestart(ctx *extension.TxContext) error {
	tag, _ := ctx.Scratch["obfs_tag"].(string)
	if tag == "" {
		return nil
	}
	if ctx.ListenerChange {
		if err := m.ServiceSetup(tag, ctx.OldActive); err != nil {
			return fmt.Errorf("更新混淆监听失败")
		}
		return nil
	}
	if ctx.OldActive {
		_ = m.ServiceSetup(tag, true)
	}
	return nil
}

func (m *Manager) TxRollback(ctx *extension.TxContext) error {
	tag, _ := ctx.Scratch["obfs_tag"].(string)
	if tag == "" {
		return nil
	}
	if Enabled(ctx.MetaSnapshot, tag) {
		return m.ServiceSetup(tag, ctx.OldActive)
	}
	m.ServiceRemove(tag)
	return nil
}

func (m *Manager) RestoreRollback(_, _ map[string]any) error { return m.Reconcile() }

func (m *Manager) RestorePost(_, _ map[string]any) {
	if err := m.Reconcile(); err != nil {
		m.Term.Warn("备份已恢复，但部分 obfs-server 服务同步失败，请检查 HTTP 混淆状态。")
	}
}

func (m *Manager) PostXrayInstall() {
	if err := m.SyncAction("restart"); err != nil {
		m.Term.Warn("部分 obfs-server 服务重启失败，请运行 xrayctl obfs status 查看。")
	}
}

func (m *Manager) ServiceAction(phase, action string) {
	switch phase {
	case "pre":
		if action == "stop" || action == "disable" {
			_ = m.SyncAction(action)
		}
	case "post":
		if action == "start" || action == "restart" || action == "enable" {
			_ = m.SyncAction(action)
		}
	}
}

func (m *Manager) StatusCardRows() []extension.CardRow {
	return []extension.CardRow{{Key: "HTTP 混淆", Value: m.Term.StateBadge(m.StateSummary())}}
}

func (m *Manager) StatusDetail() {
	if len(m.ConfiguredTags()) > 0 {
		m.ShowStatus()
	}
}

func (m *Manager) ShowLogs(lines int) error {
	if len(m.ConfiguredTags()) == 0 {
		return nil
	}
	_, _ = fmt.Fprintln(m.Term.Out)
	return m.ShowLogsForTag(lines, "")
}

func (m *Manager) NodeSummaryExtra(tag string, _, meta map[string]any) []extension.CardRow {
	if !Enabled(meta, tag) {
		return nil
	}
	badge := m.Term.Badge("muted", "未创建")
	if m.ServiceIsActive(tag) {
		badge = m.Term.Badge("ok", "运行中")
	} else if m.ServiceExists(tag) {
		badge = m.Term.Badge("err", "已停止")
	}
	host := Field(meta, tag, "host")
	lp := Field(meta, tag, "localPort")
	if lp == "" {
		lp = strconv.Itoa(mustInt(jsonx.Map(jsonx.InboundMeta(meta, tag), "obfs"), "localPort"))
	}
	return []extension.CardRow{
		{Key: "HTTP 混淆", Value: fmt.Sprintf("%s  (%s, 内部 127.0.0.1:%s)", host, badge, lp)},
	}
}

func (m *Manager) Uninstall(phase string, metaSnapshot map[string]any, step extension.UninstallStep) {
	if phase != "post_xray" {
		return
	}
	step("清理 simple-obfs 服务", func() error {
		err := m.RemoveAllServices()
		m.uninstallLegacyBinary(metaSnapshot)
		return err
	})
}

func (m *Manager) ResidualPaths() []string {
	return []string{
		filepath.Join(m.Paths.SystemdUnitDir, "xrayctl-obfs-*.service"),
		filepath.Join(m.Paths.SystemdUnitDir, udpServiceName+".service"),
		filepath.Join(m.Paths.OpenRCInitDir, "xrayctl-obfs-*"),
		filepath.Join(m.Paths.OpenRCInitDir, udpServiceName),
		m.Paths.ObfsUDPConfig,
	}
}
