package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Build-time metadata overridden via -ldflags.
var (
	Version = "1.1.1"
	Commit  = "development"
)

// Core pinned release constants matching the repository baseline.
const (
	XrayCorePinnedVersion = "26.6.27"
	XrayScopedURL         = "https://github.com/QiuXiaoye1112/xrayctl/releases/download/xray-scoped-v26.6.27-r2/xray-linux-amd64"
	XrayScopedSHA256      = "6b7f31ec10d1a530d3f9ebfd0eedfc5ad07655ffb95bf9f7c9e205f5de711784"
	OfficialInstallerURL  = "https://github.com/XTLS/Xray-install/raw/main/install-release.sh"
	XrayReleaseBase       = "https://github.com/XTLS/Xray-core/releases/download"
	BackupOwnershipMagic  = "xrayctl-backup-directory-v1"
	DefaultCollectSecs    = 60
	DefaultCertLockWait   = 300
	RepoOwner             = "QiuXiaoye1112"
	RepoName              = "xrayctl"
)

// Paths holds all managed filesystem paths, unit names, and runtime ownership
// settings. Values are loaded from the exact XRAYCTL_* environment overrides
// established by the Bash edition.
type Paths struct {
	XrayBin              string
	ConfigDir            string
	ConfigFile           string
	MetaFile             string
	CertDir              string
	LogDir               string
	XrayShareDir         string
	BackupDir            string
	BackupOwnershipFile  string
	TrafficFile          string
	TrafficLock          string
	TrafficCollectSecs   int
	TrafficNow           string
	SystemdUnitDir       string
	OpenRCInitDir        string
	QuickCommand         string
	QuickSymlink         string
	ServiceName          string
	SystemdUnit          string
	OpenRCService        string
	RuntimeOwner         string
	RuntimeUser          string
	RuntimeGroup         string
	SystemdOverrideDir   string
	LockFile             string
	TmpDir               string
	ObfsServerBin        string
	ObfsUDPConfig        string
	BBRConfig            string
	SbctlBBRConfig       string
	CertbotVenv          string
	CertbotBin           string
	CertbotConfigDir     string
	CertbotWorkDir       string
	CertbotLogsDir       string
	CertbotSharedLock    string
	CertbotSharedWaitSec int
	CloudflareINI        string
	CertRenewHook        string
	PublicHost           string
	PlatformOverride     string
	Testing              bool
	BinaryDownloadURL    string
	AptTimeoutSecs       int
	AptForceIPv4         string
	CertbotAccount       string
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envIntOr(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

// LoadFromEnv constructs Paths from the current process environment.
func LoadFromEnv() *Paths {
	configDir := envOr("XRAYCTL_CONFIG_DIR", "/usr/local/etc/xray")
	serviceName := envOr("XRAYCTL_SERVICE_NAME", "xray")
	systemdUnit := serviceName + ".service"
	backupDir := envOr("XRAYCTL_BACKUP_DIR", "/var/backups/xrayctl")
	lockFile := envOr("XRAYCTL_LOCK_FILE", "/run/lock/xrayctl.lock")
	testing := os.Getenv("XRAYCTL_TESTING") == "1"

	defaultCertLock := "/run/lock/certbot.lock"
	if testing {
		defaultCertLock = filepath.Join(filepath.Dir(lockFile), "certbot.lock")
	}

	certbotVenv := envOr("XRAYCTL_CERTBOT_VENV", "/opt/xrayctl/certbot")
	trafficFile := envOr("XRAYCTL_TRAFFIC_FILE", "/var/lib/xrayctl/traffic.json")
	trafficLock := envOr("XRAYCTL_TRAFFIC_LOCK", lockFile+".traffic")

	return &Paths{
		XrayBin:              envOr("XRAYCTL_XRAY_BIN", "/usr/local/bin/xray"),
		ConfigDir:            configDir,
		ConfigFile:           envOr("XRAYCTL_CONFIG_FILE", filepath.Join(configDir, "config.json")),
		MetaFile:             envOr("XRAYCTL_META_FILE", filepath.Join(configDir, "xrayctl.meta.json")),
		CertDir:              envOr("XRAYCTL_CERT_DIR", filepath.Join(configDir, "certs")),
		LogDir:               envOr("XRAYCTL_LOG_DIR", "/var/log/xray"),
		XrayShareDir:         envOr("XRAYCTL_SHARE_DIR", "/usr/local/share/xray"),
		BackupDir:            backupDir,
		BackupOwnershipFile:  filepath.Join(backupDir, ".xrayctl-owned"),
		TrafficFile:          trafficFile,
		TrafficLock:          trafficLock,
		TrafficCollectSecs:   envIntOr("XRAYCTL_TRAFFIC_COLLECT_INTERVAL", DefaultCollectSecs),
		TrafficNow:           os.Getenv("XRAYCTL_TRAFFIC_NOW"),
		SystemdUnitDir:       envOr("XRAYCTL_SYSTEMD_UNIT_DIR", "/etc/systemd/system"),
		OpenRCInitDir:        envOr("XRAYCTL_OPENRC_INIT_DIR", "/etc/init.d"),
		QuickCommand:         envOr("XRAYCTL_COMMAND_PATH", "/usr/local/sbin/xrayctl"),
		QuickSymlink:         envOr("XRAYCTL_SYMLINK_PATH", "/usr/local/bin/xrayctl"),
		ServiceName:          serviceName,
		SystemdUnit:          systemdUnit,
		OpenRCService:        envOr("XRAYCTL_OPENRC_SERVICE", filepath.Join("/etc/init.d", serviceName)),
		RuntimeOwner:         envOr("XRAYCTL_RUNTIME_OWNER", "root"),
		RuntimeUser:          envOr("XRAYCTL_RUNTIME_USER", "xray"),
		RuntimeGroup:         envOr("XRAYCTL_RUNTIME_GROUP", "xrayctl"),
		SystemdOverrideDir:   envOr("XRAYCTL_SYSTEMD_OVERRIDE_DIR", filepath.Join("/etc/systemd/system", systemdUnit+".d")),
		LockFile:             lockFile,
		TmpDir:               envOr("XRAYCTL_TMP_DIR", "/var/tmp"),
		ObfsServerBin:        envOr("XRAYCTL_OBFS_SERVER_BIN", "/usr/local/bin/xrayctl-obfs"),
		ObfsUDPConfig:        envOr("XRAYCTL_OBFS_UDP_CONFIG", filepath.Join(configDir, "obfs-udp.json")),
		BBRConfig:            envOr("XRAYCTL_BBR_CONFIG", "/etc/sysctl.d/99-xrayctl-bbr.conf"),
		SbctlBBRConfig:       envOr("XRAYCTL_SBCTL_BBR_CONFIG", "/etc/sysctl.d/99-sbctl-bbr.conf"),
		CertbotVenv:          certbotVenv,
		CertbotBin:           filepath.Join(certbotVenv, "bin", "certbot"),
		CertbotConfigDir:     envOr("XRAYCTL_CERTBOT_CONFIG_DIR", "/var/lib/xrayctl/letsencrypt"),
		CertbotWorkDir:       envOr("XRAYCTL_CERTBOT_WORK_DIR", "/var/lib/xrayctl/certbot-work"),
		CertbotLogsDir:       envOr("XRAYCTL_CERTBOT_LOGS_DIR", "/var/log/xrayctl/certbot"),
		CertbotSharedLock:    envOr("XRAYCTL_CERTBOT_SHARED_LOCK", defaultCertLock),
		CertbotSharedWaitSec: envIntOr("XRAYCTL_CERTBOT_SHARED_LOCK_WAIT", DefaultCertLockWait),
		CloudflareINI:        envOr("XRAYCTL_CLOUDFLARE_INI", "/etc/xrayctl/cloudflare.ini"),
		CertRenewHook:        envOr("XRAYCTL_CERT_RENEW_HOOK", "/etc/periodic/hourly/xrayctl-certbot-renew"),
		PublicHost:           os.Getenv("XRAYCTL_PUBLIC_HOST"),
		PlatformOverride:     os.Getenv("XRAYCTL_PLATFORM"),
		Testing:              testing,
		BinaryDownloadURL:    envOr("XRAYCTL_BINARY_URL", os.Getenv("XRAYCTL_SCRIPT_URL")),
		AptTimeoutSecs:       envIntOr("XRAYCTL_APT_TIMEOUT", 180),
		AptForceIPv4:         envOr("XRAYCTL_APT_FORCE_IPV4", "auto"),
		CertbotAccount:       os.Getenv("XRAYCTL_CERTBOT_ACCOUNT"),
	}
}

// TrafficSystemdService returns the systemd collector service unit path.
func (p *Paths) TrafficSystemdService() string {
	return filepath.Join(p.SystemdUnitDir, "xrayctl-traffic-collect.service")
}

// TrafficSystemdTimer returns the systemd collector timer unit path.
func (p *Paths) TrafficSystemdTimer() string {
	return filepath.Join(p.SystemdUnitDir, "xrayctl-traffic-collect.timer")
}

// TrafficOpenRCService returns the OpenRC collector service path.
func (p *Paths) TrafficOpenRCService() string {
	return filepath.Join(p.OpenRCInitDir, "xrayctl-traffic-collect")
}

// CertRenewSystemdService returns the certbot renewal service unit path.
func (p *Paths) CertRenewSystemdService() string {
	return filepath.Join(p.SystemdUnitDir, "xrayctl-certbot-renew.service")
}

// CertRenewSystemdTimer returns the certbot renewal timer unit path.
func (p *Paths) CertRenewSystemdTimer() string {
	return filepath.Join(p.SystemdUnitDir, "xrayctl-certbot-renew.timer")
}

// VersionString formats the CLI version string matching baseline format.
func VersionString() string {
	if Commit == "" || Commit == "development" || Commit == "release" {
		return "xrayctl " + Version
	}
	return "xrayctl " + Version + " (commit " + Commit + ")"
}
