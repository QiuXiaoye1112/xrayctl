package cert

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

// Manager handles TLS certificates, native Go X.509 parsing, Certbot venv,
// Cloudflare credentials, issuance, import, renewal, and TLS inbound updates.
type Manager struct {
	Paths     *config.Paths
	Platform  *platform.Manager
	Store     *state.Store
	Term      *ui.Terminal
	Protocols *protocol.Registry

	RestartService      func(skipDaemonReload bool) error
	IsServiceActive     func() bool
	CollectTraffic      func()
	TrafficManagedCheck func() bool
}

// New creates a certificate Manager.
func New(paths *config.Paths, plat *platform.Manager, store *state.Store, term *ui.Terminal, protoReg *protocol.Registry) *Manager {
	if protoReg == nil {
		protoReg = store.Protocols
	}
	return &Manager{
		Paths:     paths,
		Platform:  plat,
		Store:     store,
		Term:      term,
		Protocols: protoReg,
	}
}

// ParseCertificate reads and parses the leaf X.509 certificate from a PEM file.
func ParseCertificate(certPath string) (*x509.Certificate, error) {
	data, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("无效的 PEM 证书文件：%s", certPath)
	}
	return x509.ParseCertificate(block.Bytes)
}

// ServerNames extracts SAN DNS names, SAN IPs, or CN from a PEM certificate.
func ServerNames(certPath string) ([]string, error) {
	c, err := ParseCertificate(certPath)
	if err != nil {
		return nil, err
	}
	names := sanNames(c)
	if len(names) == 0 && c.Subject.CommonName != "" {
		names = append(names, c.Subject.CommonName)
	}
	return names, nil
}

func sanNames(c *x509.Certificate) []string {
	var names []string
	seen := map[string]bool{}
	add := func(name string) {
		if !seen[name] {
			names = append(names, name)
			seen[name] = true
		}
	}
	for _, dns := range c.DNSNames {
		name := strings.ToLower(dns)
		if validate.Domain(strings.TrimPrefix(name, "*.")) {
			add(name)
		}
	}
	for _, ip := range c.IPAddresses {
		if ip.IsGlobalUnicast() || ip.IsLoopback() {
			add(ip.String())
		}
	}
	return names
}

// ValidatePair verifies certPath and keyPath form a matching X.509 certificate and private key pair.
func ValidatePair(certPath, keyPath string) error {
	if !validate.ReadableFile(certPath) {
		return fmt.Errorf("证书文件不存在或不可读：%s", certPath)
	}
	if !validate.ReadableFile(keyPath) {
		return fmt.Errorf("私钥文件不存在或不可读：%s", keyPath)
	}
	if _, err := tls.LoadX509KeyPair(certPath, keyPath); err != nil {
		return fmt.Errorf("证书和私钥不匹配或格式无效：%w", err)
	}
	return nil
}

// IdentifierForSubject derives the stable managed identifier for a domain or IP.
func IdentifierForSubject(subject string) string {
	if !validate.IPLiteral(subject) {
		return subject
	}
	sum := sha256.Sum256([]byte(subject))
	h := hex.EncodeToString(sum[:])[:8]
	if strings.Contains(subject, ":") {
		return "ip6-" + h
	}
	return "ip4-" + h
}

// IsCertbotVenv reports whether the isolated xrayctl Certbot venv looks intact.
func (m *Manager) IsCertbotVenv() bool {
	for _, rel := range []string{"bin/python", "bin/certbot", "bin/pip"} {
		p := filepath.Join(m.Paths.CertbotVenv, rel)
		if fi, err := os.Stat(p); err != nil || (fi.Mode()&0o111) == 0 {
			return false
		}
	}
	return true
}

// EnsureCertbotEnvironment provisions the isolated Certbot venv and registers ownership.
func (m *Manager) EnsureCertbotEnvironment() error {
	if m.IsCertbotVenv() {
		return nil
	}
	switch m.Platform.PkgManager() {
	case "apt":
		if err := m.Platform.InstallPackages("python3", "python3-venv", "python3-pip"); err != nil {
			return err
		}
	case "apk":
		if err := m.Platform.InstallPackages("python3", "py3-pip", "py3-virtualenv"); err != nil {
			return err
		}
	default:
		if err := m.Platform.InstallPackages("python3"); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(m.Paths.CertbotVenv), 0o755); err != nil {
		return err
	}
	if _, err := m.Platform.Run("python3", "-m", "venv", m.Paths.CertbotVenv); err != nil {
		return fmt.Errorf("无法创建 Certbot 虚拟环境：%w", err)
	}
	pipBin := filepath.Join(m.Paths.CertbotVenv, "bin", "pip")
	if _, err := m.Platform.Run(pipBin, "install", "--upgrade", "certbot"); err != nil {
		return fmt.Errorf("Certbot 安装失败：%w", err)
	}
	_ = m.Store.MetaResourceRegister("certbotVenv", m.Paths.CertbotVenv)
	_ = m.Store.MetaResourceRegister("certbotConfigDir", m.Paths.CertbotConfigDir)
	_ = m.Store.MetaResourceRegister("certbotWorkDir", m.Paths.CertbotWorkDir)
	_ = m.Store.MetaResourceRegister("certbotLogsDir", m.Paths.CertbotLogsDir)
	return nil
}

// EnsureCertbotPlugin installs a Certbot plugin inside the isolated venv.
func (m *Manager) EnsureCertbotPlugin(plugin string) error {
	if err := m.EnsureCertbotEnvironment(); err != nil {
		return err
	}
	pipBin := filepath.Join(m.Paths.CertbotVenv, "bin", "pip")
	if _, err := m.Platform.Run(pipBin, "show", plugin); err == nil {
		return nil
	}
	m.Term.Info("正在安装/修复 Certbot 插件：" + plugin + "。")
	_, err := m.Platform.Run(pipBin, "install", "--upgrade", plugin)
	return err
}

func (m *Manager) runCertbot(args ...string) error {
	lock, err := platform.AcquireLock(m.Paths.CertbotSharedLock, m.Paths.CertbotSharedWaitSec, 1_000_000_000)
	if err != nil {
		return err
	}
	defer lock.Release()
	_ = os.MkdirAll(m.Paths.CertbotConfigDir, 0o700)
	_ = os.MkdirAll(m.Paths.CertbotWorkDir, 0o700)
	_ = os.MkdirAll(m.Paths.CertbotLogsDir, 0o700)
	full := append([]string{
		"--config-dir", m.Paths.CertbotConfigDir,
		"--work-dir", m.Paths.CertbotWorkDir,
		"--logs-dir", m.Paths.CertbotLogsDir,
	}, args...)
	res, err := m.Platform.Run(m.Paths.CertbotBin, full...)
	if err != nil {
		if res.Stdout != "" {
			_, _ = fmt.Fprint(m.Term.Out, res.Stdout)
		}
		if res.Stderr != "" {
			_, _ = fmt.Fprint(m.Term.Err, res.Stderr)
		}
		return err
	}
	return nil
}

// DeleteCertbotCert removes a managed Certbot certificate lineage non-interactively.
func (m *Manager) DeleteCertbotCert(certName string) error {
	return m.runCertbot("delete", "--cert-name", certName, "--non-interactive")
}

// --- Cloudflare credentials ---

// LoadCloudflareCredentials reports whether valid Cloudflare credentials exist on disk.
func (m *Manager) LoadCloudflareCredentials() bool {
	data, err := os.ReadFile(m.Paths.CloudflareINI)
	if err != nil {
		return false
	}
	var hasEmail, hasKey bool
	for _, line := range strings.Split(string(data), "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "dns_cloudflare_email") && strings.Contains(trim, "=") {
			val := strings.TrimSpace(strings.SplitN(trim, "=", 2)[1])
			hasEmail = val != ""
		}
		if strings.HasPrefix(trim, "dns_cloudflare_api_key") && strings.Contains(trim, "=") {
			val := strings.TrimSpace(strings.SplitN(trim, "=", 2)[1])
			hasKey = val != ""
		}
	}
	return hasEmail && hasKey
}

// CloudflareEmail extracts the configured Cloudflare email address.
func (m *Manager) CloudflareEmail() string {
	data, err := os.ReadFile(m.Paths.CloudflareINI)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "dns_cloudflare_email") && strings.Contains(trim, "=") {
			return strings.TrimSpace(strings.SplitN(trim, "=", 2)[1])
		}
	}
	return ""
}

// CloudflareDependentCerts lists managed certificate IDs using dns-cloudflare.
func (m *Manager) CloudflareDependentCerts() []string {
	var out []string
	for _, id := range m.Store.MetaCertList() {
		if m.Store.MetaCertGetField(id, "validation") == "dns-cloudflare" {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// SaveCloudflareCredentials prompts and writes cloudflare.ini atomically with mode 0600.
func (m *Manager) SaveCloudflareCredentials() error {
	email, err := m.Term.Field("email").PromptValidated("Cloudflare 邮箱", "", validate.EmailAddress, "邮箱格式无效，请重新输入。")
	if err != nil {
		return err
	}
	var key string
	for {
		key, err = m.Term.Field("key").PromptHiddenSecret("Cloudflare Global API Key")
		if err != nil {
			return err
		}
		if key != "" {
			break
		}
		m.Term.Warn("API Key 不能为空。")
	}
	content := fmt.Sprintf("dns_cloudflare_email = %s\ndns_cloudflare_api_key = %s\n", email, key)
	if err := jsonx.WriteFileAtomic(m.Paths.CloudflareINI, []byte(content), 0o600, -1, -1); err != nil {
		return fmt.Errorf("无法保存 Cloudflare 凭据：%w", err)
	}
	if err := m.Store.MetaResourceRegister("cloudflareCredentials", m.Paths.CloudflareINI); err != nil {
		return err
	}
	m.Term.Info("Cloudflare 凭据已保存至 " + m.Paths.CloudflareINI)
	return nil
}

// DeleteCloudflareCredentials removes cloudflare.ini after checking dependent certificates.
func (m *Manager) DeleteCloudflareCredentials() error {
	if !m.LoadCloudflareCredentials() {
		m.Term.Info("当前未配置 Cloudflare 凭据。")
		return nil
	}
	deps := m.CloudflareDependentCerts()
	if len(deps) > 0 {
		m.Term.Warn("当前 Cloudflare 凭据仍被证书使用", strings.Join(deps, "\n"), "删除后，这些证书将无法自动续期。")
	}
	ok, err := m.Term.Confirm("仍然删除 Cloudflare 凭据？", true)
	if err != nil {
		return err
	}
	if !ok {
		m.Term.Info("已取消。")
		return nil
	}
	_ = os.Remove(m.Paths.CloudflareINI)
	_ = m.Store.MetaResourceRemove("cloudflareCredentials")
	m.Term.Info("Cloudflare 凭据已删除。下次自动续期将阻塞。")
	return nil
}

// --- Transactional file replacement ---

type pairSnapshot struct {
	hadCert  bool
	hadKey   bool
	certData []byte
	keyData  []byte
}

func snapshotPair(certTarget, keyTarget string) pairSnapshot {
	var snap pairSnapshot
	if d, err := os.ReadFile(certTarget); err == nil {
		snap.hadCert = true
		snap.certData = d
	}
	if d, err := os.ReadFile(keyTarget); err == nil {
		snap.hadKey = true
		snap.keyData = d
	}
	return snap
}

func (m *Manager) runtimeOwnership() (uid, gid int) {
	uid, gid = -1, -1
	if u, err := user.Lookup(m.Paths.RuntimeOwner); err == nil {
		if n, err := strconv.Atoi(u.Uid); err == nil {
			uid = n
		}
	}
	if g, err := user.LookupGroup(m.Paths.RuntimeGroup); err == nil {
		if n, err := strconv.Atoi(g.Gid); err == nil {
			gid = n
		}
	}
	return uid, gid
}

func (m *Manager) restorePair(snap pairSnapshot, certTarget, keyTarget string) {
	uid, gid := m.runtimeOwnership()
	if snap.hadCert {
		_ = jsonx.WriteFileAtomic(certTarget, snap.certData, 0o644, uid, gid)
	} else {
		_ = os.Remove(certTarget)
	}
	if snap.hadKey {
		_ = jsonx.WriteFileAtomic(keyTarget, snap.keyData, 0o640, uid, gid)
	} else {
		_ = os.Remove(keyTarget)
	}
}

func (m *Manager) replacePair(srcCert, srcKey, dstCert, dstKey string) (changed bool, err error) {
	if err := ValidatePair(srcCert, srcKey); err != nil {
		return false, err
	}
	newCert, err := os.ReadFile(srcCert)
	if err != nil {
		return false, err
	}
	newKey, err := os.ReadFile(srcKey)
	if err != nil {
		return false, err
	}
	uid, gid := m.runtimeOwnership()
	certDir := filepath.Dir(dstCert)
	if err := os.MkdirAll(filepath.Dir(certDir), 0o755); err != nil {
		return false, err
	}
	if err := os.MkdirAll(certDir, 0o750); err != nil {
		return false, err
	}
	_ = os.Chmod(certDir, 0o750)
	_ = os.Chown(certDir, uid, gid)
	oldCert, _ := os.ReadFile(dstCert)
	oldKey, _ := os.ReadFile(dstKey)
	if string(oldCert) == string(newCert) && string(oldKey) == string(newKey) {
		_ = os.Chmod(dstCert, 0o644)
		_ = os.Chown(dstCert, uid, gid)
		_ = os.Chmod(dstKey, 0o640)
		_ = os.Chown(dstKey, uid, gid)
		return false, nil
	}
	if err := jsonx.WriteFileAtomic(dstCert, newCert, 0o644, uid, gid); err != nil {
		return false, err
	}
	if err := jsonx.WriteFileAtomic(dstKey, newKey, 0o640, uid, gid); err != nil {
		return false, err
	}
	return true, nil
}

// --- Public operations ---

// DetectPort80Owner identifies the process holding TCP port 80.
func (m *Manager) DetectPort80Owner() string {
	for _, sock := range m.Platform.ListListeningSockets() {
		if sock.Proto != "tcp" || sock.Port != 80 {
			continue
		}
		d := strings.ToLower(sock.Details)
		switch {
		case strings.Contains(d, "xray"):
			return "xray"
		case strings.Contains(d, "nginx"):
			return "nginx"
		case strings.Contains(d, "httpd") || strings.Contains(d, "apache2"):
			return "apache"
		default:
			return "other"
		}
	}
	return "free"
}

// UpdateTLSInboundCertificate updates an inbound's TLS cert/key/SNI using Protocol.TLSALPN.
func (m *Manager) UpdateTLSInboundCertificate(tag, certPath, keyPath, sni string) error {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return fmt.Errorf("入站不存在：%s", tag)
	}
	if jsonx.String(jsonx.Map(inb, "streamSettings"), "security") != "tls" {
		return errors.New("只有使用 TLS 的入站可以更换证书。")
	}
	if err := ValidatePair(certPath, keyPath); err != nil {
		return err
	}
	protoID := jsonx.String(inb, "protocol")
	method := protocol.StreamNetwork(inb)
	alpnStr := m.Protocols.TLSALPN(protoID, method)
	alpnAny := make([]any, len(alpnStr))
	for i, a := range alpnStr {
		alpnAny[i] = a
	}

	cand := jsonx.Clone(cfg)
	_, cinb := jsonx.FindInbound(cand, tag)
	ss := jsonx.EnsureMap(cinb, "streamSettings")
	ss["tlsSettings"] = map[string]any{
		"serverName":   sni,
		"alpn":         alpnAny,
		"minVersion":   "1.2",
		"certificates": []any{map[string]any{"certificateFile": certPath, "keyFile": keyPath}},
	}
	cand, err = m.Store.PrepareCandidateWithUserStats(cand)
	if err != nil {
		return err
	}
	err = m.Store.CommitInboundSet(cand, tag, sni, nil)
	if err != nil {
		return err
	}
	m.Term.Info(tag + " 证书已更新：" + filepath.Base(certPath) + " · SNI：" + sni)
	return nil
}

// Import imports an existing certificate/key pair transactionally.
func (m *Manager) Import(id, certPath, keyPath string) error {
	var err error
	if id == "" {
		id, err = m.Term.PromptValidated("证书标识/域名", "", validate.CertIdentifier, "证书标识只能包含字母、数字、点和横线。")
		if err != nil {
			return err
		}
	}
	if !validate.CertIdentifier(id) {
		return errors.New("证书标识无效。")
	}
	promptCert := certPath == ""
	promptKey := keyPath == ""
	if promptCert || promptKey {
		for {
			if promptCert {
				certPath, err = m.Term.Field("cert-file").PromptValidated("证书文件路径", "", validate.ReadableFile, "证书文件不存在或不可读，请重新输入。")
				if err != nil {
					return err
				}
			}
			if promptKey {
				keyPath, err = m.Term.Field("key-file").PromptValidated("私钥文件路径", "", validate.ReadableFile, "私钥文件不存在或不可读，请重新输入。")
				if err != nil {
					return err
				}
			}
			if err := ValidatePair(certPath, keyPath); err == nil {
				break
			}
			m.Term.Warn("证书和私钥不匹配或格式无效，请重新输入。")
		}
	}
	if err := m.Store.EnsureMeta(); err != nil {
		return err
	}
	dstCert := filepath.Join(m.Paths.CertDir, id+".crt")
	dstKey := filepath.Join(m.Paths.CertDir, id+".key")
	snap := snapshotPair(dstCert, dstKey)
	changed, err := m.replacePair(certPath, keyPath, dstCert, dstKey)
	if err != nil {
		m.restorePair(snap, dstCert, dstKey)
		return fmt.Errorf("证书替换失败，导入未完成：%w", err)
	}
	if err := m.Store.MetaCertSet(id, id, id, "imported", "dns-manual", false); err != nil {
		m.restorePair(snap, dstCert, dstKey)
		return fmt.Errorf("证书 metadata 写入失败，证书文件已回滚：%w", err)
	}
	if changed && m.IsServiceActive != nil && m.IsServiceActive() && m.RestartService != nil {
		if err := m.RestartService(false); err != nil {
			m.restorePair(snap, dstCert, dstKey)
			_ = m.RestartService(false)
			return err
		}
	}
	m.Term.Info("证书已导入：" + dstCert)
	return nil
}

// Issue interactively issues a Let's Encrypt certificate and registers auto-renewal.
func (m *Manager) Issue(domain, email string) error {
	interactive := m.Term.IsTTY || domain == "" || email == ""
	var err error
	if domain == "" {
		m.Term.WizardStep(1, 3, "指定证书域名或公网 IP")
		def, _ := platform.DetectPublicIP()
		domain, err = m.Term.PromptValidated("证书域名/IP", def, validate.DomainOrIP, "域名/IP 无效，请重新输入。")
		if err != nil {
			return err
		}
	}
	mode := "domain"
	if validate.IPLiteral(domain) {
		mode = "ip"
	} else if !validate.Domain(domain) {
		return errors.New("证书域名/IP 无效。")
	}
	identifier := IdentifierForSubject(domain)
	certName := identifier

	m.Term.WizardStep(2, 3, "选择所有权验证方式")
	if mode == "ip" {
		m.Term.Info("公网 IP 证书使用 HTTP 验证，需要开放 TCP 80 端口。")
	}
	verify := "http"
	webroot := ""
	for {
		verify = "http"
		if mode == "domain" {
			ch, err := m.Term.Select("verify", "选择验证方式", []string{"cloudflare", "http", "manual", "webroot"},
				"Cloudflare DNS 自动验证",
				"HTTP 自动验证（Standalone / nginx）",
				"DNS 手动验证（无法自动续期）",
				"HTTP Webroot（使用现有网站，自动续期）")
			if err != nil {
				return err
			}
			switch ch {
			case 1:
				verify = "dns-cloudflare"
			case 2:
				verify = "http"
			case 3:
				verify = "dns-manual"
			case 4:
				verify = "http-webroot"
			}
		} else {
			ch, err := m.Term.Select("verify", "选择验证方式", []string{"http", "webroot"},
				"HTTP Standalone（需要 Certbot 监听 80 端口）",
				"HTTP Webroot（使用现有网站，自动续期）")
			if err != nil {
				if m.Term.Batch == nil && !m.Term.IsTTY && domain != "" && email != "" {
					ch = 1
				} else {
					return err
				}
			}
			if ch == 2 {
				verify = "http-webroot"
			} else {
				verify = "http"
			}
		}
		if verify == "http" && interactive {
			owner := m.DetectPort80Owner()
			if mode == "domain" && owner != "nginx" && owner != "xray" && owner != "free" {
				m.Term.Warn("HTTP 自动验证无法使用 80 端口，请选择 HTTP Webroot 或 DNS 验证。")
				continue
			}
			if mode == "ip" && owner != "free" && owner != "xray" {
				m.Term.Warn("HTTP Standalone 无法使用 80 端口。若现有 HTTP 服务可提供验证文件，请选择 HTTP Webroot。")
				continue
			}
		}
		break
	}
	if verify == "http-webroot" {
		m.Term.Info(fmt.Sprintf("现有 HTTP 服务需通过公网 80 端口为 %s 提供 /.well-known/acme-challenge/ 下的文件。", domain))
		for {
			webroot, err = m.Term.Field("webroot").PromptValue("网站根目录（绝对路径）", "")
			if err != nil {
				return err
			}
			if fi, serr := os.Stat(webroot); serr == nil && strings.HasPrefix(webroot, "/") && fi.IsDir() {
				break
			}
			m.Term.Warn("请输入已存在的网站根目录的绝对路径。")
		}
	}
	if email == "" {
		m.Term.WizardStep(3, 3, "填写 Let's Encrypt 联系邮箱")
		email, err = m.Term.PromptValidated("Let's Encrypt 联系邮箱", "", validate.EmailAddress, "邮箱格式无效，请重新输入。")
		if err != nil {
			return err
		}
	}
	if !validate.EmailAddress(email) {
		return errors.New("邮箱格式无效。")
	}

	dstCert := filepath.Join(m.Paths.CertDir, identifier+".crt")
	dstKey := filepath.Join(m.Paths.CertDir, identifier+".key")
	force := false
	if _, e1 := os.Stat(dstCert); e1 == nil {
		if _, e2 := os.Stat(dstKey); e2 == nil {
			ok, err := m.Term.Confirm(fmt.Sprintf("证书 %s 已存在，是否强制重新签发？", identifier), true)
			if err != nil {
				return err
			}
			if !ok {
				m.Term.Info("已取消。")
				return nil
			}
			force = true
		}
	}
	if verify == "dns-cloudflare" && !m.LoadCloudflareCredentials() {
		m.Term.Info("首次使用 Cloudflare DNS 自动验证，请配置 Cloudflare 邮箱和 Global API Key。")
		if err := m.SaveCloudflareCredentials(); err != nil {
			return err
		}
	}
	if err := m.Term.CheckAnswers(); err != nil {
		return err
	}
	m.Term.Info("正在签发证书中...")
	if err := m.EnsureCertbotEnvironment(); err != nil {
		return err
	}

	validation := verify
	autoRenew := true
	var args []string
	var stoppedXray bool
	switch mode + ":" + verify {
	case "domain:dns-cloudflare", "ip:dns-cloudflare":
		if err := m.EnsureCertbotPlugin("certbot-dns-cloudflare"); err != nil {
			return err
		}
		args = []string{"certonly", "--dns-cloudflare", "--dns-cloudflare-credentials", m.Paths.CloudflareINI,
			"--non-interactive", "--agree-tos", "--cert-name", certName, "-m", email, "-d", domain}
	case "domain:http-webroot":
		args = []string{"certonly", "--webroot", "--webroot-path", webroot, "--non-interactive", "--agree-tos",
			"--preferred-challenges", "http", "--cert-name", certName, "-m", email, "-d", domain}
	case "ip:http-webroot":
		args = []string{"certonly", "--webroot", "--webroot-path", webroot, "--non-interactive", "--agree-tos",
			"--preferred-challenges", "http", "--cert-name", certName, "-m", email, "--preferred-profile", "shortlived", "--ip-address", domain}
	case "domain:dns-manual":
		autoRenew = false
		m.Term.Info("Certbot 将提示添加 TXT 记录，请在 DNS 面板添加后回车继续。")
		args = []string{"certonly", "--manual", "--agree-tos", "-m", email, "--preferred-challenges", "dns", "--cert-name", certName, "-d", domain}
	case "domain:http":
		owner := m.DetectPort80Owner()
		switch owner {
		case "nginx":
			validation = "http-nginx"
			if err := m.EnsureCertbotPlugin("certbot-nginx"); err != nil {
				return err
			}
			args = []string{"certonly", "--nginx", "--non-interactive", "--agree-tos", "--cert-name", certName, "-m", email, "-d", domain}
		case "xray":
			validation = "http-standalone"
			if m.IsServiceActive != nil && m.IsServiceActive() {
				if m.TrafficManagedCheck != nil && m.TrafficManagedCheck() && m.CollectTraffic != nil {
					m.CollectTraffic()
				}
				_ = m.Platform.ServiceStop("")
				stoppedXray = true
			}
			args = []string{"certonly", "--standalone", "--non-interactive", "--agree-tos", "--preferred-challenges", "http", "--cert-name", certName, "-m", email, "-d", domain}
		case "free":
			validation = "http-standalone"
			args = []string{"certonly", "--standalone", "--non-interactive", "--agree-tos", "--preferred-challenges", "http", "--cert-name", certName, "-m", email, "-d", domain}
		default:
			return errors.New("HTTP 自动验证无法使用 80 端口，请选择 HTTP Webroot 或 DNS 验证。")
		}
	case "ip:http":
		validation = "http-standalone"
		owner := m.DetectPort80Owner()
		if owner == "xray" && m.IsServiceActive != nil && m.IsServiceActive() {
			if m.TrafficManagedCheck != nil && m.TrafficManagedCheck() && m.CollectTraffic != nil {
				m.CollectTraffic()
			}
			_ = m.Platform.ServiceStop("")
			stoppedXray = true
		} else if owner != "free" && owner != "xray" {
			return errors.New("HTTP Standalone 无法使用 80 端口。若现有 HTTP 服务可提供验证文件，请选择 HTTP Webroot。")
		}
		args = []string{"certonly", "--standalone", "--non-interactive", "--agree-tos", "--preferred-challenges", "http", "--cert-name", certName, "-m", email, "--preferred-profile", "shortlived", "--ip-address", domain}
	}
	if force {
		args = append(args, "--force-renewal")
	}
	issueErr := m.runCertbot(args...)
	if stoppedXray {
		_ = m.Platform.ServiceStart("")
	}
	if issueErr != nil {
		return fmt.Errorf("证书签发失败，请查看上方 Certbot 输出的具体原因：%w", issueErr)
	}

	snap := snapshotPair(dstCert, dstKey)
	liveDir := filepath.Join(m.Paths.CertbotConfigDir, "live", certName)
	changed, err := m.replacePair(filepath.Join(liveDir, "fullchain.pem"), filepath.Join(liveDir, "privkey.pem"), dstCert, dstKey)
	if err != nil {
		m.restorePair(snap, dstCert, dstKey)
		return fmt.Errorf("证书已经由 Let's Encrypt 签发，但无法同步到 Xray 证书目录：%w", err)
	}
	if autoRenew {
		if err := m.SetupRenewalTimer(); err != nil {
			m.restorePair(snap, dstCert, dstKey)
			return fmt.Errorf("证书续期任务设置失败，已回滚托管证书文件：%w", err)
		}
	}
	if err := m.Store.MetaCertSet(identifier, domain, certName, "letsencrypt", validation, autoRenew); err != nil {
		m.restorePair(snap, dstCert, dstKey)
		return fmt.Errorf("证书 metadata 写入失败，证书文件已回滚：%w", err)
	}
	if changed && m.IsServiceActive != nil && m.IsServiceActive() && m.RestartService != nil {
		if err := m.RestartService(false); err != nil {
			m.restorePair(snap, dstCert, dstKey)
			_ = m.RestartService(false)
			return err
		}
	}
	m.Term.Info("证书已签发并托管：" + identifier)
	return nil
}

// SyncRenewalTimer upgrades existing schedules and repairs missing ones on update.
func (m *Manager) SyncRenewalTimer() error {
	if len(m.Store.MetaCertAutoRenewList()) == 0 {
		return nil
	}
	if err := m.SetupRenewalTimer(); err != nil {
		return fmt.Errorf("同步证书自动续期任务失败：%w", err)
	}
	return nil
}

// SetupRenewalTimer schedules four local-time checks per day.
func (m *Manager) SetupRenewalTimer() error {
	switch m.Platform.DetectInitSystem() {
	case platform.InitSystemd:
		svcPath := m.Paths.CertRenewSystemdService()
		timerPath := m.Paths.CertRenewSystemdTimer()
		svc := fmt.Sprintf("[Unit]\nDescription=Renew xrayctl Let's Encrypt certificates\n\n[Service]\nType=oneshot\nExecStart=%s cert renew-auto\n", m.Paths.QuickCommand)
		const timer = "[Unit]\nDescription=Check xrayctl certificates every six hours\n\n[Timer]\nOnCalendar=*-*-* 00,06,12,18:00:00\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n"
		if err := jsonx.WriteFileAtomic(svcPath, []byte(svc), 0o644, -1, -1); err != nil {
			return err
		}
		if err := jsonx.WriteFileAtomic(timerPath, []byte(timer), 0o644, -1, -1); err != nil {
			return err
		}
		unit := filepath.Base(timerPath)
		if _, err := m.Platform.Run("systemctl", "daemon-reload"); err != nil {
			return fmt.Errorf("重新加载证书续期任务失败：%w", err)
		}
		if err := m.Platform.ServiceEnable(unit); err != nil {
			return fmt.Errorf("启用 %s 失败：%w", unit, err)
		}
		if err := m.Platform.ServiceRestart(unit, true); err != nil {
			return fmt.Errorf("启动 %s 失败：%w", unit, err)
		}
		if err := m.Store.MetaResourceRegister("renewService", svcPath); err != nil {
			return err
		}
		return m.Store.MetaResourceRegister("renewTimer", timerPath)
	case platform.InitOpenRC:
		return m.setupRenewalHook()
	default:
		return errors.New("无法配置证书自动续期，未检测到 systemd 或 OpenRC")
	}
}

func (m *Manager) setupRenewalHook() error {
	if _, err := m.Platform.Run("rc-service", "crond", "status"); err != nil {
		return fmt.Errorf("无法确认 crond 正在运行，请检查证书自动续期所需的定时服务：%w", err)
	}
	hook := m.Paths.CertRenewHook
	script := fmt.Sprintf("#!/bin/sh\ncase $(date +%%H) in\n  00|06|12|18) exec %s cert renew-auto ;;\nesac\n", m.Paths.QuickCommand)
	if err := jsonx.WriteFileAtomic(hook, []byte(script), 0o755, -1, -1); err != nil {
		return err
	}
	// Only remove the previous daily hook if it is the script we generated.
	if filepath.Base(filepath.Dir(hook)) == "hourly" {
		old := filepath.Join(filepath.Dir(filepath.Dir(hook)), "daily", filepath.Base(hook))
		data, err := os.ReadFile(old)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if string(data) == "#!/bin/sh\nexec "+m.Paths.QuickCommand+" cert renew-auto\n" {
			if err := os.Remove(old); err != nil {
				return err
			}
		}
	}
	return m.Store.MetaResourceRegister("renewHook", hook)
}

// RenewOne renews a single managed certificate and restarts Xray only if the copied pair changed.
func (m *Manager) RenewOne(id string) (status string, err error) {
	if !m.Store.MetaCertExists(id) {
		return "failed", fmt.Errorf("证书不在托管列表：%s", id)
	}
	certName := m.Store.MetaCertGetField(id, "certName")
	if certName == "" {
		return "failed", errors.New("missing certName")
	}
	validation := m.Store.MetaCertGetField(id, "validation")
	switch validation {
	case "dns-cloudflare":
		if !m.LoadCloudflareCredentials() {
			m.Term.Warn(id + ": Cloudflare 凭据缺失，续期阻塞。")
			return "blocked", nil
		}
		if err := m.EnsureCertbotPlugin("certbot-dns-cloudflare"); err != nil {
			return "failed", err
		}
	case "http-nginx", "nginx":
		if err := m.EnsureCertbotPlugin("certbot-nginx"); err != nil {
			return "failed", err
		}
	case "http-standalone":
		owner := m.DetectPort80Owner()
		if owner != "free" && owner != "xray" {
			m.Term.Warn(fmt.Sprintf("%s: 80 端口被 %s 占用，续期阻塞。", id, owner))
			return "blocked", nil
		}
	case "dns-manual":
		m.Term.Warn(id + ": 手动 DNS 无法自动续期。")
		return "blocked", nil
	}
	args := []string{"renew", "--cert-name", certName, "--quiet"}
	if validation == "http-standalone" && m.DetectPort80Owner() == "xray" {
		args = append(args, "--pre-hook", m.Platform.ServiceHookCommand("stop"), "--post-hook", m.Platform.ServiceHookCommand("start"))
	}
	liveCert := filepath.Join(m.Paths.CertbotConfigDir, "live", certName, "fullchain.pem")
	liveKey := filepath.Join(m.Paths.CertbotConfigDir, "live", certName, "privkey.pem")
	beforeSerial := certSerial(liveCert)
	if err := m.runCertbot(args...); err != nil {
		return "failed", fmt.Errorf("证书续期失败：%s：%w", id, err)
	}
	afterSerial := certSerial(liveCert)
	dstCert := filepath.Join(m.Paths.CertDir, id+".crt")
	dstKey := filepath.Join(m.Paths.CertDir, id+".key")
	snap := snapshotPair(dstCert, dstKey)
	changed, err := m.replacePair(liveCert, liveKey, dstCert, dstKey)
	if err != nil {
		m.restorePair(snap, dstCert, dstKey)
		return "failed", err
	}
	if changed && m.IsServiceActive != nil && m.IsServiceActive() && m.RestartService != nil {
		if err := m.RestartService(false); err != nil {
			m.restorePair(snap, dstCert, dstKey)
			_ = m.RestartService(false)
			return "failed", err
		}
	}
	if beforeSerial != "" && afterSerial != "" && beforeSerial != afterSerial {
		return "renewed", nil
	}
	return "unchanged", nil
}

func certSerial(path string) string {
	c, err := ParseCertificate(path)
	if err != nil {
		return ""
	}
	return c.SerialNumber.String()
}

// RenewAll runs renewal checks for every auto-renew certificate.
func (m *Manager) RenewAll() error {
	ids := m.Store.MetaCertAutoRenewList()
	sort.Strings(ids)
	var renewed, unchanged, blocked, failed int
	var blockedList []string
	for _, id := range ids {
		st, err := m.RenewOne(id)
		if err != nil {
			st = "failed"
		}
		switch st {
		case "renewed":
			renewed++
		case "unchanged":
			unchanged++
		case "blocked":
			blocked++
			blockedList = append(blockedList, id)
		default:
			failed++
		}
	}
	if renewed+unchanged+blocked+failed == 0 {
		m.Term.Info("没有需要续期的证书。")
		return nil
	}
	m.Term.Section("续期检查完成")
	if renewed > 0 {
		m.Term.KV("已续期", strconv.Itoa(renewed), 10)
	}
	if unchanged > 0 {
		m.Term.KV("无需续期", strconv.Itoa(unchanged), 10)
	}
	if blocked > 0 {
		m.Term.KV("阻塞", strconv.Itoa(blocked), 10)
	}
	if failed > 0 {
		m.Term.KV("失败", strconv.Itoa(failed), 10)
	}
	if len(blockedList) > 0 {
		m.Term.Section("阻塞详情")
		for _, id := range blockedList {
			_, _ = fmt.Fprintf(m.Term.Out, "  • %s\n", id)
		}
	}
	if failed > 0 {
		return errors.New("部分证书续期失败")
	}
	return nil
}

// Count returns total managed certificate count.
func (m *Manager) Count() int {
	return len(m.Store.MetaCertList())
}

// List displays all managed certificates with parsed Go X.509 metadata.
func (m *Manager) List() error {
	meta, err := m.Store.ReadMeta()
	if err != nil {
		return err
	}
	m.Term.Heading("托管证书列表")
	certs := jsonx.Map(meta, "certificates")
	if len(certs) == 0 {
		_, _ = fmt.Fprintln(m.Term.Out, "  "+m.Term.Badge("muted", "暂无托管证书"))
		return nil
	}
	ids := make([]string, 0, len(certs))
	for k := range certs {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	cfReady := m.LoadCloudflareCredentials()
	for _, id := range ids {
		rec := jsonx.Map(certs, id)
		subject := jsonx.String(rec, "subject")
		certName := jsonx.String(rec, "certName")
		source := jsonx.String(rec, "source")
		validation := jsonx.String(rec, "validation")
		autoRenew := jsonx.Bool(rec, "autoRenew")

		srcDisp := source
		switch source {
		case "legacy":
			srcDisp = "旧版本迁移"
		case "imported":
			srcDisp = "手动导入"
		case "letsencrypt":
			srcDisp = "Let's Encrypt"
		}
		renewDisp := m.Term.Badge("muted", "未开启")
		if autoRenew {
			if validation == "dns-cloudflare" && !cfReady {
				renewDisp = m.Term.Badge("warn", "阻塞（Cloudflare 凭据缺失）")
			} else {
				renewDisp = m.Term.Badge("ok", "已开启")
			}
		}
		m.Term.CardOpen("证书 · " + id)
		if subject != "" && subject != id {
			m.Term.CardKV("域名 / IP", subject, 12)
		}
		if certName != "" && certName != id {
			m.Term.CardKV("Certbot 名称", certName, 12)
		}
		m.Term.CardKV("来源", srcDisp, 12)
		if validation != "" && validation != "legacy" {
			m.Term.CardKV("验证方式", validation, 12)
		}
		m.Term.CardKV("自动续期", renewDisp, 12)
		if source == "legacy" {
			m.Term.CardKV("状态提示", m.Term.Badge("warn", "需重新签发以恢复自动续期"), 12)
		}
		crtPath := filepath.Join(m.Paths.CertDir, id+".crt")
		if c, err := ParseCertificate(crtPath); err == nil {
			m.Term.CardLine("subject= " + c.Subject.String())
			m.Term.CardLine("issuer= " + c.Issuer.String())
			m.Term.CardLine("notBefore= " + c.NotBefore.UTC().Format("2006-01-02 15:04:05 UTC"))
			m.Term.CardLine("notAfter= " + c.NotAfter.UTC().Format("2006-01-02 15:04:05 UTC"))
		} else {
			m.Term.CardKV("证书文件", m.Term.Badge("err", "文件缺失"), 12)
		}
		m.Term.CardClose()
	}
	return nil
}

// InboundUsers returns tags of TLS inbounds referencing certificate id.
func (m *Manager) InboundUsers(id string) []string {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return nil
	}
	certPath := filepath.Join(m.Paths.CertDir, id+".crt")
	keyPath := filepath.Join(m.Paths.CertDir, id+".key")
	var tags []string
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		ss := jsonx.Map(inb, "streamSettings")
		if jsonx.String(ss, "security") != "tls" {
			continue
		}
		for _, rc := range jsonx.Slice(jsonx.Map(ss, "tlsSettings"), "certificates") {
			cm, ok := rc.(map[string]any)
			if ok && (jsonx.String(cm, "certificateFile") == certPath || jsonx.String(cm, "keyFile") == keyPath) {
				tags = append(tags, jsonx.String(inb, "tag"))
				break
			}
		}
	}
	return tags
}

// Delete removes a managed certificate if unused by any TLS inbound.
func (m *Manager) Delete(id string, assumeYes bool) error {
	var err error
	if id == "" {
		id, err = m.SelectManaged(false)
		if err != nil {
			return err
		}
	}
	if !validate.CertIdentifier(id) {
		return errors.New("证书标识无效。")
	}
	if !m.Store.MetaCertExists(id) {
		m.Term.Warn("该证书不在 xrayctl 托管列表中，不予删除。")
		return nil
	}
	if users := m.InboundUsers(id); len(users) > 0 {
		m.Term.Warn(fmt.Sprintf("证书 %s 仍被 TLS 入站使用，不能删除", id), strings.Join(users, "\n"), "请先为这些入站更换证书。")
		return nil
	}
	if !assumeYes {
		ok, err := m.Term.Confirm(fmt.Sprintf("删除托管证书 %s？", id), true)
		if err != nil {
			return err
		}
		if !ok {
			m.Term.Info("已取消。")
			return nil
		}
	}
	certName := m.Store.MetaCertGetField(id, "certName")
	if certName == "" {
		certName = id
	}
	if _, err := os.Stat(filepath.Join(m.Paths.CertbotConfigDir, "renewal", certName+".conf")); err == nil {
		if err := m.runCertbot("delete", "--cert-name", certName, "--non-interactive"); err != nil {
			return fmt.Errorf("Let's Encrypt 证书删除失败，托管副本未改动：%w", err)
		}
	}
	_ = os.Remove(filepath.Join(m.Paths.CertDir, id+".crt"))
	_ = os.Remove(filepath.Join(m.Paths.CertDir, id+".key"))
	_ = m.Store.MetaCertDelete(id)
	m.Term.Info("托管证书已删除：" + id)
	return nil
}

// SelectManaged prompts selection of an installed managed certificate.
func (m *Manager) SelectManaged(alwaysChoose bool) (string, error) {
	var ids []string
	for _, id := range m.Store.MetaCertList() {
		if validate.ReadableFile(filepath.Join(m.Paths.CertDir, id+".crt")) &&
			validate.ReadableFile(filepath.Join(m.Paths.CertDir, id+".key")) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return "", errors.New("没有可用的托管证书。")
	}
	if len(ids) == 1 && !alwaysChoose && m.Term.Batch == nil {
		return ids[0], nil
	}
	idx, err := m.Term.Select("cert", "选择证书", nil, ids...)
	if err != nil {
		return "", err
	}
	return ids[idx-1], nil
}

// PromptTLSCertificate guides choosing a managed cert or external files plus SNI.
func (m *Manager) PromptTLSCertificate() (certPath, keyPath, sni string, err error) {
	for {
		useManaged := false
		if m.Term.Batch != nil {
			useManaged = m.Term.Has("cert")
		} else if m.Count() > 0 {
			useManaged, err = m.Term.Confirm("使用托管证书？", true)
			if err != nil {
				return "", "", "", err
			}
		}
		if useManaged {
			id, err := m.SelectManaged(false)
			if err != nil {
				return "", "", "", err
			}
			certPath = filepath.Join(m.Paths.CertDir, id+".crt")
			keyPath = filepath.Join(m.Paths.CertDir, id+".key")
			if err := ValidatePair(certPath, keyPath); err != nil {
				m.Term.Warn("托管证书无效或与私钥不匹配，请重新选择或改用外部证书文件。")
				continue
			}
			break
		}
		for {
			certPath, err = m.Term.Field("cert-file").PromptValidated("证书文件路径", "", validate.ReadableFile, "证书文件不存在或不可读，请重新输入。")
			if err != nil {
				return "", "", "", err
			}
			keyPath, err = m.Term.Field("key-file").PromptValidated("私钥文件路径", "", validate.ReadableFile, "私钥文件不存在或不可读，请重新输入。")
			if err != nil {
				return "", "", "", err
			}
			if err := ValidatePair(certPath, keyPath); err == nil {
				break
			}
			m.Term.Warn("证书和私钥不匹配或格式无效。")
		}
		break
	}
	sni, err = m.PromptServerName(certPath)
	if err != nil {
		return "", "", "", err
	}
	return certPath, keyPath, sni, nil
}

// PromptServerName only asks for information that the certificate cannot supply.
func (m *Manager) PromptServerName(certPath string) (string, error) {
	c, err := ParseCertificate(certPath)
	if err != nil {
		return "", err
	}
	names := sanNames(c)
	if m.Term.Has("sni") {
		name, e := m.Term.Answer("sni")
		if e != nil {
			return "", e
		}
		if !validate.DomainOrIP(name) || c.VerifyHostname(name) != nil {
			return "", errors.New("证书不覆盖 --sni 指定的域名或 IP")
		}
		return name, nil
	}
	if len(names) == 0 {
		m.Term.Warn("证书没有可用的域名或 IP SAN，客户端可能无法验证证书。")
		def := ""
		if validate.DomainOrIP(c.Subject.CommonName) {
			def = c.Subject.CommonName
		}
		return m.Term.Field("sni").PromptValidated("TLS serverName/SNI", def, validate.DomainOrIP, "SNI 无效，请重新输入。")
	}
	name := names[0]
	if len(names) > 1 {
		idx, err := m.Term.Select("sni", "选择证书覆盖的域名或 IP", nil, names...)
		if err != nil {
			return "", err
		}
		name = names[idx-1]
	}
	base, wild := strings.CutPrefix(name, "*.")
	if !wild {
		return name, nil
	}
	return m.Term.Field("sni").PromptValidated("TLS serverName/SNI（如 sub."+base+"）", "", func(v string) bool {
		label, domain, ok := strings.Cut(v, ".")
		return ok && label != "" && strings.EqualFold(domain, base) && validate.Domain(v)
	}, "请输入证书覆盖的一级子域名（*."+base+"）。")
}

// AutomatedVerification excludes DNS challenges requiring a person.
func AutomatedVerification(v string) bool { return v == "cloudflare" || v == "http" || v == "webroot" }
