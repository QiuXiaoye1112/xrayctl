package uninstall

import (
	"errors"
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
)

var dangerousPaths = map[string]bool{
	"/": true, "/usr": true, "/usr/local": true, "/etc": true,
	"/var": true, "/var/lib": true, "/var/log": true, "/opt": true,
	"/home": true, "/root": true,
}

// Manager performs ownership-verified complete uninstall using extension hooks.
type Manager struct {
	Paths    *config.Paths
	Platform *platform.Manager
	Store    *state.Store
	Term     *ui.Terminal
	Ext      *extension.Registry

	TrafficRemoveAll func() error
	DisableBBR       func() error
	IsCertbotVenv    func() bool
	RunCertbotDelete func(certName string) error
}

// New creates an uninstall Manager.
func New(paths *config.Paths, plat *platform.Manager, store *state.Store, term *ui.Terminal, extReg *extension.Registry) *Manager {
	if extReg == nil {
		extReg = extension.DefaultRegistry
	}
	return &Manager{
		Paths:    paths,
		Platform: plat,
		Store:    store,
		Term:     term,
		Ext:      extReg,
	}
}

func safeRemoveManagedDir(term *ui.Terminal, metaSnap map[string]any, key, path string) error {
	if path == "" || !strings.HasPrefix(path, "/") || dangerousPaths[path] {
		msg := "拒绝删除危险路径：" + path
		term.Warn(msg)
		return ui.Reported(errors.New(msg))
	}
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	recorded := jsonx.String(jsonx.Map(metaSnap, "managedResources"), key)
	if recorded == "" || recorded != path {
		msg := "缺少有效资产登记，拒绝删除：" + path
		term.Warn(msg)
		return ui.Reported(errors.New(msg))
	}
	return os.RemoveAll(path)
}

func safeRemoveManagedFile(term *ui.Terminal, metaSnap map[string]any, key, path string) error {
	if path == "" || !strings.HasPrefix(path, "/") || dangerousPaths[path] {
		msg := "拒绝删除危险路径：" + path
		term.Warn(msg)
		return ui.Reported(errors.New(msg))
	}
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	recorded := jsonx.String(jsonx.Map(metaSnap, "managedResources"), key)
	if recorded == "" || recorded != path {
		msg := "缺少有效资产登记，拒绝删除：" + path
		term.Warn(msg)
		return ui.Reported(errors.New(msg))
	}
	return os.Remove(path)
}

func hasBackupMarker(paths *config.Paths) bool {
	fi, err := os.Lstat(paths.BackupDir)
	if err != nil || !fi.IsDir() || (fi.Mode()&os.ModeSymlink) != 0 {
		return false
	}
	mfi, err := os.Lstat(paths.BackupOwnershipFile)
	if err != nil || !mfi.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(paths.BackupOwnershipFile)
	return err == nil && strings.TrimSpace(string(data)) == config.BackupOwnershipMagic
}

// Run executes the full ownership-verified uninstallation after explicit DELETE confirmation.
func (m *Manager) Run() error {
	m.Term.Heading("卸载清理")
	m.Term.CardOpen("⚠ 即将永久删除以下 xrayctl 受管数据（不保留备份）")
	m.Term.CardLine("• Xray 核心程序、所有入站配置及用户凭据")
	m.Term.CardLine("• 托管扩展服务与运行时规则")
	m.Term.CardLine("• 托管 TLS 证书副本、Let's Encrypt 证书与续期任务")
	m.Term.CardLine("• Cloudflare 凭据、独立 Certbot 环境与 BBR 持久化配置")
	m.Term.CardLine("• 运行日志、元数据及全部 xrayctl 手动备份")
	m.Term.CardClose()
	m.Term.CardOpen("✓ 以下系统组件与外部文件将保持原样")
	m.Term.CardLine("• 系统 Nginx / Apache / 其他服务与系统软件包 (curl/python3/jq)")
	m.Term.CardLine("• 系统 Certbot、/etc/letsencrypt 及其他网站证书")
	m.Term.CardLine("• Cloudflare DNS 记录及非 xrayctl 管理的配置")
	m.Term.CardClose()

	ans, err := m.Term.ReadLine("\n  请输入 DELETE 确认卸载: ")
	if err != nil || strings.TrimSpace(ans) != "DELETE" {
		m.Term.Info("已取消。")
		return nil
	}
	_, _ = fmt.Fprintln(m.Term.Out)

	metaSnap := m.Store.ReadMetaOrEmpty()
	stepFailures := 0
	runStep := func(desc string, fn func() error) {
		_, _ = fmt.Fprintf(m.Term.Out, "  %s ", ui.PadRight(desc, 24))
		if err := fn(); err == nil {
			_, _ = fmt.Fprintln(m.Term.Out, "✓")
		} else {
			_, _ = fmt.Fprintln(m.Term.Out, "✗")
			stepFailures++
		}
	}

	runStep("停止续期任务", func() error {
		if m.Platform.DetectInitSystem() == platform.InitOpenRC {
			if jsonx.String(jsonx.Map(metaSnap, "managedResources"), "renewHook") == m.Paths.CertRenewHook {
				_ = os.Remove(m.Paths.CertRenewHook)
			}
			_ = m.Store.MetaResourceRemoveExisting("renewHook")
			return nil
		}
		m.Platform.ServiceDisableNow("xrayctl-certbot-renew.timer")
		_ = os.Remove(m.Paths.CertRenewSystemdService())
		_ = os.Remove(m.Paths.CertRenewSystemdTimer())
		m.Platform.DaemonReload()
		_ = m.Store.MetaResourceRemoveExisting("renewTimer")
		_ = m.Store.MetaResourceRemoveExisting("renewService")
		return nil
	})
	runStep("删除流量统计", func() error {
		if m.TrafficRemoveAll != nil {
			return m.TrafficRemoveAll()
		}
		return nil
	})
	for _, ext := range m.Ext.All() {
		ext.Uninstall("pre_xray", metaSnap, runStep)
	}
	runStep("删除托管证书", func() error {
		var firstErr error
		for id, raw := range jsonx.Map(metaSnap, "certificates") {
			rec, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if jsonx.String(rec, "source") == "letsencrypt" && m.RunCertbotDelete != nil {
				if cn := jsonx.String(rec, "certName"); cn != "" {
					if err := m.RunCertbotDelete(cn); err != nil && firstErr == nil {
						firstErr = err
					}
				}
			}
			_ = os.Remove(filepath.Join(m.Paths.CertDir, id+".crt"))
			_ = os.Remove(filepath.Join(m.Paths.CertDir, id+".key"))
			_ = m.Store.MetaCertDelete(id)
		}
		return firstErr
	})
	runStep("删除 Cloudflare 凭据", func() error {
		err := safeRemoveManagedFile(m.Term, metaSnap, "cloudflareCredentials", m.Paths.CloudflareINI)
		_ = os.Remove(filepath.Dir(m.Paths.CloudflareINI))
		_ = m.Store.MetaResourceRemoveExisting("cloudflareCredentials")
		return err
	})
	runStep("删除 Certbot 环境", func() error {
		if _, err := os.Stat(m.Paths.CertbotVenv); err != nil {
			return nil
		}
		recorded := jsonx.String(jsonx.Map(metaSnap, "managedResources"), "certbotVenv")
		if recorded != m.Paths.CertbotVenv || (m.IsCertbotVenv != nil && !m.IsCertbotVenv()) {
			msg := "Certbot 环境未通过所有权验证，跳过删除。"
			m.Term.Warn(msg)
			return ui.Reported(errors.New(msg))
		}
		_ = safeRemoveManagedDir(m.Term, metaSnap, "certbotConfigDir", m.Paths.CertbotConfigDir)
		_ = safeRemoveManagedDir(m.Term, metaSnap, "certbotWorkDir", m.Paths.CertbotWorkDir)
		_ = safeRemoveManagedDir(m.Term, metaSnap, "certbotLogsDir", m.Paths.CertbotLogsDir)
		return safeRemoveManagedDir(m.Term, metaSnap, "certbotVenv", m.Paths.CertbotVenv)
	})
	runStep("卸载 Xray 核心", func() error {
		m.Platform.ServiceDisableNow(m.Paths.ServiceName)
		_ = os.Remove(m.Paths.OpenRCService)
		_ = os.Remove(filepath.Join(m.Paths.SystemdUnitDir, "xray.service"))
		_ = os.Remove(filepath.Join(m.Paths.SystemdUnitDir, "xray@.service"))
		_ = os.RemoveAll(filepath.Join(m.Paths.SystemdUnitDir, "xray.service.d"))
		_ = os.Remove(m.Paths.XrayBin)
		_ = os.RemoveAll(m.Paths.XrayShareDir)
		m.Platform.DaemonReload()
		return nil
	})
	runStep("清理 systemd 覆盖", func() error {
		if m.Platform.DetectInitSystem() == platform.InitSystemd {
			_ = os.Remove(filepath.Join(m.Paths.SystemdOverrideDir, "20-xrayctl-access.conf"))
			_ = os.Remove(filepath.Join(m.Paths.SystemdOverrideDir, "20-xrayctl-certificates.conf"))
			_ = os.Remove(m.Paths.SystemdOverrideDir)
			m.Platform.DaemonReload()
		}
		return nil
	})
	for _, ext := range m.Ext.All() {
		ext.Uninstall("post_xray", metaSnap, runStep)
	}
	runStep("删除运行用户组", func() error {
		ownedUser := jsonx.String(jsonx.Map(metaSnap, "managedResources"), "runtimeUserOwned")
		ownedGroup := jsonx.String(jsonx.Map(metaSnap, "managedResources"), "runtimeGroupOwned")
		if ownedUser != "" {
			if m.Platform.DetectInitSystem() == platform.InitOpenRC {
				_, _ = m.Platform.Run("deluser", m.Paths.RuntimeUser)
			} else {
				_, _ = m.Platform.Run("userdel", m.Paths.RuntimeUser)
			}
		}
		if ownedGroup != "" || m.Paths.RuntimeGroup == "xrayctl" {
			if m.Platform.DetectInitSystem() == platform.InitOpenRC {
				_, _ = m.Platform.Run("delgroup", m.Paths.RuntimeGroup)
			} else {
				_, _ = m.Platform.Run("groupdel", m.Paths.RuntimeGroup)
			}
		}
		return nil
	})
	runStep("删除快捷命令", func() error {
		if target, err := os.Readlink(m.Paths.QuickSymlink); err == nil && target == m.Paths.QuickCommand {
			_ = os.Remove(m.Paths.QuickSymlink)
		}
		if jsonx.String(jsonx.Map(metaSnap, "managedResources"), "quickCommand") == m.Paths.QuickCommand {
			_ = os.Remove(m.Paths.QuickCommand)
		}
		return nil
	})
	runStep("撤销 BBR 设置", func() error {
		if jsonx.String(jsonx.Map(metaSnap, "managedResources"), "bbrConfig") != "" && m.DisableBBR != nil {
			return m.DisableBBR()
		}
		return nil
	})
	runStep("删除 xrayctl 配置", func() error {
		_ = os.Remove(m.Paths.ConfigFile)
		if _, err := os.Stat(m.Paths.CertDir); err == nil {
			_ = safeRemoveManagedDir(m.Term, metaSnap, "certDir", m.Paths.CertDir)
		}
		_ = os.Remove(m.Paths.MetaFile)
		_ = os.Remove(m.Paths.ConfigDir)
		return nil
	})
	runStep("删除日志", func() error {
		if m.Paths.LogDir == "" || dangerousPaths[m.Paths.LogDir] {
			return nil
		}
		return os.RemoveAll(m.Paths.LogDir)
	})
	runStep("删除备份", func() error {
		if _, err := os.Stat(m.Paths.BackupDir); err != nil {
			return nil
		}
		recorded := jsonx.String(jsonx.Map(metaSnap, "managedResources"), "backupDir")
		if recorded == m.Paths.BackupDir || hasBackupMarker(m.Paths) {
			return os.RemoveAll(m.Paths.BackupDir)
		}
		msg := "备份目录缺少有效资产登记或 ownership marker，拒绝删除：" + m.Paths.BackupDir
		m.Term.Warn(msg)
		return ui.Reported(errors.New(msg))
	})

	_, _ = fmt.Fprintln(m.Term.Out)
	m.Term.Heading("残留检查")
	residuals := m.ScanResiduals()
	m.Term.Section("执行结果")
	m.Term.KV("失败步骤", strconv.Itoa(stepFailures), 10)
	m.Term.KV("检测残留", strconv.Itoa(residuals), 10)
	m.Term.Section("未修改的系统组件")
	_, _ = fmt.Fprint(m.Term.Out, "  • 系统 Certbot\n  • /etc/letsencrypt\n  • 其他网站证书\n  • 系统软件包\n")
	return nil
}

// ScanResiduals checks core paths and extension-reported ResidualPaths.
func (m *Manager) ScanResiduals() int {
	paths := []string{
		m.Paths.XrayBin,
		"/usr/local/bin/xray-linux-*",
		m.Paths.QuickCommand,
		m.Paths.QuickSymlink,
		m.Paths.ConfigDir,
		m.Paths.CertbotVenv,
		m.Paths.CloudflareINI,
		m.Paths.CertbotConfigDir,
		m.Paths.CertbotWorkDir,
		m.Paths.CertbotLogsDir,
		m.Paths.CertRenewSystemdTimer(),
		m.Paths.CertRenewSystemdService(),
		filepath.Join(m.Paths.SystemdUnitDir, "xray.service"),
		filepath.Join(m.Paths.SystemdUnitDir, "xray@.service"),
		filepath.Join(m.Paths.SystemdUnitDir, "xray.service.d"),
		m.Paths.OpenRCService,
		m.Paths.CertRenewHook,
		m.Paths.BackupDir,
		m.Paths.TrafficFile,
		m.Paths.TrafficSystemdService(),
		m.Paths.TrafficSystemdTimer(),
		m.Paths.TrafficOpenRCService(),
		m.Paths.BBRConfig,
		m.Paths.LogDir,
	}
	paths = append(paths, m.Ext.ResidualPaths()...)
	count := 0
	for _, p := range paths {
		if p == "" {
			continue
		}
		if strings.ContainsAny(p, "*?") {
			if matches, _ := filepath.Glob(p); len(matches) > 0 {
				_, _ = fmt.Fprintf(m.Term.Out, "  ✗ 残留: %s\n", p)
				count++
			}
			continue
		}
		if _, err := os.Stat(p); err == nil {
			_, _ = fmt.Fprintf(m.Term.Out, "  ✗ 残留: %s\n", p)
			count++
		}
	}
	return count
}
