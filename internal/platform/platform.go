package platform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
)

// InitSystem identifies the Linux init system.
type InitSystem string

const (
	InitSystemd InitSystem = "systemd"
	InitOpenRC  InitSystem = "openrc"
	InitUnknown InitSystem = ""
)

// CmdResult holds captured command output and exit code.
type CmdResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
}

// Runner abstracts external command execution for testing.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (CmdResult, error)
	LookPath(file string) (string, error)
}

// ExecRunner executes commands on the host OS.
type ExecRunner struct{}

// Run executes name with args and captures stdout/stderr.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) (CmdResult, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	res := CmdResult{Stdout: outBuf.String(), Stderr: errBuf.String()}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
		return res, err
	}
	return res, nil
}

// LookPath locates an executable on PATH.
func (ExecRunner) LookPath(file string) (string, error) {
	return exec.LookPath(file)
}

// Manager provides Linux platform, service, package, and locking operations.
type Manager struct {
	Paths  *config.Paths
	Runner Runner
}

// New creates a platform Manager.
func New(paths *config.Paths, runner Runner) *Manager {
	if runner == nil {
		runner = ExecRunner{}
	}
	return &Manager{Paths: paths, Runner: runner}
}

// CommandExists reports whether name is found on PATH.
func (m *Manager) CommandExists(name string) bool {
	_, err := m.Runner.LookPath(name)
	return err == nil
}

// IsLinux reports whether the runtime OS is Linux.
func IsLinux() bool {
	return runtime.GOOS == "linux"
}

// IsRoot reports whether the effective UID is 0.
func IsRoot() bool {
	return os.Geteuid() == 0
}

// IsAlpine reports whether /etc/os-release identifies Alpine Linux.
func IsAlpine() bool {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "ID=alpine" {
			return true
		}
	}
	return false
}

// DetectInitSystem returns systemd, openrc, or InitUnknown.
func (m *Manager) DetectInitSystem() InitSystem {
	switch m.Paths.PlatformOverride {
	case "systemd":
		return InitSystemd
	case "openrc":
		return InitOpenRC
	case "":
	default:
		return InitUnknown
	}
	if m.CommandExists("rc-service") && m.CommandExists("rc-update") && IsAlpine() {
		return InitOpenRC
	}
	if m.CommandExists("systemctl") {
		if info, err := os.Stat("/run/systemd/system"); err == nil && info.IsDir() {
			return InitSystemd
		}
		if m.Paths.Testing {
			return InitSystemd
		}
	}
	return InitUnknown
}

// RequireSupported validates Linux + systemd/OpenRC.
func (m *Manager) RequireSupported() error {
	if !IsLinux() {
		return fmt.Errorf("仅支持 Linux；当前系统是 %s。", runtime.GOOS)
	}
	if m.DetectInitSystem() == InitUnknown {
		return errors.New("需要 systemd，或 Alpine Linux + OpenRC。")
	}
	return nil
}

// Run runs a command with a default background context.
func (m *Manager) Run(name string, args ...string) (CmdResult, error) {
	return m.Runner.Run(context.Background(), name, args...)
}

// RunTimeout runs a command with a timeout.
func (m *Manager) RunTimeout(timeout time.Duration, name string, args ...string) (CmdResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return m.Runner.Run(ctx, name, args...)
}

// ServiceExists reports whether the named service unit exists.
func (m *Manager) ServiceExists(name string) bool {
	if name == "" {
		name = m.Paths.ServiceName
	}
	switch m.DetectInitSystem() {
	case InitSystemd:
		unit := name + ".service"
		res, err := m.Run("systemctl", "list-unit-files", unit, "--no-legend")
		return err == nil && strings.Contains(res.Stdout, unit)
	case InitOpenRC:
		path := filepath.Join(m.Paths.OpenRCInitDir, name)
		if name == m.Paths.ServiceName {
			path = m.Paths.OpenRCService
		}
		fi, err := os.Stat(path)
		return err == nil && !fi.IsDir() && (fi.Mode()&0o111) != 0
	default:
		return false
	}
}

// ServiceIsActive reports whether the service is currently running.
func (m *Manager) ServiceIsActive(name string) bool {
	if name == "" {
		name = m.Paths.ServiceName
	}
	switch m.DetectInitSystem() {
	case InitSystemd:
		_, err := m.Run("systemctl", "is-active", "--quiet", name)
		return err == nil
	case InitOpenRC:
		if !m.ServiceExists(name) {
			return false
		}
		_, err := m.Run("rc-service", name, "status")
		return err == nil
	default:
		return false
	}
}

// ServiceIsStopped reports whether the service is explicitly stopped (not failed/unknown).
func (m *Manager) ServiceIsStopped(name string) bool {
	if name == "" {
		name = m.Paths.ServiceName
	}
	switch m.DetectInitSystem() {
	case InitSystemd:
		res, err := m.Run("systemctl", "show", name, "-p", "LoadState", "-p", "ActiveState")
		if err != nil {
			return false
		}
		state := "\n" + res.Stdout + "\n"
		return strings.Contains(state, "\nLoadState=loaded\n") &&
			strings.Contains(state, "\nActiveState=inactive\n")
	case InitOpenRC:
		if !m.ServiceExists(name) {
			return false
		}
		res, _ := m.Run("rc-service", name, "status")
		return res.ExitCode == 3
	default:
		return false
	}
}

// ServiceIsEnabled reports whether the service starts on boot.
func (m *Manager) ServiceIsEnabled(name string) bool {
	if name == "" {
		name = m.Paths.ServiceName
	}
	switch m.DetectInitSystem() {
	case InitSystemd:
		_, err := m.Run("systemctl", "is-enabled", "--quiet", name)
		return err == nil
	case InitOpenRC:
		res, err := m.Run("rc-update", "show", "default")
		if err != nil {
			return false
		}
		for _, line := range strings.Split(res.Stdout, "\n") {
			fields := strings.Fields(line)
			if len(fields) > 0 && fields[0] == name {
				return true
			}
		}
		return false
	default:
		return false
	}
}

// ServiceStart starts the named service.
func (m *Manager) ServiceStart(name string) error {
	if name == "" {
		name = m.Paths.ServiceName
	}
	switch m.DetectInitSystem() {
	case InitSystemd:
		_, err := m.Run("systemctl", "start", name)
		return err
	case InitOpenRC:
		_, err := m.Run("rc-service", name, "start")
		return err
	default:
		return errors.New("未检测到受支持的 init 系统。")
	}
}

// ServiceStop stops the named service.
func (m *Manager) ServiceStop(name string) error {
	if name == "" {
		name = m.Paths.ServiceName
	}
	switch m.DetectInitSystem() {
	case InitSystemd:
		_, err := m.Run("systemctl", "stop", name)
		return err
	case InitOpenRC:
		_, err := m.Run("rc-service", name, "stop")
		return err
	default:
		return errors.New("未检测到受支持的 init 系统。")
	}
}

// ServiceRestart restarts the named service (handling OpenRC stale pidfiles).
func (m *Manager) ServiceRestart(name string, skipDaemonReload bool) error {
	if name == "" {
		name = m.Paths.ServiceName
	}
	switch m.DetectInitSystem() {
	case InitSystemd:
		if !skipDaemonReload {
			_, _ = m.Run("systemctl", "daemon-reload")
		}
		_, err := m.Run("systemctl", "restart", name)
		return err
	case InitOpenRC:
		if m.ServiceIsActive(name) {
			_, err := m.Run("rc-service", name, "restart")
			return err
		}
		_, _ = m.Run("rc-service", name, "zap")
		_ = os.Remove("/run/" + name + ".pid")
		_, err := m.Run("rc-service", name, "start")
		return err
	default:
		return errors.New("未检测到受支持的 init 系统。")
	}
}

// ServiceEnable enables a service at boot.
func (m *Manager) ServiceEnable(name string) error {
	if name == "" {
		name = m.Paths.ServiceName
	}
	switch m.DetectInitSystem() {
	case InitSystemd:
		_, err := m.Run("systemctl", "enable", name)
		return err
	case InitOpenRC:
		_, err := m.Run("rc-update", "add", name, "default")
		return err
	default:
		return errors.New("未检测到受支持的 init 系统。")
	}
}

// ServiceDisable disables a service at boot.
func (m *Manager) ServiceDisable(name string) error {
	if name == "" {
		name = m.Paths.ServiceName
	}
	switch m.DetectInitSystem() {
	case InitSystemd:
		_, err := m.Run("systemctl", "disable", name)
		return err
	case InitOpenRC:
		_, err := m.Run("rc-update", "del", name, "default")
		return err
	default:
		return errors.New("未检测到受支持的 init 系统。")
	}
}

// ServiceDisableNow stops and disables a service unit (best effort).
func (m *Manager) ServiceDisableNow(name string) {
	switch m.DetectInitSystem() {
	case InitSystemd:
		_, _ = m.Run("systemctl", "disable", "--now", name)
	case InitOpenRC:
		_, _ = m.Run("rc-service", name, "stop")
		_, _ = m.Run("rc-update", "del", name, "default")
	}
}

// ServiceStatus returns status output for the named service.
func (m *Manager) ServiceStatus(name string) (string, error) {
	if name == "" {
		name = m.Paths.ServiceName
	}
	switch m.DetectInitSystem() {
	case InitSystemd:
		res, err := m.Run("systemctl", "--no-pager", "--full", "status", name)
		return res.Stdout + res.Stderr, err
	case InitOpenRC:
		res, err := m.Run("rc-service", name, "status")
		return res.Stdout + res.Stderr, err
	default:
		return "", errors.New("未检测到受支持的 init 系统。")
	}
}

// ServiceLogs fetches the last N lines of journald/OpenRC logs.
func (m *Manager) ServiceLogs(name string, lines int) (string, error) {
	if name == "" {
		name = m.Paths.ServiceName
	}
	n := strconv.Itoa(lines)
	switch m.DetectInitSystem() {
	case InitSystemd:
		res, err := m.Run("journalctl", "-u", name, "-n", n, "--no-pager")
		return res.Stdout + res.Stderr, err
	case InitOpenRC:
		errLog := filepath.Join(m.Paths.LogDir, "openrc-error.log")
		outLog := filepath.Join(m.Paths.LogDir, "openrc.log")
		if name != m.Paths.ServiceName {
			short := strings.TrimPrefix(name, "xrayctl-")
			errLog = filepath.Join(m.Paths.LogDir, short+"-error.log")
			outLog = filepath.Join(m.Paths.LogDir, short+".log")
		}
		res, err := m.Run("tail", "-n", n, errLog, outLog)
		return res.Stdout + res.Stderr, err
	default:
		return "", errors.New("无法识别服务管理器。")
	}
}

// ServiceHookCommand returns the shell command string for Certbot pre/post hooks.
func (m *Manager) ServiceHookCommand(action string) string {
	switch m.DetectInitSystem() {
	case InitSystemd:
		return fmt.Sprintf("systemctl %s %s", action, m.Paths.ServiceName)
	case InitOpenRC:
		return fmt.Sprintf("rc-service %s %s", m.Paths.ServiceName, action)
	default:
		return ""
	}
}

// DaemonReload reloads systemd units (no-op on OpenRC).
func (m *Manager) DaemonReload() {
	if m.DetectInitSystem() == InitSystemd {
		_, _ = m.Run("systemctl", "daemon-reload")
	}
}

// PkgManager detects the host package manager.
func (m *Manager) PkgManager() string {
	for _, item := range []struct{ bin, name string }{
		{"apt-get", "apt"},
		{"apk", "apk"},
		{"dnf", "dnf"},
		{"yum", "yum"},
		{"pacman", "pacman"},
		{"zypper", "zypper"},
	} {
		if m.CommandExists(item.bin) {
			return item.name
		}
	}
	return ""
}

// InstallPackages installs missing OS packages via the detected package manager.
func (m *Manager) InstallPackages(pkgs ...string) error {
	var missing []string
	for _, pkg := range pkgs {
		if !m.CommandExists(pkg) {
			missing = append(missing, pkg)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	mgr := m.PkgManager()
	if mgr == "" {
		return fmt.Errorf("未识别包管理器，请手动安装：%s", strings.Join(missing, " "))
	}
	timeout := time.Duration(m.Paths.AptTimeoutSecs) * time.Second
	switch mgr {
	case "apt":
		opts := []string{"-o", "Acquire::Retries=2", "-o", "Acquire::http::Timeout=15", "-o", "Acquire::https::Timeout=15", "-o", "Dpkg::Use-Pty=0"}
		if m.Paths.AptForceIPv4 == "1" || m.Paths.AptForceIPv4 == "true" || m.Paths.AptForceIPv4 == "yes" {
			opts = append(opts, "-o", "Acquire::ForceIPv4=true")
		}
		_, _ = m.RunTimeout(timeout, "apt-get", append(opts, "update", "-y")...)
		installArgs := append(opts, "install", "-y", "--no-install-recommends")
		installArgs = append(installArgs, missing...)
		_, err := m.RunTimeout(timeout, "apt-get", installArgs...)
		if err != nil {
			return fmt.Errorf("APT 依赖安装失败：%w", err)
		}
		return nil
	case "apk":
		args := append([]string{"add", "--no-cache"}, missing...)
		_, err := m.Run("apk", args...)
		return err
	case "dnf":
		args := append([]string{"install", "-y"}, missing...)
		_, err := m.Run("dnf", args...)
		return err
	case "yum":
		args := append([]string{"install", "-y"}, missing...)
		_, err := m.Run("yum", args...)
		return err
	case "pacman":
		args := append([]string{"-Sy", "--noconfirm"}, missing...)
		_, err := m.Run("pacman", args...)
		return err
	case "zypper":
		args := append([]string{"--non-interactive", "install"}, missing...)
		_, err := m.Run("zypper", args...)
		return err
	default:
		return fmt.Errorf("不支持的包管理器：%s", mgr)
	}
}

// FileLock holds an exclusive advisory flock.
type FileLock struct {
	file *os.File
}

// AcquireLock acquires an exclusive non-blocking flock with optional retries.
func AcquireLock(path string, retries int, retryDelay time.Duration) (*FileLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for i := 0; ; i++ {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return &FileLock{file: f}, nil
		}
		if i >= retries {
			_ = f.Close()
			return nil, fmt.Errorf("lock busy: %s", path)
		}
		time.Sleep(retryDelay)
	}
}

// Release releases the held lock and closes the file descriptor.
func (l *FileLock) Release() {
	if l == nil || l.file == nil {
		return
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	_ = l.file.Close()
	l.file = nil
}

// HasNetAdmin reports whether the current process holds CAP_NET_ADMIN.
func HasNetAdmin() bool {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return true
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "CapEff:") {
			raw := strings.TrimSpace(strings.TrimPrefix(line, "CapEff:"))
			if len(raw) > 8 {
				raw = raw[len(raw)-8:]
			}
			val, err := strconv.ParseUint(raw, 16, 64)
			if err != nil {
				return true
			}
			return (val & 0x1000) != 0
		}
	}
	return true
}

// ServiceMainPID reads the main PID of the managed Xray service.
func (m *Manager) ServiceMainPID() (int, error) {
	switch m.DetectInitSystem() {
	case InitSystemd:
		res, err := m.Run("systemctl", "show", m.Paths.ServiceName, "-p", "MainPID", "--value")
		if err != nil {
			return 0, err
		}
		pid, err := strconv.Atoi(strings.TrimSpace(res.Stdout))
		if err != nil || pid <= 0 {
			return 0, fmt.Errorf("invalid MainPID: %q", res.Stdout)
		}
		return pid, nil
	case InitOpenRC:
		data, err := os.ReadFile("/run/" + m.Paths.ServiceName + ".pid")
		if err != nil {
			return 0, err
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil || pid <= 0 {
			return 0, fmt.Errorf("invalid pidfile value: %q", string(data))
		}
		return pid, nil
	default:
		return 0, errors.New("unsupported init system")
	}
}
