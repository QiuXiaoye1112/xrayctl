package service

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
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
)

// Manager handles Xray installation, scoped-core upgrade, runtime permissions,
// service control, status/logs, BBR, quick command installation, and summaries.
type Manager struct {
	Paths     *config.Paths
	Platform  *platform.Manager
	Store     *state.Store
	Term      *ui.Terminal
	Protocols *protocol.Registry
	Ext       *extension.Registry

	CertCount          func() int
	SyncRenewalTimer   func() error
	TrafficLimitCount  func() int
	TrafficManaged     func() bool
	TrafficIsEnabled   func() bool
	TrafficCollect     func() error
	TrafficCollectLock func() error
	TrafficAcquireLock func() (*platform.FileLock, error)
	TrafficEnsure      func() error
	TrafficCleanupLeg  func() error
	TrafficRefreshWP   func() error
	TrafficChooseAddr  func(cfg map[string]any) (string, error)
	TrafficPrepareCfg  func(cfg map[string]any, addr string) (map[string]any, error)
	TrafficScoped      func() bool
	OutboundDisplay    func(cfg map[string]any, tag string) string
	OutboundDefault    func(cfg map[string]any, tag string) string
	HopRangeForTag     func(tag string) string
}

// New creates a service Manager.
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

// RestartService restarts Xray and verifies it stays active after a short startup grace.
func (m *Manager) RestartService(skipDaemonReload bool) error {
	if !m.Platform.ServiceExists("") {
		return nil
	}
	if !m.Store.TrafficLockHeld && m.Platform.ServiceIsActive("") && m.TrafficManaged != nil && m.TrafficManaged() && m.TrafficCollect != nil {
		if err := m.TrafficCollect(); err != nil {
			m.Term.Warn("重启前未能采集用户流量，未采集部分可能丢失。")
		}
	}
	if err := m.Platform.ServiceRestart("", skipDaemonReload); err != nil {
		return err
	}
	if !m.Platform.ServiceIsActive("") {
		out, _ := m.Platform.ServiceLogs("", 20)
		_, _ = fmt.Fprint(m.Term.Err, out)
		return errors.New("Xray 服务启动失败")
	}
	time.Sleep(1 * time.Second)
	if !m.Platform.ServiceIsActive("") {
		out, _ := m.Platform.ServiceLogs("", 20)
		_, _ = fmt.Fprint(m.Term.Err, out)
		return errors.New("Xray 服务启动后提前退出")
	}
	return nil
}

// SetupRuntimeAccess ensures runtime user/group, safe 0750 dirs, 0640 log files, and systemd drop-in.
func (m *Manager) SetupRuntimeAccess() error {
	createdGroup := false
	createdUser := false
	logUser := m.Paths.RuntimeUser
	logFiles := []string{
		filepath.Join(m.Paths.LogDir, "access.log"),
		filepath.Join(m.Paths.LogDir, "error.log"),
	}
	initSys := m.Platform.DetectInitSystem()
	if initSys == platform.InitOpenRC {
		if _, err := user.LookupGroup(m.Paths.RuntimeGroup); err != nil {
			_, _ = m.Platform.Run("addgroup", "-S", m.Paths.RuntimeGroup)
			createdGroup = true
		}
		if _, err := user.Lookup(m.Paths.RuntimeUser); err != nil {
			_, _ = m.Platform.Run("adduser", "-S", "-D", "-H", "-s", "/sbin/nologin", "-G", m.Paths.RuntimeGroup, m.Paths.RuntimeUser)
			createdUser = true
		}
		logFiles = append(logFiles, filepath.Join(m.Paths.LogDir, "openrc.log"), filepath.Join(m.Paths.LogDir, "openrc-error.log"))
	} else {
		if _, err := user.LookupGroup(m.Paths.RuntimeGroup); err != nil {
			_, _ = m.Platform.Run("groupadd", "--system", m.Paths.RuntimeGroup)
			createdGroup = true
		}
		logUser = "root"
		if m.Platform.ServiceExists("") {
			if res, err := m.Platform.Run("systemctl", "show", m.Paths.ServiceName, "--property=User", "--value"); err == nil {
				if u := strings.TrimSpace(res.Stdout); u != "" {
					logUser = u
				}
			}
		}
	}
	uid, gid := lookupUIDGID(m.Paths.RuntimeOwner, m.Paths.RuntimeGroup)
	for _, dir := range []string{m.Paths.ConfigDir, m.Paths.CertDir} {
		if err := platform.MakeRuntimeDir(dir, 0o750); err != nil {
			return err
		}
		if err := os.Chmod(dir, 0o750); err != nil {
			return err
		}
		_ = os.Chown(dir, uid, gid)
	}
	if fi, err := os.Lstat(m.Paths.LogDir); err == nil && (fi.Mode()&os.ModeSymlink) != 0 {
		return fmt.Errorf("日志目录不能是符号链接：%s", m.Paths.LogDir)
	}
	if err := platform.MakeRuntimeDir(m.Paths.LogDir, 0o750); err != nil {
		return err
	}
	if err := os.Chmod(m.Paths.LogDir, 0o750); err != nil {
		return err
	}
	_ = os.Chown(m.Paths.LogDir, uid, gid)
	logUID, logGID := lookupUIDGID(logUser, m.Paths.RuntimeGroup)
	for _, lf := range logFiles {
		if fi, err := os.Lstat(lf); err == nil && ((fi.Mode()&os.ModeSymlink) != 0 || !fi.Mode().IsRegular()) {
			return fmt.Errorf("日志路径必须是普通文件：%s", lf)
		}
		f, err := os.OpenFile(lf, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
		if err != nil {
			return err
		}
		_ = f.Close()
		_ = os.Chmod(lf, 0o640)
		_ = os.Chown(lf, logUID, logGID)
	}
	if entries, err := os.ReadDir(m.Paths.CertDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			p := filepath.Join(m.Paths.CertDir, e.Name())
			fi, err := os.Lstat(p)
			if err != nil || !fi.Mode().IsRegular() {
				continue
			}
			switch {
			case strings.HasSuffix(e.Name(), ".crt"):
				_ = os.Chmod(p, 0o644)
				_ = os.Chown(p, uid, gid)
			case strings.HasSuffix(e.Name(), ".key"):
				_ = os.Chmod(p, 0o640)
				_ = os.Chown(p, uid, gid)
			}
		}
	}
	if _, err := os.Stat(m.Paths.ConfigFile); err == nil {
		_ = os.Chmod(m.Paths.ConfigFile, 0o640)
		_ = os.Chown(m.Paths.ConfigFile, uid, gid)
	}
	if err := m.configureAccounting(); err != nil {
		return err
	}
	_ = m.Store.MetaResourceRegister("configDir", m.Paths.ConfigDir)
	_ = m.Store.MetaResourceRegister("certDir", m.Paths.CertDir)
	_ = m.Store.MetaResourceRegister("runtimeGroup", m.Paths.RuntimeGroup)
	if createdGroup {
		_ = m.Store.MetaResourceRegister("runtimeGroupOwned", m.Paths.RuntimeGroup)
	}
	if createdUser {
		_ = m.Store.MetaResourceRegister("runtimeUserOwned", m.Paths.RuntimeUser)
	}
	return nil
}

// Xray 26.6.27 publishes spliced download bytes only after ReadFrom
// returns. Use incremental counters so open connections count before restart.
const accountingEnv = "XRAY_BUF_SPLICE=disable"

func (m *Manager) configureAccounting() error {
	switch m.Platform.DetectInitSystem() {
	case platform.InitSystemd:
		path := filepath.Join(m.Paths.SystemdOverrideDir, "20-xrayctl-access.conf")
		dropIn := fmt.Sprintf("[Service]\nSupplementaryGroups=%s\nEnvironment=%s\n", m.Paths.RuntimeGroup, accountingEnv)
		if current, err := os.ReadFile(path); err == nil && string(current) == dropIn {
			return nil
		}
		if err := jsonx.WriteFileAtomic(path, []byte(dropIn), 0644, -1, -1); err != nil {
			return err
		}
		_ = os.Remove(filepath.Join(m.Paths.SystemdOverrideDir, "20-xrayctl-certificates.conf"))
		m.Platform.DaemonReload()
	case platform.InitOpenRC:
		path := m.Paths.OpenRCService
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		const marker = `description="Xray Service managed by xrayctl"`
		if strings.Contains(string(data), marker) && !strings.Contains(string(data), "XRAY_BUF_SPLICE=") {
			updated := strings.Replace(string(data), marker, marker+"\nexport "+accountingEnv, 1)
			return jsonx.WriteFileAtomic(path, []byte(updated), info.Mode().Perm(), -1, -1)
		}
	}
	return nil
}

func lookupUIDGID(owner, group string) (int, int) {
	uid, gid := -1, -1
	if u, err := user.Lookup(owner); err == nil {
		if n, err := strconv.Atoi(u.Uid); err == nil {
			uid = n
		}
	}
	if g, err := user.LookupGroup(group); err == nil {
		if n, err := strconv.Atoi(g.Gid); err == nil {
			gid = n
		}
	}
	return uid, gid
}

func (m *Manager) scopedCoreSupported() bool {
	return runtime.GOOS == "linux" && runtime.GOARCH == "amd64"
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func downloadToFile(url, dest string, timeout time.Duration) error {
	client := &http.Client{Timeout: timeout}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// ScopedCoreUpgrade atomically swaps in the verified pinned xctl-scoped-v1 core.
func (m *Manager) ScopedCoreUpgrade(mode string) error {
	if !m.scopedCoreSupported() || !m.Store.XrayInstalled() {
		if mode == "install" {
			return m.RestartService(false)
		}
		return nil
	}
	if _, err := os.Stat(m.Paths.ConfigFile); err != nil {
		if mode == "install" {
			return m.RestartService(false)
		}
		return nil
	}
	if hash, err := fileSHA256(m.Paths.XrayBin); err == nil && hash == config.XrayScopedSHA256 &&
		m.TrafficScoped != nil && m.TrafficScoped() {
		if mode == "install" {
			return m.RestartService(false)
		}
		return nil
	}
	stage, err := os.MkdirTemp(filepath.Dir(m.Paths.XrayBin), "xray.upgrade.*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	newBin := filepath.Join(stage, "new")
	prevBin := filepath.Join(stage, "previous")
	m.Term.Info("正在下载支持跨入站同名用户的 Xray 核心。")
	if err := downloadToFile(config.XrayScopedURL, newBin, 240*time.Second); err != nil {
		return err
	}
	actual, err := fileSHA256(newBin)
	if err != nil || actual != config.XrayScopedSHA256 {
		return errors.New("Xray 核心 SHA-256 校验失败。")
	}
	if err := os.Chmod(newBin, 0o755); err != nil {
		return err
	}
	res, err := m.Platform.Run(newBin, "version")
	if err != nil || !strings.Contains(res.Stdout, " xctl-scoped-v1 ") {
		return errors.New("下载的核心不含 xctl-scoped-v1 支持。")
	}
	if err := copyBin(m.Paths.XrayBin, prevBin, 0o755); err != nil {
		return err
	}
	var lock *platform.FileLock
	if m.TrafficAcquireLock != nil {
		lock, err = m.TrafficAcquireLock()
		if err != nil {
			return err
		}
		defer lock.Release()
	}
	active := m.Platform.ServiceIsActive("")
	if active && mode == "update" && m.TrafficManaged != nil && m.TrafficManaged() && m.TrafficCollectLock != nil {
		if err := m.TrafficCollectLock(); err != nil {
			return errors.New("无法采集升级前的流量，保留原核心。")
		}
	}
	if err := os.Rename(newBin, m.Paths.XrayBin); err != nil {
		return err
	}
	if active || mode == "install" {
		if err := m.RestartService(false); err != nil {
			_ = os.Rename(prevBin, m.Paths.XrayBin)
			if active {
				_ = m.RestartService(false)
			}
			return fmt.Errorf("核心切换失败，已恢复原核心：%w", err)
		}
	}
	m.Term.Info("已启用 Xray 跨入站独立计数。")
	return nil
}

func copyBin(src, dst string, mode os.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return jsonx.WriteFileAtomic(dst, data, mode, -1, -1)
}

func (m *Manager) writeOpenRCService() error {
	rc := fmt.Sprintf(`#!/sbin/openrc-run
name="Xray"
description="Xray Service managed by xrayctl"
command="%s"
command_args="run -config %s"
command_user="%s:%s"
capabilities="^cap_net_bind_service"
command_background=true
pidfile="/run/%s.pid"
output_log="%s/openrc.log"
error_log="%s/openrc-error.log"
export XRAY_LOCATION_ASSET="%s"
export %s

depend() {
  need net
  after firewall
}

start_pre() {
  checkpath --directory --mode 0750 --owner %s:%s "%s"
  "%s" run -test -format json -config "%s"
  checkpath --file --mode 0640 --owner %s:%s "%s/access.log"
  checkpath --file --mode 0640 --owner %s:%s "%s/error.log"
  checkpath --file --mode 0640 --owner %s:%s "%s/openrc.log"
  checkpath --file --mode 0640 --owner %s:%s "%s/openrc-error.log"
}
`, m.Paths.XrayBin, m.Paths.ConfigFile, m.Paths.RuntimeUser, m.Paths.RuntimeGroup,
		m.Paths.ServiceName, m.Paths.LogDir, m.Paths.LogDir, m.Paths.XrayShareDir, accountingEnv,
		m.Paths.RuntimeUser, m.Paths.RuntimeGroup, m.Paths.LogDir,
		m.Paths.XrayBin, m.Paths.ConfigFile,
		m.Paths.RuntimeUser, m.Paths.RuntimeGroup, m.Paths.LogDir,
		m.Paths.RuntimeUser, m.Paths.RuntimeGroup, m.Paths.LogDir,
		m.Paths.RuntimeUser, m.Paths.RuntimeGroup, m.Paths.LogDir,
		m.Paths.RuntimeUser, m.Paths.RuntimeGroup, m.Paths.LogDir)
	return os.WriteFile(m.Paths.OpenRCService, []byte(rc), 0o755)
}

func (m *Manager) installXrayCoreOpenRC(requested string) error {
	const asset = "Xray-linux-64.zip"
	if requested == "" {
		requested = config.XrayCorePinnedVersion
	}
	version := "v" + strings.TrimPrefix(requested, "v")
	base := config.XrayReleaseBase + "/" + version
	work, err := os.MkdirTemp(m.Paths.TmpDir, "xrayctl-openrc.*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(work) }()
	archive := filepath.Join(work, asset)
	dgst := archive + ".dgst"
	m.Term.Info("正在下载 Xray " + version + "。")
	if err := downloadToFile(base+"/"+asset, archive, 180*time.Second); err != nil {
		return fmt.Errorf("Xray 下载失败：%w", err)
	}
	if err := downloadToFile(base+"/"+asset+".dgst", dgst, 60*time.Second); err != nil {
		return fmt.Errorf("Xray 校验文件下载失败：%w", err)
	}
	dgstBytes, _ := os.ReadFile(dgst)
	expected := ""
	for _, line := range strings.Split(string(dgstBytes), "\n") {
		if strings.HasPrefix(line, "SHA2-256= ") {
			expected = strings.TrimSpace(strings.TrimPrefix(line, "SHA2-256= "))
			break
		}
	}
	actual, err := fileSHA256(archive)
	if err != nil || expected == "" || actual != expected {
		return errors.New("Xray SHA-256 校验失败。")
	}
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer func() { _ = zr.Close() }()
	_ = os.MkdirAll(filepath.Dir(m.Paths.XrayBin), 0o755)
	_ = os.MkdirAll(m.Paths.XrayShareDir, 0o755)
	for _, f := range zr.File {
		var dst string
		var mode os.FileMode
		switch f.Name {
		case "xray":
			dst, mode = m.Paths.XrayBin, 0o755
		case "geoip.dat", "geosite.dat":
			dst, mode = filepath.Join(m.Paths.XrayShareDir, f.Name), 0o644
		default:
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			return err
		}
		if err := jsonx.WriteFileAtomic(dst, data, mode, -1, -1); err != nil {
			return err
		}
	}
	return nil
}

// Only skip the installer if both geo assets are regular files.
func (m *Manager) hasGeoAssets() bool {
	for _, name := range []string{"geoip.dat", "geosite.dat"} {
		info, err := os.Stat(filepath.Join(m.Paths.XrayShareDir, name))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return false
		}
	}
	return true
}

// InstallOrUpdateXray installs or repairs Xray core, configures stats, and starts services.
func (m *Manager) InstallOrUpdateXray(version string) error {
	if !m.scopedCoreSupported() {
		return errors.New("仅支持 Linux AMD64。")
	}
	if version == "" {
		version = config.XrayCorePinnedVersion
	}
	scoped := false
	if m.scopedCoreSupported() {
		if strings.TrimPrefix(version, "v") == config.XrayCorePinnedVersion {
			scoped = true
		} else if m.TrafficScoped != nil && m.TrafficScoped() {
			return errors.New("切换到官方核心会合并同名账号的计数。请使用不带版本号的安装命令。")
		}
	}
	if m.Platform.ServiceIsActive("") && m.TrafficManaged != nil && m.TrafficManaged() && m.TrafficCollect != nil {
		if err := m.TrafficCollect(); err != nil {
			m.Term.Warn("安装前未能采集用户流量，未采集部分可能丢失。")
		}
	}
	var preserved map[string]any
	if cfg, err := m.Store.ReadConfig(); err == nil {
		if err := m.Store.ValidateCandidate(cfg); err != nil {
			return err
		}
		preserved = cfg
	}
	if scoped && m.Store.XrayInstalled() && m.hasGeoAssets() && m.Platform.ServiceExists("") {
		m.Term.Info("保留现有服务和地理数据，检查核心版本。")
	} else if m.Platform.DetectInitSystem() == platform.InitOpenRC {
		if err := m.installXrayCoreOpenRC(version); err != nil {
			return err
		}
	} else {
		installer, err := m.Store.TempJSONFile()
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(installer) }()
		m.Term.Info("从 XTLS 官方仓库下载安装脚本。")
		if err := downloadToFile(config.OfficialInstallerURL, installer, 180*time.Second); err != nil {
			return err
		}
		_ = os.Chmod(installer, 0o700)
		if _, err := os.Stat(m.Paths.ConfigFile); err != nil {
			_ = m.Store.WriteDefaultConfig()
		}
		res, err := m.Platform.Run("bash", installer, "install", "--version", strings.TrimPrefix(version, "v"))
		if err != nil {
			m.Term.Error("Xray 安装失败，安装器输出如下：", res.Stdout+res.Stderr)
			return ui.Reported(err)
		}
	}
	if !m.Store.XrayInstalled() {
		return fmt.Errorf("Xray 安装后未找到：%s", m.Paths.XrayBin)
	}
	if err := m.SetupRuntimeAccess(); err != nil {
		return err
	}
	if preserved != nil {
		if err := m.Store.WriteConfigAtomic(preserved); err != nil {
			return err
		}
		_ = m.Store.EnsureConfig()
	} else {
		if err := m.Store.WriteDefaultConfig(); err != nil {
			return err
		}
	}
	if m.TrafficManaged != nil && !m.TrafficManaged() && m.TrafficChooseAddr != nil && m.TrafficPrepareCfg != nil {
		if cfg, err := m.Store.ReadConfig(); err == nil {
			addr := jsonx.String(jsonx.Map(cfg, "api"), "listen")
			if addr == "" {
				addr, _ = m.TrafficChooseAddr(cfg)
			}
			if addr != "" {
				if prepared, err := m.TrafficPrepareCfg(cfg, addr); err == nil && m.Store.ValidateCandidate(prepared) == nil {
					_ = m.Store.WriteConfigAtomic(prepared)
				}
			}
		}
	}
	if m.Platform.DetectInitSystem() == platform.InitOpenRC {
		if err := m.writeOpenRCService(); err != nil {
			return err
		}
	}
	if err := m.InstallQuickCommand(); err != nil {
		return err
	}
	_ = m.Platform.ServiceEnable("")
	if scoped {
		if err := m.ScopedCoreUpgrade("install"); err != nil {
			return err
		}
	} else {
		if err := m.RestartService(false); err != nil {
			return err
		}
	}
	for _, ext := range m.Ext.All() {
		ext.PostXrayInstall()
	}
	if m.TrafficEnsure != nil {
		if err := m.TrafficEnsure(); err != nil {
			m.Term.Warn("用户流量采集任务启动失败，请检查定时服务。")
		}
	}
	if m.SyncRenewalTimer != nil {
		if err := m.SyncRenewalTimer(); err != nil {
			return err
		}
	}
	m.Term.Info("Xray 已安装/修复：" + m.XrayVersionSummary())
	return nil
}

// InstallQuickCommand installs the current executable to QuickCommand and creates QuickSymlink.
func (m *Manager) InstallQuickCommand() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.Paths.QuickCommand), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.Paths.QuickSymlink), 0o755); err != nil {
		return err
	}
	if !sameFile(exe, m.Paths.QuickCommand) {
		if err := copyBin(exe, m.Paths.QuickCommand, 0o755); err != nil {
			return err
		}
	}
	if fi, err := os.Lstat(m.Paths.QuickSymlink); err == nil && (fi.Mode()&os.ModeSymlink) == 0 && !sameFile(m.Paths.QuickSymlink, m.Paths.QuickCommand) {
		bak := m.Paths.QuickSymlink + ".bak-" + time.Now().Format("20060102-150405")
		_ = copyBin(m.Paths.QuickSymlink, bak, 0o755)
		m.Term.Info("旧版快捷命令已备份：" + bak)
	}
	_ = os.Remove(m.Paths.QuickSymlink)
	if err := os.Symlink(m.Paths.QuickCommand, m.Paths.QuickSymlink); err != nil {
		return err
	}
	_ = m.Store.MetaResourceRegister("quickCommand", m.Paths.QuickCommand)
	_ = m.Store.MetaResourceRegister("quickSymlink", m.Paths.QuickSymlink)
	return nil
}

func sameFile(a, b string) bool {
	fa, err1 := os.Stat(a)
	fb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(fa, fb)
}

// UpdateScriptResources refreshes owned resources and upgrades to the scoped core if needed.
func (m *Manager) UpdateScriptResources() error {
	if m.Platform.ServiceExists("") && m.TrafficManaged != nil && m.TrafficManaged() {
		if err := m.configureAccounting(); err != nil {
			return err
		}
	}
	if err := m.ScopedCoreUpgrade("update"); err != nil {
		return err
	}
	if err := m.InstallQuickCommand(); err != nil {
		return err
	}
	if m.TrafficIsEnabled != nil && m.TrafficIsEnabled() {
		if m.TrafficCleanupLeg != nil {
			if err := m.TrafficCleanupLeg(); err != nil {
				m.Term.Warn("旧版入站统计规则未能清理，用户额度仍可使用。")
			}
		}
		if m.Platform.DetectInitSystem() == platform.InitSystemd && m.TrafficRefreshWP != nil {
			if err := m.TrafficRefreshWP(); err != nil {
				return err
			}
		} else if m.Platform.DetectInitSystem() == platform.InitOpenRC {
			rcPath := m.Paths.TrafficOpenRCService()
			if _, err := os.Stat(rcPath); err == nil {
				_ = m.Platform.ServiceRestart("xrayctl-traffic-collect", false)
			}
		}
	}
	if m.SyncRenewalTimer != nil {
		if err := m.SyncRenewalTimer(); err != nil {
			return err
		}
	}
	for _, ext := range m.Ext.All() {
		if f, ok := ext.(interface{ RefreshFrontend() error }); ok {
			if err := f.RefreshFrontend(); err != nil {
				return err
			}
		}
	}
	m.Term.Info("xrayctl 管理脚本已更新。")
	return nil
}

// ServiceAction executes start/stop/restart/enable/disable with extension hooks.
func (m *Manager) ServiceAction(action string) error {
	if !m.Platform.ServiceExists("") {
		return errors.New("Xray 服务不存在。")
	}
	if (action == "stop" || action == "restart" || action == "disable") &&
		m.Platform.ServiceIsActive("") && m.TrafficManaged != nil && m.TrafficManaged() && m.TrafficCollect != nil {
		if err := m.TrafficCollect(); err != nil {
			m.Term.Warn("服务操作前未能采集用户流量，未采集部分可能丢失。")
		}
	}
	for _, ext := range m.Ext.All() {
		ext.ServiceAction("pre", action)
	}
	var err error
	switch action {
	case "start":
		err = m.Platform.ServiceStart("")
	case "stop":
		err = m.Platform.ServiceStop("")
	case "restart":
		err = m.Platform.ServiceRestart("", false)
	case "enable":
		err = m.Platform.ServiceEnable("")
		if err == nil {
			err = m.Platform.ServiceStart("")
		}
	case "disable":
		_ = m.Platform.ServiceStop("")
		err = m.Platform.ServiceDisable("")
	default:
		return fmt.Errorf("未知服务操作：%s", action)
	}
	if err != nil {
		return err
	}
	for _, ext := range m.Ext.All() {
		ext.ServiceAction("post", action)
	}
	m.Term.Info("服务操作完成：" + action)
	return nil
}

// ShowStatus renders the core status card, version info, service details, and extension details.
func (m *Manager) ShowStatus() {
	m.Term.Heading("Xray 运行状态")
	cfg, _ := m.Store.ReadConfig()
	inbCount := len(jsonx.Slice(cfg, "inbounds"))
	certCount := 0
	if m.CertCount != nil {
		certCount = m.CertCount()
	}
	limitCount := 0
	if m.TrafficLimitCount != nil {
		limitCount = m.TrafficLimitCount()
	}
	m.Term.CardOpen("核心与服务概览")
	m.Term.CardKV("Xray 核心", m.XrayVersionSummary(), 12)
	m.Term.CardKV("服务状态", fmt.Sprintf("%s  (自启: %s)", m.Term.StateBadge(m.ServiceStateSummary()), m.StartupStateSummary()), 12)
	for _, ext := range m.Ext.All() {
		for _, row := range ext.StatusCardRows() {
			m.Term.CardKV(row.Key, row.Value, 12)
		}
	}
	m.Term.CardKV("TCP BBR", m.Term.StateBadge(m.BBRStateSummary()), 12)
	m.Term.CardKV("入站 / 证书", fmt.Sprintf("%d 个入站 / %d 张证书", inbCount, certCount), 12)
	m.Term.CardKV("用户额度", fmt.Sprintf("已配置 %d 个用户", limitCount), 12)
	m.Term.CardKV("配置文件", m.Paths.ConfigFile, 12)
	m.Term.CardClose()

	if m.Store.XrayInstalled() {
		m.Term.Section("Xray 版本信息")
		if res, err := m.Platform.Run(m.Paths.XrayBin, "version"); err == nil {
			lines := strings.Split(strings.TrimSpace(res.Stdout), "\n")
			for i := 0; i < len(lines) && i < 2; i++ {
				_, _ = fmt.Fprintf(m.Term.Out, "  %s\n", lines[i])
			}
		}
	}
	if m.Platform.ServiceExists("") {
		m.Term.Section("服务单元详情")
		out, _ := m.Platform.ServiceStatus("")
		lines := strings.Split(strings.TrimSpace(out), "\n")
		for i := 0; i < len(lines) && i < 10; i++ {
			_, _ = fmt.Fprintf(m.Term.Out, "  %s\n", lines[i])
		}
	}
	for _, ext := range m.Ext.All() {
		ext.StatusDetail()
	}
}

// ShowLogs displays service logs, Xray error log, and extension logs.
func (m *Manager) ShowLogs(lines int) error {
	if lines <= 0 {
		lines = 100
	}
	m.Term.Heading("服务日志")
	out, firstErr := m.Platform.ServiceLogs("", lines)
	if out != "" {
		_, _ = fmt.Fprint(m.Term.Out, out)
	}
	errLog := filepath.Join(m.Paths.LogDir, "error.log")
	m.Term.Heading("Xray 错误日志 · " + errLog)
	if data, err := os.ReadFile(errLog); err == nil {
		allLines := strings.Split(string(data), "\n")
		start := len(allLines) - lines
		if start < 0 {
			start = 0
		}
		_, _ = fmt.Fprintln(m.Term.Out, strings.Join(allLines[start:], "\n"))
	} else if _, statErr := os.Stat(errLog); statErr == nil {
		m.Term.Warn("无法读取 Xray 错误日志：" + errLog)
	} else {
		m.Term.Info("尚未生成 Xray 错误日志。")
	}
	for _, ext := range m.Ext.All() {
		if err := ext.ShowLogs(lines); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// --- BBR ---

// BBRStateSummary reports current TCP congestion control state.
func (m *Manager) BBRStateSummary() string {
	data, err := os.ReadFile("/proc/sys/net/ipv4/tcp_congestion_control")
	if err != nil {
		return "不可用"
	}
	if strings.TrimSpace(string(data)) == "bbr" {
		return "已启用"
	}
	return "未启用"
}

// DisableBBR reverts xrayctl-managed BBR settings.
func (m *Manager) DisableBBR() error {
	if err := os.Remove(m.Paths.BBRConfig); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = m.Store.MetaResourceRemoveExisting("bbrConfig")
	return os.WriteFile("/proc/sys/net/ipv4/tcp_congestion_control", []byte("cubic\n"), 0o644)
}

// ManageBBR interactively toggles Linux TCP BBR.
func (m *Manager) ManageBBR() error {
	enable := m.BBRStateSummary() != "已启用"
	prompt := "当前已启用 BBR，是否关闭？"
	if enable {
		prompt = "启用 TCP BBR（含 fq 队列调度）？"
	}
	ok, err := m.Term.Confirm(prompt, true)
	if err != nil {
		return err
	}
	if !ok {
		m.Term.Info("已取消。")
		return nil
	}
	return m.SetBBR(enable)
}

// SetBBR applies a target state, so repeating a script cannot toggle it back.
func (m *Manager) SetBBR(enable bool) error {
	state := m.BBRStateSummary()
	if state == "不可用" {
		return errors.New("当前内核未暴露 TCP 拥塞控制接口")
	}
	if !enable && state != "已启用" {
		if _, err := os.Stat(m.Paths.BBRConfig); os.IsNotExist(err) {
			return nil
		}
	}
	avail, err := os.ReadFile("/proc/sys/net/ipv4/tcp_available_congestion_control")
	if err != nil {
		return fmt.Errorf("当前内核未暴露 TCP 拥塞控制接口，无法在此容器内管理 BBR：%w", err)
	}
	if !platform.HasNetAdmin() {
		return errors.New("当前 NAT/容器没有 NET_ADMIN 权限，无法修改内核拥塞控制。")
	}
	if !strings.Contains(" "+strings.TrimSpace(string(avail))+" ", " bbr ") {
		return fmt.Errorf("当前内核不支持 BBR。可用算法：%s", strings.TrimSpace(string(avail)))
	}
	if !enable {
		if err := m.DisableBBR(); err != nil {
			return err
		}
		m.Term.Info("BBR 已关闭。")
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(m.Paths.BBRConfig), 0o755); err != nil {
		return err
	}
	content := "net.core.default_qdisc=fq\nnet.ipv4.tcp_congestion_control=bbr\n"
	if err := os.WriteFile(m.Paths.BBRConfig, []byte(content), 0o644); err != nil {
		return err
	}
	if _, err := m.Platform.Run("sysctl", "-p", m.Paths.BBRConfig); err != nil {
		return err
	}
	if err := m.Store.MetaResourceRegister("bbrConfig", m.Paths.BBRConfig); err != nil {
		return err
	}
	m.Term.Info("BBR 已启用。")
	return nil
}

// --- Dashboard summaries ---

// XrayVersionSummary returns the first version token of the installed Xray core.
func (m *Manager) XrayVersionSummary() string {
	if !m.Store.XrayInstalled() {
		return "未安装"
	}
	res, err := m.Platform.Run(m.Paths.XrayBin, "version")
	if err != nil {
		return "未知"
	}
	fields := strings.Fields(res.Stdout)
	if len(fields) >= 2 {
		return fields[1]
	}
	return "未知"
}

// ServiceStateSummary returns "运行中", "已停止", or "未安装".
func (m *Manager) ServiceStateSummary() string {
	if !m.Platform.ServiceExists("") {
		return "未安装"
	}
	if m.Platform.ServiceIsActive("") {
		return "运行中"
	}
	return "已停止"
}

// StartupStateSummary returns "已启用" or "未启用".
func (m *Manager) StartupStateSummary() string {
	if m.Platform.ServiceIsEnabled("") {
		return "已启用"
	}
	return "未启用"
}

// ShowMainSummary renders the compact main-menu dashboard line.
func (m *Manager) ShowMainSummary() {
	cfg, _ := m.Store.ReadConfig()
	inbCount := len(jsonx.Slice(cfg, "inbounds"))
	certs := 0
	if m.CertCount != nil {
		certs = m.CertCount()
	}
	_, _ = fmt.Fprintf(m.Term.Out, "  状态 %s   Xray %s   BBR %s\n",
		m.Term.StateBadge(m.ServiceStateSummary()), m.XrayVersionSummary(), m.Term.StateBadge(m.BBRStateSummary()))
	_, _ = fmt.Fprintf(m.Term.Out, "  入站 %d 个   证书 %d 张\n", inbCount, certs)
}

// ShowMainInbounds prints the main-menu inbound overview table via Protocol.Summarize.
func (m *Manager) ShowMainInbounds() {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return
	}
	m.Term.Section("入站概览")
	inbounds := jsonx.Slice(cfg, "inbounds")
	if len(inbounds) == 0 {
		_, _ = fmt.Fprintln(m.Term.Out, "  ○ 暂无入站节点，请选择 [1] 入站管理 创建首个节点")
		return
	}
	meta := m.Store.ReadMetaOrEmpty()
	rows := [][]string{{"标签", "协议", "端口", "用户", "默认出站"}}
	for _, raw := range inbounds {
		inb, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		sum := m.Protocols.Summarize(inb, meta, m.Ext.EffectiveSocket)
		outTag := "direct"
		if m.OutboundDefault != nil {
			outTag = m.OutboundDefault(cfg, sum.Tag)
		}
		outDisp := outTag
		if m.OutboundDisplay != nil {
			outDisp = m.OutboundDisplay(cfg, outTag)
		}
		rows = append(rows, []string{sum.Tag, sum.ShortName, strconv.Itoa(sum.Port), strconv.Itoa(sum.UserCount), outDisp})
	}
	m.Term.InboundTable(rows, 16)
}

// ShowNodeSummary renders a single inbound detail card using Protocol.Summarize + extra hooks.
func (m *Manager) ShowNodeSummary(tag string) {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return
	}
	meta := m.Store.ReadMetaOrEmpty()
	sum := m.Protocols.Summarize(inb, meta, m.Ext.EffectiveSocket)
	outTag := "direct"
	if m.OutboundDefault != nil {
		outTag = m.OutboundDefault(cfg, tag)
	}
	outDisp := outTag
	if m.OutboundDisplay != nil {
		outDisp = m.OutboundDisplay(cfg, outTag)
	}
	host := jsonx.String(jsonx.InboundMeta(meta, tag), "host")

	m.Term.CardOpen("节点概览")
	m.Term.CardKV("协议 / 安全", fmt.Sprintf("%s · %s · %s", sum.DisplayName, sum.SummaryTransport, sum.SummarySecurity), 12)
	m.Term.CardKV("监听端口", strconv.Itoa(sum.Port), 12)
	if p, ok := m.Protocols.Get(sum.RawProtocol); ok {
		for _, row := range p.NodeSummaryExtra(tag, inb, meta, m.HopRangeForTag) {
			m.Term.CardKV(row.Key, row.Value, 12)
		}
	}
	if host != "" {
		m.Term.CardKV("连接地址", host, 12)
	}
	for _, ext := range m.Ext.All() {
		for _, row := range ext.NodeSummaryExtra(tag, inb, meta) {
			m.Term.CardKV(row.Key, row.Value, 12)
		}
	}
	m.Term.CardKV("用户 / 出站", fmt.Sprintf("%d 个用户  ·  默认出站 %s", sum.UserCount, outDisp), 12)
	m.Term.CardClose()
}
