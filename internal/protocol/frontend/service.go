package frontend

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

type object = map[string]any

func (m *Manager) prefix() string { return "xrayctl-" + m.ID + "-" }

func (m *Manager) owner() string { return "# managed by xrayctl (" + m.Title + ")\n" }

type Manager struct {
	extension.BaseExtension
	*state.Store
	ID, Title string
	Check     func(object) error
}

func (m *Manager) Name() string { return m.ID }

func (m *Manager) frontends(cfg object) map[string]object {
	out := map[string]object{}
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		in, _ := raw.(object)
		if jsonx.String(in, "protocol") == m.ID {
			out[jsonx.String(in, "tag")] = in
		}
	}
	return out
}

func (m *Manager) PortReserved(port int, _, _ string, cfg, _ object) bool {
	for _, in := range m.frontends(cfg) {
		if n, _ := jsonx.Int(in, "backendPort"); n == port {
			return true
		}
	}
	return false
}

func (m *Manager) ValidatePortConflict(port int, addr, network, tag string, cfg, meta object) error {
	if validate.NetworksOverlap(network, "tcp") && m.PortReserved(port, addr, tag, cfg, meta) {
		return fmt.Errorf("端口 %d 已分配给 %s 本机后端", port, m.Title)
	}
	return nil
}

func (m *Manager) ValidateAddressChange(tag, _, address string, port int, network string, cfg, meta object) error {
	return m.ValidatePortConflict(port, address, network, tag, cfg, meta)
}

func (m *Manager) OwnSocketMatch(tag, details string, _ object) bool {
	return validate.Tag(tag) && m.owned(tag) && strings.Contains(details, `"xrayctl"`)
}

func (m *Manager) path(tag string) string {
	if m.Platform.DetectInitSystem() == platform.InitOpenRC {
		return filepath.Join(m.Paths.OpenRCInitDir, m.prefix()+tag)
	}
	return filepath.Join(m.Paths.SystemdUnitDir, m.prefix()+tag+".service")
}

func (m *Manager) owned(tag string) bool {
	if !validate.Tag(tag) {
		return false
	}
	path := m.path(tag)
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && (strings.HasPrefix(string(data), m.owner()) || strings.HasPrefix(string(data), "#!/sbin/openrc-run\n"+m.owner()))
}

func (m *Manager) unit(tag string) (string, os.FileMode, error) {
	if !validate.Tag(tag) {
		return "", 0, errors.New("无效的前端标签")
	}
	p := m.Paths
	switch m.Platform.DetectInitSystem() {
	case platform.InitSystemd:
		return m.owner() + fmt.Sprintf(`[Unit]
Description=xrayctl %s (%s)
After=network-online.target %s
Wants=network-online.target

[Service]
Type=notify
User=%s
Group=%s
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=true
ExecStart=%s internal-%s-serve %s
Restart=on-failure
RestartSec=3
TimeoutStartSec=15

[Install]
WantedBy=multi-user.target
`, m.Title, tag, p.SystemdUnit, p.RuntimeUser, p.RuntimeGroup, p.QuickCommand, m.ID, tag), 0644, nil
	case platform.InitOpenRC:
		return "#!/sbin/openrc-run\n" + m.owner() + fmt.Sprintf(`name="xrayctl %s (%s)"
command="%s"
command_args="internal-%s-serve %s"
command_background=true
pidfile="/run/%s.pid"
depend() { need net; after %s; }
`, m.Title, tag, p.QuickCommand, m.ID, tag, m.prefix()+tag, p.ServiceName), 0755, nil
	default:
		return "", 0, errors.New("前端需要 systemd 或 OpenRC")
	}
}

func (m *Manager) reload() error {
	if m.Platform.DetectInitSystem() == platform.InitSystemd {
		_, err := m.Platform.Run("systemctl", "daemon-reload")
		return err
	}
	return nil
}

func (m *Manager) remove(tag string) error {
	if !m.owned(tag) {
		return nil
	}
	name := m.prefix() + tag
	if m.Platform.ServiceIsActive(name) {
		if err := m.Platform.ServiceStop(name); err != nil {
			return err
		}
	}
	if m.Platform.ServiceIsEnabled(name) {
		if err := m.Platform.ServiceDisable(name); err != nil {
			return err
		}
	}
	if err := os.Remove(m.path(tag)); err != nil {
		return err
	}
	return m.reload()
}

func (m *Manager) setup(tag string, active bool) error {
	unit, mode, err := m.unit(tag)
	if err != nil {
		return err
	}
	path := m.path(tag)
	if !filepath.IsAbs(path) || !filepath.IsAbs(m.Paths.QuickCommand) {
		return errors.New("前端需要已安装的 xrayctl 和服务目录")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) && !m.owned(tag) {
		return fmt.Errorf("拒绝覆盖非托管服务 %s", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	if err := jsonx.WriteFileAtomic(path, []byte(unit), mode, -1, -1); err != nil {
		return err
	}
	if err := m.reload(); err != nil {
		return err
	}
	name := m.prefix() + tag
	if m.Platform.ServiceIsEnabled("") && !m.Platform.ServiceIsEnabled(name) {
		if err := m.Platform.ServiceEnable(name); err != nil {
			return err
		}
	}
	if active {
		if err := m.Platform.ServiceRestart(name, true); err != nil {
			return fmt.Errorf("%s 启动失败：%w", name, err)
		}
		if m.Platform.DetectInitSystem() == platform.InitOpenRC {
			time.Sleep(300 * time.Millisecond)
		}
		if !m.Platform.ServiceIsActive(name) {
			return fmt.Errorf("%s 未运行", name)
		}
	} else if m.Platform.ServiceIsActive(name) {
		return m.Platform.ServiceStop(name)
	}
	return nil
}

func (m *Manager) TxPrepare(tx *extension.TxContext) error {
	for tag, in := range m.frontends(tx.CandidateCfg) {
		_, before := jsonx.FindInbound(tx.ConfigSnapshot, tag)
		if jsonx.Equal(before, in) {
			continue
		}
		if err := m.Check(in); err != nil {
			return err
		}
	}
	return nil
}

// Compare inbounds only. Quota changes update Xray routing rules without
// disconnecting other authenticated sessions.
func (m *Manager) syncChanges(from, to object, active bool) error {
	old, next := m.frontends(from), m.frontends(to)
	for tag := range old {
		if next[tag] == nil {
			if err := m.remove(tag); err != nil {
				return err
			}
		}
	}
	for tag, in := range next {
		if !jsonx.Equal(old[tag], in) {
			if err := m.setup(tag, active); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Manager) TxAfterRestart(tx *extension.TxContext) error {
	tx.Scratch[m.Name()] = true
	return m.syncChanges(tx.ConfigSnapshot, tx.CandidateCfg, tx.OldActive)
}

func (m *Manager) TxRollback(tx *extension.TxContext) error {
	if tx.Scratch[m.Name()] != true {
		return nil
	}
	return m.syncChanges(tx.CandidateCfg, tx.ConfigSnapshot, tx.OldActive)
}

func (m *Manager) installed() []string {
	var tags []string
	dir := filepath.Dir(m.path("node"))
	if dir == "." {
		return nil
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), m.prefix()) {
			continue
		}
		tag := strings.TrimPrefix(e.Name(), m.prefix())
		if m.Platform.DetectInitSystem() == platform.InitSystemd {
			tag = strings.TrimSuffix(tag, ".service")
		}
		if m.owned(tag) {
			tags = append(tags, tag)
		}
	}
	return tags
}

func (m *Manager) RestoreVerify(cfg, _ object) error {
	next := m.frontends(cfg)
	for _, tag := range m.installed() {
		if next[tag] == nil {
			if err := m.remove(tag); err != nil {
				return err
			}
		}
	}
	for tag, in := range next {
		if err := m.Check(in); err != nil {
			return err
		}
		if err := m.setup(tag, m.Platform.ServiceIsActive("")); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) RestoreRollback(_, _ object) error {
	cfg, err := m.ReadConfig()
	if os.IsNotExist(err) {
		return m.RestoreVerify(nil, nil)
	}
	if err != nil {
		return err
	}
	return m.RestoreVerify(cfg, nil)
}

func (m *Manager) RefreshFrontend() error {
	cfg, err := m.ReadConfig()
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(m.frontends(cfg)) == 0 {
		return nil
	}
	return m.RestoreVerify(cfg, nil)
}

func (m *Manager) PostXrayInstall() {
	if err := m.RefreshFrontend(); err != nil {
		m.Term.Warn(m.Title + " 服务同步失败：" + err.Error())
	}
}

func (m *Manager) ServiceAction(phase, action string) {
	for _, tag := range m.installed() {
		name := m.prefix() + tag
		var err error
		switch phase + "/" + action {
		case "pre/stop":
			err = m.Platform.ServiceStop(name)
		case "pre/disable":
			err = m.Platform.ServiceDisable(name)
		case "post/start":
			err = m.Platform.ServiceStart(name)
		case "post/restart":
			err = m.Platform.ServiceRestart(name, true)
		case "post/enable":
			err = m.Platform.ServiceEnable(name)
		}
		if err != nil {
			m.Term.Warn(name + "：" + err.Error())
		}
	}
}

func (m *Manager) Uninstall(phase string, _ object, step extension.UninstallStep) {
	if phase != "post_xray" {
		return
	}
	for _, tag := range m.installed() {
		step("清理 "+m.prefix()+tag, func() error { return m.remove(tag) })
	}
}

func (m *Manager) ResidualPaths() []string {
	var paths []string
	for _, tag := range m.installed() {
		paths = append(paths, m.path(tag))
	}
	return paths
}

func (m *Manager) StatusCardRows() []extension.CardRow {
	tags := m.installed()
	if len(tags) == 0 {
		return nil
	}
	n := 0
	for _, tag := range tags {
		if m.Platform.ServiceIsActive(m.prefix() + tag) {
			n++
		}
	}
	return []extension.CardRow{{Key: m.Title, Value: fmt.Sprintf("%d/%d 运行中", n, len(tags))}}
}

// Run reports readiness after the protocol has bound its socket.
func (m *Manager) Run(ctx context.Context, tag string, listen func(object) (Server, error)) error {
	cfg, err := m.ReadConfig()
	if err != nil {
		return err
	}
	in := m.frontends(cfg)[tag]
	if in == nil {
		return fmt.Errorf("未找到 %s 入站", m.Title)
	}
	server, err := listen(in)
	if err != nil {
		return err
	}
	defer server.Close()
	if path := os.Getenv("NOTIFY_SOCKET"); path != "" {
		conn, e := net.Dial("unixgram", path)
		if e == nil {
			_, e = conn.Write([]byte("READY=1"))
			conn.Close()
		}
		if e != nil {
			return e
		}
	}
	return server.Serve(ctx)
}

type Server interface {
	Serve(context.Context) error
	Close() error
}
