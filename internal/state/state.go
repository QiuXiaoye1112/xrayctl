package state

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

// Store manages config.json, xrayctl.meta.json (schema 4), transactions, and backups.
type Store struct {
	Preview   bool
	Paths     *config.Paths
	Platform  *platform.Manager
	Term      *ui.Terminal
	Protocols *protocol.Registry
	Ext       *extension.Registry

	// Optional callbacks injected by the wiring layer to avoid import cycles.
	SetupRuntimeAccess    func() error
	RestartService        func(skipDaemonReload bool) error
	IsServiceActive       func() bool
	SyncPrefer6           func(cfg map[string]any) error
	TrafficManagedConfig  func() bool
	TrafficHasClients     func(cfg map[string]any) bool
	TrafficChooseAddress  func(cfg map[string]any) (string, error)
	TrafficPrepareConfig  func(cfg map[string]any, address string) (map[string]any, error)
	TrafficAcquireLock    func() (*platform.FileLock, error)
	TrafficCollectLocked  func() error
	TrafficMigrateRenamed func(mutatorName, arg1, arg2, arg3, arg4 string) error
	TrafficRuntimeEnsure  func() error
	TrafficRuntimeStop    func() error
	TrafficIsEnabled      func() bool
	TrafficCollectBestEff func()
	TrafficLockHeld       bool
	UserStatsReconciling  bool
}

// New creates a Store with the application protocol registry.
func New(paths *config.Paths, plat *platform.Manager, term *ui.Terminal, protoReg *protocol.Registry, extReg *extension.Registry) *Store {
	if protoReg == nil {
		panic("state.New requires a protocol registry")
	}
	if extReg == nil {
		extReg = extension.DefaultRegistry
	}
	return &Store{
		Paths:     paths,
		Platform:  plat,
		Term:      term,
		Protocols: protoReg,
		Ext:       extReg,
	}
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func (s *Store) runtimeOwnership() (uid, gid int) {
	uid, gid = -1, -1
	if u, err := user.Lookup(s.Paths.RuntimeOwner); err == nil {
		if n, err := strconv.Atoi(u.Uid); err == nil {
			uid = n
		}
	}
	if g, err := user.LookupGroup(s.Paths.RuntimeGroup); err == nil {
		if n, err := strconv.Atoi(g.Gid); err == nil {
			gid = n
		}
	}
	return uid, gid
}

// WriteConfigAtomic writes config JSON atomically with mode 0640 and runtime ownership.
func (s *Store) WriteConfigAtomic(cfg map[string]any) error {
	data, err := s.Protocols.MarshalConfig(cfg)
	if err != nil {
		return err
	}
	uid, gid := s.runtimeOwnership()
	return jsonx.WriteFileAtomic(s.Paths.ConfigFile, data, 0o640, uid, gid)
}

// WriteMetaAtomic writes metadata JSON atomically with mode 0600.
func (s *Store) WriteMetaAtomic(meta map[string]any) error {
	return jsonx.WriteObjectAtomic(s.Paths.MetaFile, meta, 0o600)
}

// InitMetaBase ensures xrayctl.meta.json exists with schema >= 4 and required keys
// without rewriting an already-valid file.
func (s *Store) InitMetaBase() error {
	if err := platform.MakeRuntimeDir(filepath.Dir(s.Paths.MetaFile), 0o750); err != nil {
		return err
	}
	info, err := os.Stat(s.Paths.MetaFile)
	if err != nil || info.Size() == 0 {
		initial := map[string]any{
			"schema":           4,
			"inbounds":         map[string]any{},
			"certificates":     map[string]any{},
			"managedResources": map[string]any{},
			"migrations":       map[string]any{},
		}
		return s.WriteMetaAtomic(initial)
	}
	meta, err := jsonx.ReadObject(s.Paths.MetaFile)
	if err != nil {
		return fmt.Errorf("metadata JSON 解析失败：%w", err)
	}
	if isMetaBaseComplete(meta) {
		_ = os.Chmod(s.Paths.MetaFile, 0o600)
		return nil
	}
	schema, _ := jsonx.Int(meta, "schema")
	if schema < 4 {
		meta["schema"] = 4
	}
	jsonx.EnsureMap(meta, "inbounds")
	jsonx.EnsureMap(meta, "certificates")
	jsonx.EnsureMap(meta, "managedResources")
	jsonx.EnsureMap(meta, "migrations")
	dt := jsonx.EnsureMap(meta, "domainTemplates")
	if jsonx.Slice(dt, "templates") == nil {
		dt["templates"] = []any{}
	}
	if jsonx.Slice(dt, "userBindings") == nil {
		dt["userBindings"] = []any{}
	}
	if jsonx.Slice(dt, "bindings") == nil {
		dt["bindings"] = []any{}
	}
	return s.WriteMetaAtomic(meta)
}

func isMetaBaseComplete(meta map[string]any) bool {
	schema, ok := jsonx.Int(meta, "schema")
	if !ok || schema < 4 {
		return false
	}
	for _, key := range []string{"inbounds", "certificates", "managedResources", "migrations"} {
		if v, exists := meta[key]; exists && v != nil {
			if _, isMap := v.(map[string]any); !isMap {
				return false
			}
		} else if key != "domainTemplates" {
			return false
		}
	}
	if dt, exists := meta["domainTemplates"]; exists && dt != nil {
		dm, ok := dt.(map[string]any)
		if !ok {
			return false
		}
		for _, k := range []string{"templates", "userBindings", "bindings"} {
			if arr, ok := dm[k]; ok && arr != nil {
				if _, isSlice := arr.([]any); !isSlice {
					return false
				}
			}
		}
	}
	return true
}

// ValidateMeta validates the structural shape of metadata JSON.
func ValidateMeta(meta map[string]any) error {
	if meta == nil {
		return errors.New("metadata JSON 结构检查失败。")
	}
	if v, ok := meta["schema"]; ok && v != nil {
		if _, ok := jsonx.ToInt(v); !ok {
			return errors.New("metadata schema 必须是数字。")
		}
	}
	for _, k := range []string{"inbounds", "certificates", "managedResources", "migrations"} {
		if v, ok := meta[k]; ok && v != nil {
			if _, isMap := v.(map[string]any); !isMap {
				return fmt.Errorf("metadata.%s 必须是对象。", k)
			}
		}
	}
	if v, ok := meta["domainTemplates"]; ok && v != nil {
		dt, ok := v.(map[string]any)
		if !ok {
			return errors.New("metadata.domainTemplates 必须是对象。")
		}
		for _, k := range []string{"templates", "userBindings", "bindings"} {
			if arr, ok := dt[k]; ok && arr != nil {
				if _, isSlice := arr.([]any); !isSlice {
					return fmt.Errorf("metadata.domainTemplates.%s 必须是数组。", k)
				}
			}
		}
	}
	return nil
}

// EnsureMeta initializes metadata and runs idempotent one-time migrations.
func (s *Store) EnsureMeta() error {
	if s.Preview {
		_, e := jsonx.ReadObject(s.Paths.MetaFile)
		return e
	}
	if err := s.InitMetaBase(); err != nil {
		return err
	}
	if err := s.migrateLegacyCertificatesV1(); err != nil {
		return err
	}
	return s.cleanupLegacyCertbotSymlinkV1()
}

func firstCertSubject(certPath string) string {
	data, err := os.ReadFile(certPath)
	if err != nil {
		return ""
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return ""
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return ""
	}
	if len(cert.DNSNames) > 0 && cert.DNSNames[0] != "" {
		return cert.DNSNames[0]
	}
	if len(cert.IPAddresses) > 0 {
		return cert.IPAddresses[0].String()
	}
	return cert.Subject.CommonName
}

func (s *Store) migrateLegacyCertificatesV1() error {
	meta, err := jsonx.ReadObject(s.Paths.MetaFile)
	if err != nil {
		return err
	}
	migrations := jsonx.EnsureMap(meta, "migrations")
	if jsonx.Bool(migrations, "legacyCertScanV1") {
		return nil
	}
	certs := jsonx.EnsureMap(meta, "certificates")
	migrated := 0
	entries, err := os.ReadDir(s.Paths.CertDir)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".crt") {
				continue
			}
			id := strings.TrimSuffix(e.Name(), ".crt")
			crtPath := filepath.Join(s.Paths.CertDir, e.Name())
			keyPath := filepath.Join(s.Paths.CertDir, id+".key")
			if _, err := os.Stat(keyPath); err != nil {
				continue
			}
			if _, exists := certs[id]; exists && certs[id] != nil {
				continue
			}
			subject := firstCertSubject(crtPath)
			if subject == "" {
				subject = id
			}
			certs[id] = map[string]any{
				"subject":    subject,
				"certName":   id,
				"source":     "legacy",
				"validation": "legacy",
				"autoRenew":  false,
				"updatedAt":  nowRFC3339(),
			}
			migrated++
		}
	}
	migrations["legacyCertScanV1"] = true
	if err := s.WriteMetaAtomic(meta); err != nil {
		return err
	}
	if migrated > 0 {
		s.Term.Info(fmt.Sprintf("已注册 %d 张旧版证书至 metadata。", migrated))
	}
	return nil
}

func (s *Store) cleanupLegacyCertbotSymlinkV1() error {
	meta, err := jsonx.ReadObject(s.Paths.MetaFile)
	if err != nil {
		return err
	}
	migrations := jsonx.EnsureMap(meta, "migrations")
	if jsonx.Bool(migrations, "legacyCertbotSymlinkV1") {
		return nil
	}
	const globalCertbot = "/usr/local/bin/certbot"
	if fi, err := os.Lstat(globalCertbot); err == nil && (fi.Mode()&os.ModeSymlink) != 0 {
		if target, err := filepath.EvalSymlinks(globalCertbot); err == nil {
			expected := filepath.Join(s.Paths.CertbotVenv, "bin", "certbot")
			if target == expected {
				_ = os.Remove(globalCertbot)
				s.Term.Info("已清理旧版 xrayctl Certbot 全局软链接。")
			}
		}
	}
	migrations["legacyCertbotSymlinkV1"] = true
	return s.WriteMetaAtomic(meta)
}

// ReadConfig reads and decodes config.json.
func (s *Store) ReadConfig() (map[string]any, error) {
	cfg, err := jsonx.ReadObject(s.Paths.ConfigFile)
	if err != nil {
		return nil, err
	}
	if err = s.Protocols.DecodeConfig(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// ReadMeta reads metadata after EnsureMeta.
func (s *Store) ReadMeta() (map[string]any, error) {
	if err := s.EnsureMeta(); err != nil {
		return nil, err
	}
	return jsonx.ReadObject(s.Paths.MetaFile)
}

// ReadMetaOrEmpty reads metadata without mutating disk (returns {} on error).
func (s *Store) ReadMetaOrEmpty() map[string]any {
	return jsonx.ReadObjectOrEmpty(s.Paths.MetaFile)
}

// WriteDefaultConfig initializes default Xray config.json and metadata.
func (s *Store) WriteDefaultConfig() error {
	if err := platform.MakeRuntimeDir(s.Paths.ConfigDir, 0o750); err != nil {
		return err
	}
	if err := platform.MakeRuntimeDir(s.Paths.LogDir, 0o750); err != nil {
		return err
	}
	cfg := map[string]any{
		"log": map[string]any{
			"loglevel": "warning",
			"access":   filepath.Join(s.Paths.LogDir, "access.log"),
			"error":    filepath.Join(s.Paths.LogDir, "error.log"),
		},
		"inbounds": []any{},
		"outbounds": []any{
			map[string]any{"protocol": "freedom", "tag": "direct"},
			map[string]any{"protocol": "blackhole", "tag": "blocked"},
		},
		"routing": map[string]any{
			"domainStrategy": "IPIfNonMatch",
			"rules": []any{
				map[string]any{"type": "field", "ip": []any{"geoip:private"}, "outboundTag": "blocked"},
				map[string]any{"type": "field", "protocol": []any{"bittorrent"}, "outboundTag": "blocked"},
			},
		},
	}
	if err := s.WriteConfigAtomic(cfg); err != nil {
		return err
	}
	return s.EnsureMeta()
}

// EnsureConfig guarantees a valid config.json and initialized meta.json exist.
func (s *Store) EnsureConfig() error {
	if s.Preview {
		if _, err := s.ReadConfig(); err != nil {
			return err
		}
		_, err := s.ReadMeta()
		return err
	}
	if _, err := os.Stat(s.Paths.ConfigFile); err != nil {
		if err := s.WriteDefaultConfig(); err != nil {
			return err
		}
	}
	cfg, err := s.ReadConfig()
	if err != nil {
		return fmt.Errorf("配置文件不是有效的 Xray JSON：%s", s.Paths.ConfigFile)
	}
	if _, ok := cfg["inbounds"].([]any); !ok {
		return fmt.Errorf("配置文件不是有效的 Xray JSON：%s", s.Paths.ConfigFile)
	}
	return s.EnsureMeta()
}

// XrayInstalled reports whether the Xray binary exists and is executable.
func (s *Store) XrayInstalled() bool {
	fi, err := os.Stat(s.Paths.XrayBin)
	return err == nil && !fi.IsDir() && (fi.Mode()&0o111) != 0
}

// MetaCertExists checks whether certificate id exists in metadata.
func (s *Store) MetaCertExists(id string) bool {
	meta, err := s.ReadMeta()
	if err != nil {
		return false
	}
	_, ok := jsonx.Map(meta, "certificates")[id]
	return ok
}

// MetaCertSet writes a certificate metadata record.
func (s *Store) MetaCertSet(id, subject, certName, source, validation string, autoRenew bool) error {
	meta, err := s.ReadMeta()
	if err != nil {
		return err
	}
	certs := jsonx.EnsureMap(meta, "certificates")
	certs[id] = map[string]any{
		"subject":    subject,
		"certName":   certName,
		"source":     source,
		"validation": validation,
		"autoRenew":  autoRenew,
		"updatedAt":  nowRFC3339(),
	}
	return s.WriteMetaAtomic(meta)
}

// MetaCertDelete deletes a certificate metadata record.
func (s *Store) MetaCertDelete(id string) error {
	meta, err := s.ReadMeta()
	if err != nil {
		return err
	}
	delete(jsonx.EnsureMap(meta, "certificates"), id)
	return s.WriteMetaAtomic(meta)
}

// MetaCertGetField reads a string/bool field from a certificate metadata record.
func (s *Store) MetaCertGetField(id, field string) string {
	meta, err := s.ReadMeta()
	if err != nil {
		return ""
	}
	rec := jsonx.MapAt(meta, "certificates", id)
	if rec == nil {
		return ""
	}
	if b, ok := rec[field].(bool); ok {
		if b {
			return "true"
		}
		return "false"
	}
	return jsonx.String(rec, field)
}

// MetaCertList returns all registered certificate IDs.
func (s *Store) MetaCertList() []string {
	meta := s.ReadMetaOrEmpty()
	certs := jsonx.Map(meta, "certificates")
	ids := make([]string, 0, len(certs))
	for k := range certs {
		ids = append(ids, k)
	}
	return ids
}

// MetaCertAutoRenewList returns certificate IDs with autoRenew == true.
func (s *Store) MetaCertAutoRenewList() []string {
	meta := s.ReadMetaOrEmpty()
	certs := jsonx.Map(meta, "certificates")
	var ids []string
	for k, v := range certs {
		if m, ok := v.(map[string]any); ok && jsonx.Bool(m, "autoRenew") {
			ids = append(ids, k)
		}
	}
	return ids
}

// MetaResourceRegister records an owned managed resource path/name.
func (s *Store) MetaResourceRegister(key, value string) error {
	meta, err := s.ReadMeta()
	if err != nil {
		return err
	}
	jsonx.EnsureMap(meta, "managedResources")[key] = value
	return s.WriteMetaAtomic(meta)
}

// MetaResourceRemove deletes a managed resource key.
func (s *Store) MetaResourceRemove(key string) error {
	meta, err := s.ReadMeta()
	if err != nil {
		return err
	}
	delete(jsonx.EnsureMap(meta, "managedResources"), key)
	return s.WriteMetaAtomic(meta)
}

// MetaResourceRemoveExisting deletes a managed resource key only if META_FILE already exists.
func (s *Store) MetaResourceRemoveExisting(key string) error {
	meta, err := jsonx.ReadObject(s.Paths.MetaFile)
	if err != nil {
		return nil
	}
	delete(jsonx.EnsureMap(meta, "managedResources"), key)
	return s.WriteMetaAtomic(meta)
}

// ApplyInboundMetaPatch merges patch into meta.inbounds[tag] (deleting nil keys),
// updates host/managed/updatedAt, and removes legacy realityPublicKey.
func ApplyInboundMetaPatch(meta map[string]any, tag, host string, patch map[string]any) {
	inbounds := jsonx.EnsureMap(meta, "inbounds")
	cur := jsonx.EnsureMap(inbounds, tag)
	cur["host"] = host
	cur["managed"] = true
	cur["updatedAt"] = nowRFC3339()
	if patch != nil {
		jsonx.MergePatch(cur, patch)
	}
	delete(cur, "realityPublicKey")
}

// ApplyInboundClientAddress updates host, optional metaPatch, and legacy TLS fallback SNI.
func ApplyInboundClientAddress(meta map[string]any, tag, address string, metaPatch map[string]any, tlsFallback string) {
	inbounds := jsonx.EnsureMap(meta, "inbounds")
	cur := jsonx.EnsureMap(inbounds, tag)
	if address != "" {
		cur["host"] = address
	}
	if metaPatch != nil {
		jsonx.MergePatch(cur, metaPatch)
	}
	if tlsFallback != "" && jsonx.String(cur, "shareTlsServerName") == "" {
		cur["shareTlsServerName"] = tlsFallback
	}
}

// ApplyInboundMetaDelete deletes meta.inbounds[tag] and its domain template bindings.
func ApplyInboundMetaDelete(meta map[string]any, tag string) {
	delete(jsonx.EnsureMap(meta, "inbounds"), tag)
	dt := jsonx.EnsureMap(meta, "domainTemplates")
	dt["userBindings"] = filterBindingsByField(jsonx.Slice(dt, "userBindings"), "inbound", tag)
	dt["bindings"] = filterBindingsByField(jsonx.Slice(dt, "bindings"), "inbound", tag)
}

// ApplyInboundMetaRename moves metadata and template bindings from oldTag to newTag,
// allowing registered extensions to rewrite their own metadata fields.
func (s *Store) ApplyInboundMetaRename(meta map[string]any, oldTag, newTag string) {
	inbounds := jsonx.EnsureMap(meta, "inbounds")
	if oldMeta, ok := inbounds[oldTag].(map[string]any); ok {
		cloned := jsonx.Clone(oldMeta)
		cloned["updatedAt"] = nowRFC3339()
		s.Ext.TransformMetaOnRename(cloned, oldTag, newTag)
		inbounds[newTag] = cloned
		delete(inbounds, oldTag)
	}
	dt := jsonx.EnsureMap(meta, "domainTemplates")
	for _, k := range []string{"userBindings", "bindings"} {
		arr := jsonx.Slice(dt, k)
		for _, raw := range arr {
			if m, ok := raw.(map[string]any); ok && jsonx.String(m, "inbound") == oldTag {
				m["inbound"] = newTag
			}
		}
	}
}

func filterBindingsByField(items []any, field, excluded string) []any {
	out := make([]any, 0, len(items))
	for _, raw := range items {
		if m, ok := raw.(map[string]any); ok && jsonx.String(m, field) == excluded {
			continue
		}
		out = append(out, raw)
	}
	return out
}

// ResolveUserTemplateBindings resolves legacy display-name aliases in userBindings
// to stable Xray user identities using the protocol-agnostic UserModel interface.
func (s *Store) ResolveUserTemplateBindings(cfg, meta map[string]any) map[string]any {
	out := jsonx.Clone(meta)
	dt := jsonx.Map(out, "domainTemplates")
	bindings := jsonx.Slice(dt, "userBindings")
	if len(bindings) == 0 {
		return out
	}
	type userEntry struct {
		inbound string
		id      string
		name    string
	}
	var users []userEntry
	for _, rawInb := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := rawInb.(map[string]any)
		if !ok {
			continue
		}
		tag := jsonx.String(inb, "tag")
		model := s.Protocols.BaseUserModel(jsonx.String(inb, "protocol"))
		settings := jsonx.Map(inb, "settings")
		switch model {
		case protocol.UserModelClients:
			for _, rawC := range s.Protocols.ClientList(inb) {
				if c, ok := rawC.(map[string]any); ok {
					users = append(users, userEntry{
						inbound: tag,
						id:      jsonx.String(c, "email"),
						name:    jsonx.String(c, "xrayctlLabel"),
					})
				}
			}
		case protocol.UserModelAccounts:
			accts := jsonx.Slice(settings, "accounts")
			if len(accts) == 0 {
				accts = jsonx.Slice(settings, "users")
			}
			for _, rawA := range accts {
				if a, ok := rawA.(map[string]any); ok {
					u := jsonx.String(a, "user")
					users = append(users, userEntry{inbound: tag, id: u})
				}
			}
		}
	}

	rules := jsonx.Slice(jsonx.Map(cfg, "routing"), "rules")
	dedup := make(map[string]map[string]any, len(bindings))
	var order []string
	for _, rawB := range bindings {
		b, ok := rawB.(map[string]any)
		if !ok {
			continue
		}
		b = jsonx.Clone(b)
		bInb := jsonx.String(b, "inbound")
		bUser := jsonx.String(b, "user")
		bTpl := jsonx.String(b, "template")
		exact := false
		for _, u := range users {
			if u.inbound == bInb && u.id == bUser {
				exact = true
				break
			}
		}
		if !exact {
			termSet := map[string]bool{}
			for _, rawR := range rules {
				r, ok := rawR.(map[string]any)
				if !ok {
					continue
				}
				inbTags := jsonx.StringSlice(r, "inboundTag")
				if len(inbTags) != 1 || inbTags[0] != bInb || jsonx.String(r, "template") != bTpl {
					continue
				}
				if !strings.HasPrefix(jsonx.String(r, "ruleTag"), "xrayctl-user-domain:") {
					continue
				}
				userTerms := jsonx.StringSlice(r, "user")
				hasTerm := false
				for _, t := range userTerms {
					if t == bUser {
						hasTerm = true
						break
					}
				}
				if hasTerm {
					for _, t := range userTerms {
						termSet[t] = true
					}
				}
			}
			matches := map[string]bool{}
			for _, u := range users {
				if u.inbound != bInb || !strings.HasPrefix(u.id, "xrayctl-user-") {
					continue
				}
				if u.name == bUser || termSet[u.id] {
					matches[u.id] = true
				}
			}
			if len(matches) == 1 {
				for only := range matches {
					b["user"] = only
				}
			}
		}
		keyBytes, _ := json.Marshal([]string{bInb, jsonx.String(b, "user"), bTpl})
		key := string(keyBytes)
		if _, exists := dedup[key]; !exists {
			order = append(order, key)
		}
		dedup[key] = b
	}
	resolved := make([]any, 0, len(order))
	for _, k := range order {
		resolved = append(resolved, dedup[k])
	}
	dt["userBindings"] = resolved
	return out
}

// TempJSONFile returns a temporary file path with .json suffix in Paths.TmpDir.
func (s *Store) TempJSONFile() (string, error) {
	if err := os.MkdirAll(s.Paths.TmpDir, 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(s.Paths.TmpDir, "xrayctl.*.json")
	if err != nil {
		return "", err
	}
	name := f.Name()
	_ = f.Close()
	return name, nil
}
