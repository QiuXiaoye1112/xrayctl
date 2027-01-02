package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Build-time metadata overridden via -ldflags.
var (
	Version = "2.0.0"
	Commit  = "development"
)

// Core pinned release constants matching the repository baseline.
const (
	XrayCorePinnedVersion = "26.6.27"
	XrayScopedURL         = "https://github.com/nulleaf/flubox/releases/download/xray-scoped-v26.6.27-r3/xray-linux-amd64"
	XrayScopedSHA256      = "07f328b63bbc2e71f8358ac4ab9a65c4d2ac0253778396881bd9a214e8eb3b3b"
	BackupOwnershipMagic  = "flubox-backup-directory-v1"
	DefaultCollectSecs    = 60
	DefaultCertLockWait   = 300
	RepoOwner             = "nulleaf"
	RepoName              = "flubox"
)

// Paths holds all managed filesystem paths, unit names, and runtime ownership
// settings. Values are loaded from the exact FLUBOX_* environment overrides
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
	configDir := envOr("FLUBOX_CONFIG_DIR", "/etc/flubox")
	serviceName := envOr("FLUBOX_SERVICE_NAME", "flubox-xray")
	systemdUnit := serviceName + ".service"
	backupDir := envOr("FLUBOX_BACKUP_DIR", "/var/backups/flubox")
	lockFile := envOr("FLUBOX_LOCK_FILE", "/run/lock/flubox.lock")
	testing := os.Getenv("FLUBOX_TESTING") == "1"

	defaultCertLock := "/run/lock/certbot.lock"
	if testing {
		defaultCertLock = filepath.Join(filepath.Dir(lockFile), "certbot.lock")
	}

	certbotVenv := envOr("FLUBOX_CERTBOT_VENV", "/opt/flubox/certbot")
	trafficFile := envOr("FLUBOX_TRAFFIC_FILE", "/var/lib/flubox/traffic.json")
	trafficLock := envOr("FLUBOX_TRAFFIC_LOCK", lockFile+".traffic")

	return &Paths{
		XrayBin:              envOr("FLUBOX_XRAY_BIN", "/usr/local/lib/flubox/xray"),
		ConfigDir:            configDir,
		ConfigFile:           envOr("FLUBOX_CONFIG_FILE", filepath.Join(configDir, "config.json")),
		MetaFile:             envOr("FLUBOX_META_FILE", filepath.Join(configDir, "flubox.meta.json")),
		CertDir:              envOr("FLUBOX_CERT_DIR", filepath.Join(configDir, "certs")),
		LogDir:               envOr("FLUBOX_LOG_DIR", "/var/log/flubox"),
		XrayShareDir:         envOr("FLUBOX_SHARE_DIR", "/usr/local/lib/flubox"),
		BackupDir:            backupDir,
		BackupOwnershipFile:  filepath.Join(backupDir, ".flubox-owned"),
		TrafficFile:          trafficFile,
		TrafficLock:          trafficLock,
		TrafficCollectSecs:   envIntOr("FLUBOX_TRAFFIC_COLLECT_INTERVAL", DefaultCollectSecs),
		TrafficNow:           os.Getenv("FLUBOX_TRAFFIC_NOW"),
		SystemdUnitDir:       envOr("FLUBOX_SYSTEMD_UNIT_DIR", "/etc/systemd/system"),
		OpenRCInitDir:        envOr("FLUBOX_OPENRC_INIT_DIR", "/etc/init.d"),
		QuickCommand:         envOr("FLUBOX_COMMAND_PATH", "/usr/local/sbin/flubox"),
		QuickSymlink:         envOr("FLUBOX_SYMLINK_PATH", "/usr/local/bin/flubox"),
		ServiceName:          serviceName,
		SystemdUnit:          systemdUnit,
		OpenRCService:        envOr("FLUBOX_OPENRC_SERVICE", filepath.Join("/etc/init.d", serviceName)),
		RuntimeOwner:         envOr("FLUBOX_RUNTIME_OWNER", "root"),
		RuntimeUser:          envOr("FLUBOX_RUNTIME_USER", "flubox"),
		RuntimeGroup:         envOr("FLUBOX_RUNTIME_GROUP", "flubox"),
		SystemdOverrideDir:   envOr("FLUBOX_SYSTEMD_OVERRIDE_DIR", filepath.Join("/etc/systemd/system", systemdUnit+".d")),
		LockFile:             lockFile,
		TmpDir:               envOr("FLUBOX_TMP_DIR", "/var/tmp"),
		ObfsServerBin:        envOr("FLUBOX_OBFS_SERVER_BIN", "/usr/local/bin/flubox-obfs"),
		ObfsUDPConfig:        envOr("FLUBOX_OBFS_UDP_CONFIG", filepath.Join(configDir, "obfs-udp.json")),
		BBRConfig:            envOr("FLUBOX_BBR_CONFIG", "/etc/sysctl.d/99-flubox-bbr.conf"),
		SbctlBBRConfig:       envOr("FLUBOX_SBCTL_BBR_CONFIG", "/etc/sysctl.d/99-sbctl-bbr.conf"),
		CertbotVenv:          certbotVenv,
		CertbotBin:           filepath.Join(certbotVenv, "bin", "certbot"),
		CertbotConfigDir:     envOr("FLUBOX_CERTBOT_CONFIG_DIR", "/var/lib/flubox/letsencrypt"),
		CertbotWorkDir:       envOr("FLUBOX_CERTBOT_WORK_DIR", "/var/lib/flubox/certbot-work"),
		CertbotLogsDir:       envOr("FLUBOX_CERTBOT_LOGS_DIR", "/var/log/flubox/certbot"),
		CertbotSharedLock:    envOr("FLUBOX_CERTBOT_SHARED_LOCK", defaultCertLock),
		CertbotSharedWaitSec: envIntOr("FLUBOX_CERTBOT_SHARED_LOCK_WAIT", DefaultCertLockWait),
		CloudflareINI:        envOr("FLUBOX_CLOUDFLARE_INI", "/etc/flubox/cloudflare.ini"),
		CertRenewHook:        envOr("FLUBOX_CERT_RENEW_HOOK", "/etc/periodic/hourly/flubox-certbot-renew"),
		PublicHost:           os.Getenv("FLUBOX_PUBLIC_HOST"),
		PlatformOverride:     os.Getenv("FLUBOX_PLATFORM"),
		Testing:              testing,
		BinaryDownloadURL:    envOr("FLUBOX_BINARY_URL", os.Getenv("FLUBOX_SCRIPT_URL")),
		AptTimeoutSecs:       envIntOr("FLUBOX_APT_TIMEOUT", 180),
		AptForceIPv4:         envOr("FLUBOX_APT_FORCE_IPV4", "auto"),
		CertbotAccount:       os.Getenv("FLUBOX_CERTBOT_ACCOUNT"),
	}
}

// TrafficSystemdService returns the systemd collector service unit path.
func (p *Paths) TrafficSystemdService() string {
	return filepath.Join(p.SystemdUnitDir, "flubox-traffic-collect.service")
}

// TrafficSystemdTimer returns the systemd collector timer unit path.
func (p *Paths) TrafficSystemdTimer() string {
	return filepath.Join(p.SystemdUnitDir, "flubox-traffic-collect.timer")
}

// TrafficOpenRCService returns the OpenRC collector service path.
func (p *Paths) TrafficOpenRCService() string {
	return filepath.Join(p.OpenRCInitDir, "flubox-traffic-collect")
}

// CertRenewSystemdService returns the certbot renewal service unit path.
func (p *Paths) CertRenewSystemdService() string {
	return filepath.Join(p.SystemdUnitDir, "flubox-certbot-renew.service")
}

// CertRenewSystemdTimer returns the certbot renewal timer unit path.
func (p *Paths) CertRenewSystemdTimer() string {
	return filepath.Join(p.SystemdUnitDir, "flubox-certbot-renew.timer")
}

// VersionString formats the CLI version string matching baseline format.
func VersionString() string {
	if Commit == "" || Commit == "development" || Commit == "release" {
		return "flubox " + Version
	}
	return "flubox " + Version + " (commit " + Commit + ")"
}
