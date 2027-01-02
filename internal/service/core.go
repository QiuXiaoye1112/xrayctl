package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nulleaf/flubox/internal/config"
	"github.com/nulleaf/flubox/internal/jsonx"
)

func checkCoreVersion(version string) error {
	if version != "" && strings.TrimPrefix(version, "v") != config.XrayCorePinnedVersion {
		return fmt.Errorf("仅支持 FluBox 改版核心 %s，请省略版本参数。", config.XrayCorePinnedVersion)
	}
	return nil
}

// Never execute a supplied binary until it matches the pinned release digest.
func (m *Manager) prepareCore(dest string) error {
	if src := os.Getenv("FLUBOX_CORE_FILE"); src != "" {
		if err := copyBin(src, dest, 0600); err != nil {
			return err
		}
	} else if err := downloadToFile(config.XrayScopedURL, dest, 240*time.Second); err != nil {
		return fmt.Errorf("下载 FluBox 改版核心失败，可通过 FLUBOX_CORE_FILE 指定本地文件：%w", err)
	}
	if sum, err := fileSHA256(dest); err != nil || sum != config.XrayScopedSHA256 {
		return errors.New("FluBox 改版核心 SHA-256 校验失败。")
	}
	if err := os.Chmod(dest, 0755); err != nil {
		return err
	}
	res, err := m.Platform.Run(dest, "version")
	if err != nil || !strings.Contains(res.Stdout, " flubox-scoped-v1 ") {
		return errors.New("核心缺少 flubox-scoped-v1 标识。")
	}
	return nil
}

func (m *Manager) installFirstCore() error {
	dir := filepath.Dir(m.Paths.XrayBin)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dir, ".core-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	bin := filepath.Join(stage, "xray")
	if err := m.prepareCore(bin); err != nil {
		return err
	}
	return os.Rename(bin, m.Paths.XrayBin)
}

// Fetch only the data files needed by routing, independently of the core.
func (m *Manager) ensureGeoAssets() error {
	if m.hasGeoAssets() {
		return nil
	}
	dir := m.Paths.XrayShareDir
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dir, ".geo-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	for _, a := range []struct{ name, url, sum string }{
		{"geoip.dat", "https://github.com/v2fly/geoip/releases/download/202612300344/geoip.dat", "abfb82e23d03573848fd58c2504813a95ad409abec6e2b234f287a69bae54579"},
		{"geosite.dat", "https://github.com/v2fly/domain-list-community/releases/download/20270102015221/dlc.dat", "4dc8436a89cb498fdf5c263b10b649f0e309febd403d2c9f875c8963b6dbe35e"},
	} {
		dst := filepath.Join(dir, a.name)
		if fi, err := os.Stat(dst); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
			continue
		}
		tmp := filepath.Join(stage, a.name)
		if err := downloadToFile(a.url, tmp, 180*time.Second); err != nil {
			return err
		}
		if sum, err := fileSHA256(tmp); err != nil || sum != a.sum {
			return fmt.Errorf("%s SHA-256 校验失败", a.name)
		}
		if err := os.Chmod(tmp, 0644); err != nil {
			return err
		}
		if err := os.Rename(tmp, dst); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) writeSystemdService() error {
	p := m.Paths
	unit := fmt.Sprintf(`[Unit]
Description=FluBox managed Xray
After=network.target

[Service]
User=%s
Group=%s
Environment="XRAY_LOCATION_ASSET=%s"
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=true
ExecStartPre="%s" run -test -format json -config "%s"
ExecStart="%s" run -config "%s"
Restart=on-failure
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
`, p.RuntimeUser, p.RuntimeGroup, p.XrayShareDir, p.XrayBin, p.ConfigFile, p.XrayBin, p.ConfigFile)
	if err := jsonx.WriteFileAtomic(filepath.Join(p.SystemdUnitDir, p.SystemdUnit), []byte(unit), 0644, -1, -1); err != nil {
		return err
	}
	m.Platform.DaemonReload()
	return nil
}
