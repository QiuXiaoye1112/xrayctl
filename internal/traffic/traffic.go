package traffic

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

const (
	legacyNFTTable    = "xrayctl_traffic"
	legacyIPTInChain  = "XRAYCTL_TRAFFIC_IN"
	legacyIPTOutChain = "XRAYCTL_TRAFFIC_OUT"
	defaultAPITag     = "xrayctl-user-stats"
	denyOutboundTag   = "xrayctl-user-deny"
	userLimitPrefix   = "xrayctl-user-limit:"
	timeLayout        = "2006-01-02 15:04:05"
)

var (
	reManagedID = regexp.MustCompile(`^xrayctl-user-[0-9a-f]{32}$`)
	reStatName  = regexp.MustCompile(`^user>>>([^>]+)>>>traffic>>>(uplink|downlink)$`)
	reBackRef   = regexp.MustCompile(`\(\?[=!<]|\\[1-9]`)
)

// InventoryItem represents one authenticated user discovered across all inbounds.
type InventoryItem struct {
	Tag       string             `json:"tag"`
	ID        string             `json:"id"`
	StatID    string             `json:"statID,omitempty"`
	Label     string             `json:"label"`
	Protocol  string             `json:"protocol"`
	Model     protocol.UserModel `json:"model"`
	Ambiguous bool               `json:"ambiguous"`
}

// Sample holds raw uplink and downlink byte counters from Xray StatsService.
type Sample struct {
	Uplink   int64
	Downlink int64
	HasUp    bool
	HasDown  bool
}

// Manager implements 100% protocol-agnostic user traffic collection and quotas.
type Manager struct {
	Paths     *config.Paths
	Platform  *platform.Manager
	Store     *state.Store
	Term      *ui.Terminal
	Protocols *protocol.Registry

	SelectInbound func() (string, error)
	SelectClient  func(tag string) (string, error)
	LabelExists   func(tag, label string) bool
	InstallQuick  func() error
	initializing  bool
}

// New creates a traffic Manager.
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

func (m *Manager) Now() string {
	if m.Paths.TrafficNow != "" {
		return m.Paths.TrafficNow
	}
	return time.Now().Format(timeLayout)
}

// ManagedConfig reports whether config.json has xrayctlUserStats.enabled == true.
func (m *Manager) ManagedConfig() bool {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return false
	}
	return jsonx.Bool(jsonx.Map(cfg, "xrayctlUserStats"), "enabled")
}

// HasClients reports whether any inbound in cfg contains eligible authenticated users.
func (m *Manager) HasClients(cfg map[string]any) bool {
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		if inb, ok := raw.(map[string]any); ok && m.Protocols.HasAuthUsers(inb) {
			return true
		}
	}
	return false
}

// ScopedAccounts reports whether the installed Xray binary isolates HTTP/SOCKS counters per inbound.
func (m *Manager) ScopedAccounts() bool {
	if !m.Store.XrayInstalled() {
		return false
	}
	res, err := m.Platform.Run(m.Paths.XrayBin, "version")
	return err == nil && strings.Contains(res.Stdout, " xctl-scoped-v1 ")
}

// Inventory builds the protocol-agnostic list of authenticated users with ambiguity flags.
func (m *Manager) Inventory(cfg map[string]any) []InventoryItem {
	scoped := m.ScopedAccounts()
	var items []InventoryItem
	counts := map[string]int{}
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		tag := jsonx.String(inb, "tag")
		protoID := jsonx.String(inb, "protocol")
		for _, u := range m.Protocols.ExtractUsers(inb) {
			if u.Model == protocol.UserModelClients {
				if !u.HasManagedLabel || u.ID == "" {
					continue
				}
			} else if u.Model == protocol.UserModelAccounts {
				if u.ID == "" || u.Pass == "" {
					continue
				}
			} else {
				continue
			}
			item := InventoryItem{
				Tag:      tag,
				ID:       u.ID,
				Label:    u.Label,
				Protocol: protoID,
				Model:    u.Model,
			}
			if scoped && u.Model == protocol.UserModelAccounts {
				item.StatID = scopedStatID(tag, u.ID)
			}
			key := item.ID
			if item.StatID != "" {
				key = item.StatID
			}
			counts[key]++
			items = append(items, item)
		}
	}
	for i := range items {
		key := items[i].ID
		if items[i].StatID != "" {
			key = items[i].StatID
		}
		items[i].Ambiguous = counts[key] > 1
	}
	return items
}

func scopedStatID(tag, id string) string {
	return "xctl:" + base64.StdEncoding.EncodeToString([]byte(tag)) + ":" + base64.StdEncoding.EncodeToString([]byte(id))
}

func randomHex16() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func collectAllEmailsLower(v any, counts map[string]int) {
	switch x := v.(type) {
	case map[string]any:
		if e, ok := x["email"].(string); ok && e != "" {
			counts[strings.ToLower(e)]++
		}
		for _, child := range x {
			collectAllEmailsLower(child, counts)
		}
	case []any:
		for _, child := range x {
			collectAllEmailsLower(child, counts)
		}
	}
}

// PrepareIdentities assigns globally unique internal emails to clients-model users
// while preserving display names in xrayctlLabel and safely updating user routing rules.
func (m *Manager) PrepareIdentities(input map[string]any) (map[string]any, error) {
	working := jsonx.Clone(input)
	type mapping struct{ old, new string }
	var mappings []mapping

	for _, rawInb := range jsonx.Slice(working, "inbounds") {
		inb, ok := rawInb.(map[string]any)
		if !ok || m.Protocols.ActiveUserModel(inb) != protocol.UserModelClients {
			continue
		}
		for _, rawC := range m.Protocols.ClientList(inb) {
			c, ok := rawC.(map[string]any)
			if !ok {
				continue
			}
			if e, has := c["email"].(string); has && !validate.SafeStatsLabel(e) && e != "" {
				return nil, errors.New("用户名称含有无法安全处理的字符，请先修正配置。")
			}
			if l, has := c["xrayctlLabel"].(string); has && !validate.SafeStatsLabel(l) && l != "" {
				return nil, errors.New("用户名称含有无法安全处理的字符，请先修正配置。")
			}
		}
	}

	usedEmails := map[string]int{}
	collectAllEmailsLower(working, usedEmails)
	managedEmails := map[string]bool{}
	for _, rawInb := range jsonx.Slice(working, "inbounds") {
		inb, ok := rawInb.(map[string]any)
		if !ok || m.Protocols.ActiveUserModel(inb) != protocol.UserModelClients {
			continue
		}
		for _, rawC := range m.Protocols.ClientList(inb) {
			c, ok := rawC.(map[string]any)
			if !ok {
				continue
			}
			if _, has := c["xrayctlLabel"]; has && c["xrayctlLabel"] != nil {
				managedEmails[jsonx.String(c, "email")] = true
			}
		}
	}

	for _, rawInb := range jsonx.Slice(working, "inbounds") {
		inb, ok := rawInb.(map[string]any)
		if !ok || m.Protocols.ActiveUserModel(inb) != protocol.UserModelClients {
			continue
		}
		clients := m.Protocols.ClientList(inb)
		for j, rawC := range clients {
			c, ok := rawC.(map[string]any)
			if !ok {
				continue
			}
			if _, has := c["xrayctlLabel"]; has && c["xrayctlLabel"] != nil {
				continue
			}
			orig := jsonx.String(c, "email")
			if orig != "" && managedEmails[orig] {
				return nil, errors.New("用户名称与已有内部统计标识冲突，拒绝改变用户路由。")
			}
			label := orig
			if label == "" {
				label = "user-" + jsonx.StringOr(c, "id", strconv.Itoa(j))
			}
			var identity string
			for {
				identity = "xrayctl-user-" + randomHex16()
				if usedEmails[strings.ToLower(identity)] == 0 {
					break
				}
			}
			usedEmails[strings.ToLower(identity)]++
			managedEmails[identity] = true
			c["xrayctlLabel"] = label
			c["email"] = identity
			mappings = append(mappings, mapping{old: orig, new: identity})
		}
	}

	rules := jsonx.Slice(jsonx.Map(working, "routing"), "rules")
	for _, rawR := range rules {
		r, ok := rawR.(map[string]any)
		if !ok {
			continue
		}
		for _, term := range jsonx.StringSlice(r, "user") {
			if strings.HasPrefix(term, "regexp:") {
				pat := term[7:]
				if reBackRef.MatchString(pat) {
					return nil, errors.New("用户路由包含无法安全迁移的正则表达式。")
				}
				if _, err := regexp.Compile(pat); err != nil {
					return nil, errors.New("用户路由包含无法安全迁移的正则表达式。")
				}
			}
		}
	}
	for _, rawR := range rules {
		r, ok := rawR.(map[string]any)
		if !ok {
			continue
		}
		terms := jsonx.StringSlice(r, "user")
		if len(terms) == 0 {
			continue
		}
		for _, mp := range mappings {
			if mp.old == "" {
				continue
			}
			if ruleTermsMatch(mp.new, terms) && !ruleTermsMatch(mp.old, terms) {
				return nil, errors.New("现有用户路由正则可能匹配新的统计标识，拒绝改变路由行为。")
			}
		}
		seen := map[string]bool{}
		var nextTerms []any
		for _, term := range terms {
			if !seen[term] {
				seen[term] = true
				nextTerms = append(nextTerms, term)
			}
			for _, mp := range mappings {
				if mp.old == "" {
					continue
				}
				if ruleTermMatches(mp.old, term) && !seen[mp.new] {
					seen[mp.new] = true
					nextTerms = append(nextTerms, mp.new)
				}
			}
		}
		r["user"] = nextTerms
	}

	// Verify final invariants: unique valid managed emails and unique labels per inbound.
	finalCounts := map[string]int{}
	collectAllEmailsLower(working, finalCounts)
	for _, rawInb := range jsonx.Slice(working, "inbounds") {
		inb, ok := rawInb.(map[string]any)
		if !ok || m.Protocols.ActiveUserModel(inb) != protocol.UserModelClients {
			continue
		}
		labels := map[string]bool{}
		for _, rawC := range m.Protocols.ClientList(inb) {
			c, ok := rawC.(map[string]any)
			if !ok {
				continue
			}
			lbl := jsonx.String(c, "xrayctlLabel")
			em := jsonx.String(c, "email")
			if lbl == "" || !reManagedID.MatchString(em) || finalCounts[strings.ToLower(em)] != 1 {
				return nil, errors.New("managed client identity invariant violated")
			}
			if labels[lbl] {
				return nil, errors.New("duplicate client label inside inbound")
			}
			labels[lbl] = true
		}
	}
	return working, nil
}

func ruleTermMatches(name, term string) bool {
	if strings.HasPrefix(term, "regexp:") {
		re, err := regexp.Compile(term[7:])
		return err == nil && re.MatchString(name)
	}
	return name == term
}

func ruleTermsMatch(name string, terms []string) bool {
	for _, t := range terms {
		if ruleTermMatches(name, t) {
			return true
		}
	}
	return false
}

// PrepareConfig enables loopback StatsService API and per-level user stats flags.
func (m *Manager) PrepareConfig(input map[string]any, address string) (map[string]any, error) {
	addrParts := strings.Split(address, ":")
	if len(addrParts) != 2 || addrParts[0] != "127.0.0.1" || !validate.Port(addrParts[1]) {
		return nil, errors.New("用户统计 API 必须监听有效的本机 IPv4 地址。")
	}
	apiObj := jsonx.Map(input, "api")
	apiTag := jsonx.StringOr(apiObj, "tag", defaultAPITag)
	if apiObj != nil {
		if jsonx.String(apiObj, "tag") == "" || jsonx.String(apiObj, "listen") != address {
			return nil, errors.New("已有 API 配置或标签冲突，无法安全配置本机用户统计。")
		}
	}
	for _, rawR := range jsonx.Slice(jsonx.Map(input, "routing"), "rules") {
		if r, ok := rawR.(map[string]any); ok && jsonx.String(r, "outboundTag") == apiTag {
			return nil, errors.New("已有 API 配置或标签冲突，无法安全配置本机用户统计。")
		}
	}
	for _, section := range []string{"inbounds", "outbounds"} {
		for _, raw := range jsonx.Slice(input, section) {
			if obj, ok := raw.(map[string]any); ok && jsonx.String(obj, "tag") == apiTag {
				return nil, errors.New("已有 API 配置或标签冲突，无法安全配置本机用户统计。")
			}
		}
	}
	if !jsonx.Bool(jsonx.Map(input, "xrayctlUserStats"), "enabled") {
		for _, rawR := range jsonx.Slice(jsonx.Map(input, "routing"), "rules") {
			if r, ok := rawR.(map[string]any); ok && strings.HasPrefix(jsonx.String(r, "ruleTag"), userLimitPrefix) {
				return nil, errors.New("已有 API 配置或标签冲突，无法安全配置本机用户统计。")
			}
		}
		for _, section := range []string{"inbounds", "outbounds"} {
			for _, raw := range jsonx.Slice(input, section) {
				if obj, ok := raw.(map[string]any); ok && jsonx.String(obj, "tag") == denyOutboundTag {
					return nil, errors.New("已有 API 配置或标签冲突，无法安全配置本机用户统计。")
				}
			}
		}
	}

	out, err := m.PrepareIdentities(input)
	if err != nil {
		return nil, fmt.Errorf("用户统计标识或用户名称冲突：%w", err)
	}
	for _, rawInb := range jsonx.Slice(out, "inbounds") {
		inb, ok := rawInb.(map[string]any)
		if !ok || m.Protocols.ActiveUserModel(inb) != protocol.UserModelAccounts {
			continue
		}
		for _, u := range m.Protocols.ExtractUsers(inb) {
			if !validate.SafeStatsLabel(u.ID) {
				return nil, errors.New("账号用户名包含 StatsService 无法安全解析的字符；请先重命名账号。")
			}
		}
	}
	jsonx.EnsureMap(out, "stats")
	newAPI := jsonx.EnsureMap(out, "api")
	newAPI["tag"] = apiTag
	newAPI["listen"] = address
	services := jsonx.StringSlice(newAPI, "services")
	hasStats := false
	for _, s := range services {
		if s == "StatsService" {
			hasStats = true
			break
		}
	}
	if !hasStats {
		services = append(services, "StatsService")
	}
	svcAny := make([]any, len(services))
	for i, s := range services {
		svcAny[i] = s
	}
	newAPI["services"] = svcAny
	out["xrayctlUserStats"] = map[string]any{"enabled": true}

	policy := jsonx.EnsureMap(out, "policy")
	levels := jsonx.EnsureMap(policy, "levels")
	lvlSet := map[int]bool{0: true}
	for _, rawInb := range jsonx.Slice(out, "inbounds") {
		inb, ok := rawInb.(map[string]any)
		if !ok || m.Protocols.ActiveUserModel(inb) != protocol.UserModelClients {
			continue
		}
		for _, u := range m.Protocols.ExtractUsers(inb) {
			lvlSet[u.Level] = true
		}
	}
	for lvl := range lvlSet {
		lm := jsonx.EnsureMap(levels, strconv.Itoa(lvl))
		lm["statsUserUplink"] = true
		lm["statsUserDownlink"] = true
	}
	return out, nil
}

// ChooseAddress picks an unused loopback IPv4 address for StatsService.
func (m *Manager) ChooseAddress(cfg map[string]any) (string, error) {
	inbPorts := map[int]bool{}
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		if inb, ok := raw.(map[string]any); ok {
			if p, ok := jsonx.Int(inb, "port"); ok {
				inbPorts[p] = true
			}
		}
	}
	var b [2]byte
	for i := 0; i < 100; i++ {
		_, _ = rand.Read(b[:])
		port := 20000 + int(b[0])<<8%10000 + int(b[1])%100
		if port >= 30000 {
			port = 20000 + port%10000
		}
		if inbPorts[port] || platform.PortInUseLocal(port) {
			continue
		}
		return fmt.Sprintf("127.0.0.1:%d", port), nil
	}
	return "", errors.New("无法选择本机统计 API 端口。")
}

// CoreEpoch identifies a specific Xray process lifetime (boot_id:pid:start_ticks).
func (m *Manager) CoreEpoch() (string, error) {
	pid, err := m.Platform.ServiceMainPID()
	if err != nil {
		return "", err
	}
	bootBytes, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	statBytes, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", err
	}
	statLine := string(statBytes)
	if idx := strings.LastIndex(statLine, ") "); idx >= 0 {
		statLine = statLine[idx+2:]
	}
	fields := strings.Fields(statLine)
	if len(fields) < 20 {
		return "", errors.New("unexpected /proc/pid/stat format")
	}
	return fmt.Sprintf("%s:%d:%s", strings.TrimSpace(string(bootBytes)), pid, fields[19]), nil
}

// ReadSamples queries `xray api statsquery` without reset.
func (m *Manager) ReadSamples(address string) (map[string]Sample, error) {
	parts := strings.Split(address, ":")
	if len(parts) != 2 || parts[0] != "127.0.0.1" || !validate.Port(parts[1]) {
		return nil, errors.New("invalid stats address")
	}
	res, err := m.Platform.Run(m.Paths.XrayBin, "api", "statsquery", "-s", address, "-t", "3", "-pattern", "user>>>")
	if err != nil {
		return nil, err
	}
	return ParseStatsPayload([]byte(res.Stdout))
}

// ParseStatsPayload validates and parses Xray StatsService JSON output.
func ParseStatsPayload(data []byte) (map[string]Sample, error) {
	// Xray omits zero fields. Reject the entire response on malformed
	// entries so collection cannot advance baselines on partial data.
	var payload *struct {
		Stat []struct {
			Name  string
			Value json.RawMessage
		}
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	if payload == nil {
		return nil, errors.New("invalid stats response")
	}
	seen := map[string]bool{}
	out := map[string]Sample{}
	for _, entry := range payload.Stat {
		name := entry.Name
		if name == "" || seen[name] {
			return nil, errors.New("duplicate or empty stat name")
		}
		seen[name] = true
		var val int64
		if len(entry.Value) > 0 && string(entry.Value) != "null" {
			digits := string(entry.Value)
			if entry.Value[0] == '"' {
				if err := json.Unmarshal(entry.Value, &digits); err != nil {
					return nil, err
				}
			}
			v, err := strconv.ParseUint(digits, 10, 63)
			if err != nil {
				return nil, fmt.Errorf("invalid stat value: %w", err)
			}
			val = int64(v)
		}
		if sm := reStatName.FindStringSubmatch(name); sm != nil {
			s := out[sm[1]]
			if sm[2] == "uplink" {
				s.Uplink = val
				s.HasUp = true
			} else {
				s.Downlink = val
				s.HasDown = true
			}
			out[sm[1]] = s
		}
	}
	return out, nil
}

// --- Pure Go calendar cycle math ---

func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func clampDay(year int, month time.Month, day int) int {
	max := daysInMonth(year, month)
	if day > max {
		return max
	}
	if day < 1 {
		return 1
	}
	return day
}

// NextCycleBoundary advances ref by one calendar month clamped to anchorDay.
func NextCycleBoundary(ref string, anchorDay int, anchorTime string) (string, error) {
	t, err := time.Parse(timeLayout, ref)
	if err != nil {
		return "", err
	}
	if anchorDay < 1 || anchorDay > 31 {
		return "", errors.New("invalid anchor day")
	}
	clock, err := time.Parse("15:04:05", anchorTime)
	if err != nil {
		return "", err
	}
	anchorTime = clock.Format("15:04:05")
	total := t.Year()*12 + int(t.Month()) // next month (0-based + 1)
	year := total / 12
	month := time.Month(total%12 + 1)
	day := clampDay(year, month, anchorDay)
	return fmt.Sprintf("%04d-%02d-%02d %s", year, month, day, anchorTime), nil
}

// FirstCycleEnd returns the first reset boundary strictly after ref.
func FirstCycleEnd(ref string, resetDay int, resetTime string) (string, error) {
	t, err := time.Parse(timeLayout, ref)
	if err != nil {
		return "", err
	}
	if resetDay < 1 || resetDay > 31 {
		return "", errors.New("invalid reset day")
	}
	clock, err := time.Parse("15:04:05", resetTime)
	if err != nil {
		return "", err
	}
	resetTime = clock.Format("15:04:05")
	day := clampDay(t.Year(), t.Month(), resetDay)
	cand := fmt.Sprintf("%04d-%02d-%02d %s", t.Year(), t.Month(), day, resetTime)
	if cand > ref {
		return cand, nil
	}
	return NextCycleBoundary(ref, resetDay, resetTime)
}

// PeriodStart returns the start timestamp of the current calendar month period.
func PeriodStart(ref string, anchorDay int, clock string) string {
	t, err := time.Parse(timeLayout, ref)
	if err != nil {
		return ref[:7] + "-01 00:00:00"
	}
	if anchorDay <= 0 {
		anchorDay = 1
	}
	if clock == "" {
		clock = "00:00:00"
	}
	day := clampDay(t.Year(), t.Month(), anchorDay)
	cand := fmt.Sprintf("%04d-%02d-%02d %s", t.Year(), t.Month(), day, clock)
	if cand <= ref {
		return cand
	}
	prevTotal := t.Year()*12 + int(t.Month()) - 2
	py, pm := prevTotal/12, time.Month(prevTotal%12+1)
	return fmt.Sprintf("%04d-%02d-%02d %s", py, pm, clampDay(py, pm, anchorDay), clock)
}

// DefaultTrafficJSON returns a fresh schema 1 traffic record.
func DefaultTrafficJSON() map[string]any {
	return map[string]any{
		"schema":               1,
		"accountingMultiplier": 2,
		"enabled":              true,
		"period":               map[string]any{"day": 1, "time": "00:00:00"},
		"inbounds":             map[string]any{},
	}
}

// WriteTrafficAtomic writes traffic.json atomically with mode 0600.
func (m *Manager) WriteTrafficAtomic(doc map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(m.Paths.TrafficFile), 0o700); err != nil {
		return err
	}
	return jsonx.WriteObjectAtomic(m.Paths.TrafficFile, doc, 0o600)
}

// AcquireLock acquires the traffic file flock.
func (m *Manager) AcquireLock() (*platform.FileLock, error) {
	return platform.AcquireLock(m.Paths.TrafficLock, 100, 50*time.Millisecond)
}

// InitFile ensures traffic.json exists with schema 1.
func (m *Manager) InitFile() error {
	lock, err := m.AcquireLock()
	if err != nil {
		return err
	}
	defer lock.Release()
	return m.initFileLocked()
}

func (m *Manager) initFileLocked() error {
	_ = os.MkdirAll(filepath.Dir(m.Paths.TrafficFile), 0o700)
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		if _, statErr := os.Stat(m.Paths.TrafficFile); statErr == nil {
			bak := m.Paths.TrafficFile + ".broken-" + time.Now().Format("20060102-150405")
			if data, rerr := os.ReadFile(m.Paths.TrafficFile); rerr == nil {
				_ = os.WriteFile(bak, data, 0o600)
			}
		}
		return m.WriteTrafficAtomic(DefaultTrafficJSON())
	}
	if _, ok := jsonx.Int(doc, "schema"); !ok {
		doc["schema"] = 1
	}
	doc["enabled"] = true
	if jsonx.Map(doc, "period") == nil {
		doc["period"] = map[string]any{"day": 1, "time": "00:00:00"}
	}
	jsonx.EnsureMap(doc, "inbounds")
	delete(doc, "limitsEnabled")
	for _, raw := range jsonx.Map(doc, "inbounds") {
		if im, ok := raw.(map[string]any); ok {
			delete(im, "limit")
		}
	}
	return m.WriteTrafficAtomic(doc)
}

// IsEnabled reports whether traffic.json exists and has enabled == true.
func (m *Manager) IsEnabled() bool {
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	return err == nil && jsonx.Bool(doc, "enabled")
}

// normalizeLimitClock repairs old single-digit hours before comparing or
// displaying timestamps. A boundary before creation was never a real reset.
func normalizeLimitClock(lim map[string]any) {
	if lim == nil {
		return
	}
	raw := jsonx.String(lim, "anchorTime")
	if len(raw) == 7 {
		if clock, err := time.Parse("15:04:05", raw); err == nil {
			lim["anchorTime"] = clock.Format("15:04:05")
		}
	}
	end := jsonx.String(lim, "cycleEnd")
	if len(end) != 18 {
		return
	}
	parsed, err := time.Parse(timeLayout, end)
	if err != nil {
		return
	}
	end = parsed.Format(timeLayout)
	start := jsonx.String(lim, "cycleStart")
	if end <= start {
		day, _ := jsonx.Int(lim, "anchorDay")
		if day == 0 {
			day, _ = jsonx.Int(lim, "resetDay")
		}
		if corrected, err := FirstCycleEnd(start, day, jsonx.String(lim, "anchorTime")); err == nil {
			end = corrected
		}
	}
	lim["cycleEnd"] = end
}

// UpdateSamples updates user counters, rolls expired quota cycles, and persists traffic.json.
func (m *Manager) UpdateSamples(samples map[string]Sample, epoch string) error {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		return err
	}
	now := m.Now()
	periodStart := defaultStart(doc, now)
	inventory := m.Inventory(cfg)
	inboundsMap := jsonx.EnsureMap(doc, "inbounds")

	// Roll expired quota cycles.
	lastCollected := jsonx.String(doc, "userLastCollectedAt")
	warnCrossed := false
	for _, rawInb := range inboundsMap {
		im, ok := rawInb.(map[string]any)
		if !ok {
			continue
		}
		for _, rawU := range jsonx.Map(im, "users") {
			u, ok := rawU.(map[string]any)
			if !ok {
				continue
			}
			lim := jsonx.Map(u, "limit")
			if lim == nil || !jsonx.Bool(lim, "enabled") {
				continue
			}
			normalizeLimitClock(lim)
			end := jsonx.String(lim, "cycleEnd")
			if end == "" || now < end {
				continue
			}
			if lastCollected != "" && lastCollected < end {
				warnCrossed = true
			}
			anchorDay, _ := jsonx.Int(lim, "anchorDay")
			if anchorDay == 0 {
				anchorDay, _ = jsonx.Int(lim, "resetDay")
			}
			anchorTime := jsonx.String(lim, "anchorTime")
			start := jsonx.String(lim, "cycleStart")
			used, _ := jsonx.Int64(lim, "usedBytes")
			for now >= end {
				nextEnd, err := NextCycleBoundary(end, anchorDay, anchorTime)
				if err != nil {
					return err
				}
				start = end
				end = nextEnd
				used = 0
			}
			if jsonx.String(lim, "cycleStart") != start && lastCollected != "" {
				lim["lastCycleEstimate"] = map[string]any{"from": lastCollected, "to": now}
			}
			lim["cycleStart"] = start
			lim["cycleEnd"] = end
			lim["usedBytes"] = used
		}
	}
	if warnCrossed {
		m.Term.Warn("用户采集跨越额度周期边界，边界之间的增量只能按本次采集周期估算。")
	}

	// Move user records for manually renamed inbounds using globally unique non-scoped IDs.
	for _, c := range inventory {
		if c.StatID != "" || c.Ambiguous {
			continue
		}
		curUsers := jsonx.Map(jsonx.Map(inboundsMap, c.Tag), "users")
		if curUsers != nil && curUsers[c.ID] != nil {
			continue
		}
		var oldTags []string
		for tag, raw := range inboundsMap {
			if tag == c.Tag {
				continue
			}
			if im, ok := raw.(map[string]any); ok {
				if u := jsonx.Map(im, "users"); u != nil && u[c.ID] != nil {
					oldTags = append(oldTags, tag)
				}
			}
		}
		if len(oldTags) == 1 {
			oldUsers := jsonx.Map(jsonx.Map(inboundsMap, oldTags[0]), "users")
			jsonx.EnsureMap(jsonx.EnsureMap(inboundsMap, c.Tag), "users")[c.ID] = oldUsers[c.ID]
			delete(oldUsers, c.ID)
		}
	}

	// Prune deleted users from active inbounds.
	members := map[string]map[string]bool{}
	for _, c := range inventory {
		if members[c.Tag] == nil {
			members[c.Tag] = map[string]bool{}
		}
		members[c.Tag][c.ID] = true
	}
	for _, rawInb := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := rawInb.(map[string]any)
		if !ok || m.Protocols.ActiveUserModel(inb) == protocol.UserModelNone {
			continue
		}
		tag := jsonx.String(inb, "tag")
		users := jsonx.Map(jsonx.Map(inboundsMap, tag), "users")
		for id := range users {
			if !members[tag][id] {
				delete(users, id)
			}
		}
	}

	// Apply counter deltas (accountingMultiplier = 2 estimates both network legs).
	for _, c := range inventory {
		users := jsonx.EnsureMap(jsonx.EnsureMap(inboundsMap, c.Tag), "users")
		u := jsonx.EnsureMap(users, c.ID)
		u["label"] = c.Label
		sampleKey := c.ID
		if c.StatID != "" {
			sampleKey = c.StatID
		}
		samp, hasSamp := samples[sampleKey]
		if c.Ambiguous {
			u["samplingBlocked"] = true
			if hasSamp {
				last := jsonx.Map(u, "last")
				oldUp, _ := jsonx.Int64(last, "uplink")
				oldDown, _ := jsonx.Int64(last, "downlink")
				if samp.HasUp {
					oldUp = samp.Uplink
				}
				if samp.HasDown {
					oldDown = samp.Downlink
				}
				u["last"] = map[string]any{"epoch": epoch, "uplink": oldUp, "downlink": oldDown}
			}
			continue
		}
		last := jsonx.Map(u, "last")
		same := jsonx.String(last, "epoch") == epoch
		blocked := jsonx.Bool(u, "samplingBlocked") && (same || c.StatID == "")
		var oldUp, oldDown int64
		if same {
			oldUp, _ = jsonx.Int64(last, "uplink")
			oldDown, _ = jsonx.Int64(last, "downlink")
		}
		var deltaUp, deltaDown int64
		if !blocked && samp.HasUp {
			if same && samp.Uplink >= oldUp {
				deltaUp = samp.Uplink - oldUp
			} else {
				deltaUp = samp.Uplink
			}
		}
		if !blocked && samp.HasDown {
			if same && samp.Downlink >= oldDown {
				deltaDown = samp.Downlink - oldDown
			} else {
				deltaDown = samp.Downlink
			}
		}
		upTotal, _ := jsonx.Int64(u, "uplinkBytes")
		downTotal, _ := jsonx.Int64(u, "downlinkBytes")
		u["uplinkBytes"] = upTotal + deltaUp
		u["downlinkBytes"] = downTotal + deltaDown

		month := cycleUsage(u, periodStart)
		added := 2*deltaUp + 2*deltaDown
		u["cycles"] = map[string]any{periodStart: month + added}
		if lim := jsonx.Map(u, "limit"); lim != nil && jsonx.Bool(lim, "enabled") {
			used, _ := jsonx.Int64(lim, "usedBytes")
			lim["usedBytes"] = used + added
		}
		u["accountingMultiplier"] = 2
		nextUp, nextDown := oldUp, oldDown
		if samp.HasUp {
			nextUp = samp.Uplink
		}
		if samp.HasDown {
			nextDown = samp.Downlink
		}
		u["last"] = map[string]any{"epoch": epoch, "uplink": nextUp, "downlink": nextDown}
		delete(u, "samplingBlocked")
	}

	doc["userLastCollectedAt"] = now
	doc["userCoreEpoch"] = epoch
	return m.WriteTrafficAtomic(doc)
}

// CollectLocked samples StatsService while TRAFFIC_LOCK is already held.
func (m *Manager) CollectLocked() error {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	addr := ""
	if jsonx.Bool(jsonx.Map(cfg, "xrayctlUserStats"), "enabled") {
		addr = jsonx.String(jsonx.Map(cfg, "api"), "listen")
	}
	if addr == "" {
		if !m.ManagedConfig() {
			return nil
		}
		return errors.New("用户统计 API 未配置，无法取得用户流量。")
	}
	before, err := m.CoreEpoch()
	if err != nil {
		if m.Platform.ServiceIsStopped("") {
			return nil
		}
		return fmt.Errorf("无法确定 Xray 进程身份，用户流量采集已跳过：%w", err)
	}
	samples, err := m.ReadSamples(addr)
	if err != nil {
		return fmt.Errorf("Xray 用户统计 API 不可用，本次保留已有用户流量及限制：%w", err)
	}
	after, err := m.CoreEpoch()
	if err != nil || before != after {
		return errors.New("采集期间 Xray 已重启，本次用户流量采集已跳过。")
	}
	return m.UpdateSamples(samples, before)
}

// CollectSerialized acquires the traffic lock and runs CollectLocked.
func (m *Manager) CollectSerialized() error {
	if _, err := os.Stat(m.Paths.TrafficFile); err != nil {
		return nil
	}
	lock, err := m.AcquireLock()
	if err != nil {
		return err
	}
	defer lock.Release()
	return m.CollectLocked()
}

// BuildLimitConfig computes the candidate Xray config with xrayctl-user-limit:* blackhole rules.
func BuildLimitConfig(cfg, trafficDoc map[string]any, inventory []InventoryItem) map[string]any {
	out := jsonx.Clone(cfg)
	var limitRules []any
	for _, c := range inventory {
		if c.Ambiguous {
			continue
		}
		lim := jsonx.MapAt(trafficDoc, "inbounds", c.Tag, "users", c.ID, "limit")
		if lim == nil || !jsonx.Bool(lim, "enabled") {
			continue
		}
		quota, _ := jsonx.Int64(lim, "quotaBytes")
		used, _ := jsonx.Int64(lim, "usedBytes")
		if quota > 0 && used >= quota {
			rtID := c.ID
			if c.StatID != "" {
				rtID = c.StatID
			}
			limitRules = append(limitRules, map[string]any{
				"type":        "field",
				"ruleTag":     userLimitPrefix + rtID,
				"inboundTag":  []any{c.Tag},
				"user":        []any{c.ID},
				"outboundTag": denyOutboundTag,
			})
		}
	}
	routing := jsonx.EnsureMap(out, "routing")
	var kept []any
	for _, raw := range jsonx.Slice(routing, "rules") {
		if r, ok := raw.(map[string]any); ok && strings.HasPrefix(jsonx.String(r, "ruleTag"), userLimitPrefix) {
			continue
		}
		kept = append(kept, raw)
	}
	routing["rules"] = append(limitRules, kept...)
	if len(limitRules) > 0 {
		if _, deny := jsonx.FindOutbound(out, denyOutboundTag); deny == nil {
			out["outbounds"] = append(jsonx.Slice(out, "outbounds"), map[string]any{"protocol": "blackhole", "tag": denyOutboundTag})
		}
	}
	return out
}

// Reconcile synchronizes quota ban rules against traffic.json.
func (m *Manager) Reconcile(sampled bool) error {
	if !m.ManagedConfig() {
		return nil
	}
	if _, err := os.Stat(m.Paths.TrafficFile); err != nil {
		return nil
	}
	lock, err := m.AcquireLock()
	if err != nil {
		return err
	}
	defer lock.Release()
	m.Store.TrafficLockHeld = true
	m.Store.UserStatsReconciling = true
	defer func() {
		m.Store.TrafficLockHeld = false
		m.Store.UserStatsReconciling = false
	}()

	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	if _, inb := jsonx.FindInbound(cfg, denyOutboundTag); inb != nil {
		return errors.New("用户额度的保留出站标签已被占用。")
	}
	if _, out := jsonx.FindOutbound(cfg, denyOutboundTag); out != nil && jsonx.String(out, "protocol") != "blackhole" {
		return errors.New("用户额度的保留出站标签已被占用。")
	}
	addr := jsonx.String(jsonx.Map(cfg, "api"), "listen")
	prepared, err := m.PrepareConfig(cfg, addr)
	if err != nil {
		return err
	}
	tDoc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		return err
	}
	inv := m.Inventory(prepared)
	cand := BuildLimitConfig(prepared, tDoc, inv)
	if !jsonx.Equal(cfg, cand) && !sampled && m.Platform.ServiceIsActive("") {
		if err := m.CollectLocked(); err == nil {
			tDoc, _ = jsonx.ReadObject(m.Paths.TrafficFile)
			cand = BuildLimitConfig(prepared, tDoc, inv)
		} else {
			m.Term.Warn("重启前未能采集用户流量，该间隔可能丢失。")
		}
	}
	if !jsonx.Equal(cfg, cand) {
		return m.Store.Commit(cand, nil)
	}
	return nil
}

// Enable configures StatsService in config.json and installs the collector timer/service.
func (m *Manager) Enable(collect bool) error {
	return m.enable(collect, true)
}

func (m *Manager) enable(collect, installCollector bool) error {
	if err := m.Store.EnsureConfig(); err != nil {
		return err
	}
	if !m.Store.XrayInstalled() {
		return errors.New("Xray 尚未安装，请先自行安装 Xray")
	}
	prevInit := m.initializing
	m.initializing = true
	defer func() { m.initializing = prevInit }()
	// Publish the stats configuration before starting the OpenRC watcher.
	// It collects immediately and must never restart its own supervisor.
	if installCollector {
		if err := m.InitFile(); err != nil {
			return err
		}
	}
	if err := m.enableStatsConfig(); err != nil {
		return err
	}
	if installCollector {
		if err := m.installCollector(); err != nil {
			return err
		}
	}
	if collect {
		if err := m.CollectSerialized(); err != nil {
			return fmt.Errorf("用户统计已配置，但当前无法读取 Xray API：%w", err)
		}
	}
	return nil
}

func (m *Manager) enableStatsConfig() error {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	addr := jsonx.String(jsonx.Map(cfg, "api"), "listen")
	if addr == "" {
		addr, err = m.ChooseAddress(cfg)
		if err != nil {
			return err
		}
	}
	prepared, err := m.PrepareConfig(cfg, addr)
	if err != nil {
		return err
	}
	if !jsonx.Equal(cfg, prepared) {
		if err := m.Store.Commit(prepared, nil); err != nil {
			return err
		}
	}
	return nil
}

// ForgetInbound deletes user traffic records for tag.
func (m *Manager) ForgetInbound(tag string) error {
	if _, err := os.Stat(m.Paths.TrafficFile); err != nil {
		return nil
	}
	lock, err := m.AcquireLock()
	if err != nil {
		return err
	}
	defer lock.Release()
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		return err
	}
	if im := jsonx.Map(jsonx.Map(doc, "inbounds"), tag); im != nil {
		delete(im, "users")
	}
	return m.WriteTrafficAtomic(doc)
}

// ForgetClient deletes a single user's traffic record.
func (m *Manager) ForgetClient(tag, id string) error {
	if id == "" {
		return nil
	}
	if _, err := os.Stat(m.Paths.TrafficFile); err != nil {
		return nil
	}
	lock, err := m.AcquireLock()
	if err != nil {
		return err
	}
	defer lock.Release()
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		return err
	}
	if users := jsonx.Map(jsonx.Map(jsonx.Map(doc, "inbounds"), tag), "users"); users != nil {
		delete(users, id)
	}
	return m.WriteTrafficAtomic(doc)
}

// RenameRecords merges oldTag traffic records into newTag (caller may hold lock).
func (m *Manager) RenameRecordsLocked(oldTag, newTag string) error {
	if _, err := os.Stat(m.Paths.TrafficFile); err != nil {
		return nil
	}
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		return err
	}
	inbounds := jsonx.EnsureMap(doc, "inbounds")
	src := jsonx.Map(inbounds, oldTag)
	if src == nil {
		return nil
	}
	dst := jsonx.EnsureMap(inbounds, newTag)
	dstUsers := jsonx.EnsureMap(dst, "users")
	for k, v := range jsonx.Map(src, "users") {
		dstUsers[k] = v
	}
	for _, field := range []string{"daily", "cycles"} {
		dstMap := jsonx.EnsureMap(dst, field)
		for k, v := range jsonx.Map(src, field) {
			cur, _ := jsonx.Int64(dstMap, k)
			add, _ := jsonx.ToInt64(v)
			dstMap[k] = cur + add
		}
	}
	dst["deleted"] = false
	delete(inbounds, oldTag)
	return m.WriteTrafficAtomic(doc)
}

// RenameRecords locks and calls RenameRecordsLocked.
func (m *Manager) RenameRecords(oldTag, newTag string) error {
	if _, err := os.Stat(m.Paths.TrafficFile); err != nil {
		return nil
	}
	if err := m.InitFile(); err != nil {
		return err
	}
	lock, err := m.AcquireLock()
	if err != nil {
		return err
	}
	defer lock.Release()
	return m.RenameRecordsLocked(oldTag, newTag)
}

// RenameClientRecordLocked moves a user record within tag (for account-model renames).
func (m *Manager) RenameClientRecordLocked(tag, oldID, newID string) error {
	if oldID == "" || newID == "" || oldID == newID {
		return nil
	}
	if _, err := os.Stat(m.Paths.TrafficFile); err != nil {
		return nil
	}
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		return err
	}
	users := jsonx.Map(jsonx.Map(jsonx.Map(doc, "inbounds"), tag), "users")
	if users == nil || users[oldID] == nil {
		return nil
	}
	rec := jsonx.Clone(users[oldID].(map[string]any))
	rec["label"] = newID
	users[newID] = rec
	delete(users, oldID)
	return m.WriteTrafficAtomic(doc)
}

// CheckRenameCollision returns an error if renaming oldLabel -> newLabel collides with historical traffic.
func (m *Manager) CheckRenameCollision(tag, oldLabel, newLabel string, scoped bool) error {
	if oldLabel == newLabel {
		return nil
	}
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		return nil
	}
	if scoped {
		if users := jsonx.Map(jsonx.Map(jsonx.Map(doc, "inbounds"), tag), "users"); users != nil && users[newLabel] != nil {
			return errors.New("目标用户名已有历史流量记录，无法安全合并；请先清理该旧账号记录。")
		}
		return nil
	}
	for _, raw := range jsonx.Map(doc, "inbounds") {
		if im, ok := raw.(map[string]any); ok {
			if users := jsonx.Map(im, "users"); users != nil && users[newLabel] != nil {
				return errors.New("目标用户名已有历史流量记录，无法安全合并；请先清理该旧账号记录。")
			}
		}
	}
	return nil
}

// MigrateRenamed handles State.Store TrafficMigrateRenamed callbacks generically.
func (m *Manager) MigrateRenamed(mutatorName, a1, a2, a3, a4 string) error {
	switch mutatorName {
	case "inbound_rename":
		return m.RenameRecordsLocked(a1, a2)
	case "user_template_identity":
		if m.Protocols.BaseUserModel(a4) == protocol.UserModelAccounts {
			return m.RenameClientRecordLocked(a1, a2, a3)
		}
	}
	return nil
}

// UserID returns the internal StatsService ID for tag/label.
func (m *Manager) UserID(cfg map[string]any, tag, label string) string {
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return ""
	}
	for _, u := range m.Protocols.ExtractUsers(inb) {
		if u.Label == label {
			return u.ID
		}
	}
	return ""
}

// SelectUser resolves an eligible inbound and user, checking ambiguity.
func (m *Manager) SelectUser(tag, label string) (string, string, error) {
	if tag == "" && m.SelectInbound != nil {
		var err error
		tag, err = m.SelectInbound()
		if err != nil {
			return "", "", err
		}
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return "", "", err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return "", "", fmt.Errorf("找不到入站：%s", tag)
	}
	if !m.Protocols.HasAuthUsers(inb) {
		msg := "该协议不支持按账号统计。"
		if p, ok := m.Protocols.Get(jsonx.String(inb, "protocol")); ok && p.Capabilities().StatsIneligibleMsg != "" {
			msg = p.Capabilities().StatsIneligibleMsg
		}
		return "", "", errors.New(msg)
	}
	if label == "" && m.SelectClient != nil {
		label, err = m.SelectClient(tag)
		if err != nil {
			return "", "", err
		}
	}
	if m.LabelExists != nil && !m.LabelExists(tag, label) {
		return "", "", fmt.Errorf("找不到用户：%s", label)
	}
	for _, item := range m.Inventory(cfg) {
		if item.Tag == tag && item.Label == label && item.Ambiguous {
			return "", "", errors.New("账号名称在多个入站重复，Xray 汇总同名账号流量，无法安全设置独立额度；请先重命名其中一个账号。")
		}
	}
	return tag, label, nil
}

// ParseQuotaBytes converts GB string to bytes.
func ParseQuotaBytes(gbStr string) (int64, error) {
	val, err := strconv.ParseFloat(strings.TrimSpace(gbStr), 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
		return 0, errors.New("流量额度无效。")
	}
	bytes := int64(math.Round(val * 1073741824))
	if bytes <= 0 {
		return 0, errors.New("流量额度无效。")
	}
	return bytes, nil
}

// SetUserLimit sets or updates a monthly quota for tag/label.
func (m *Manager) SetUserLimit(tag, label, quotaGB, resetDayStr, resetTime string) error {
	if !m.ManagedConfig() {
		err := m.Enable(false)
		if err != nil {
			return err
		}
	}
	tag, label, err := m.SelectUser(tag, label)
	if err != nil {
		return err
	}
	cfg, _ := m.Store.ReadConfig()
	id := m.UserID(cfg, tag, label)
	if id == "" {
		return errors.New("无法解析用户统计标识。")
	}
	if quotaGB == "" {
		m.Term.Info(fmt.Sprintf("设置用户额度：%s / %s", tag, label))
	}
	for quotaGB == "" {
		val, err := m.Term.ReadLine("  每月流量额度（GB）: ")
		if err != nil {
			return err
		}
		if _, err := ParseQuotaBytes(val); err == nil {
			quotaGB = val
			break
		}
		m.Term.Warn("请输入大于 0 的数字。")
	}
	quota, err := ParseQuotaBytes(quotaGB)
	if err != nil {
		return err
	}
	tDoc := jsonx.ReadObjectOrEmpty(m.Paths.TrafficFile)
	existingLim := jsonx.MapAt(tDoc, "inbounds", tag, "users", id, "limit")
	existing := existingLim != nil && jsonx.Bool(existingLim, "enabled")
	oldDay, oldTime := DefaultPeriod(tDoc)
	if existing {
		oldDay, _ = jsonx.Int(existingLim, "anchorDay")
		normalizeLimitClock(existingLim)
		if clock, err := time.Parse("15:04:05", jsonx.String(existingLim, "anchorTime")); err == nil {
			oldTime = clock.Format("15:04:05")
		}
	}
	resetDay, anchorTime, err := m.resetSchedule(oldDay, oldTime, resetDayStr, resetTime, m.Term.IsTTY)
	if err != nil {
		return err
	}
	if _, err := os.Stat(m.Paths.TrafficFile); err != nil {
		if err := m.InitFile(); err != nil {
			return err
		}
	}
	now := m.Now()
	cycleEnd, err := FirstCycleEnd(now, resetDay, anchorTime)
	if err != nil {
		return err
	}
	lock, err := m.AcquireLock()
	if err != nil {
		return err
	}
	sampled := false
	if !existing {
		if err := m.CollectLocked(); err != nil {
			lock.Release()
			return fmt.Errorf("无法取得当前用户流量，未创建额度：%w", err)
		}
		sampled = true
	}
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		lock.Release()
		return err
	}
	u := jsonx.EnsureMap(jsonx.EnsureMap(jsonx.EnsureMap(jsonx.EnsureMap(doc, "inbounds"), tag), "users"), id)
	u["label"] = label
	monthKey := defaultStart(doc, now)
	monthUsed, _ := jsonx.Int64(jsonx.Map(u, "cycles"), monthKey)
	oldLim := jsonx.Map(u, "limit")
	var newLim map[string]any
	if oldLim != nil && jsonx.Bool(oldLim, "enabled") {
		normalizeLimitClock(oldLim)
		newLim = jsonx.Clone(oldLim)
		prevDay, _ := jsonx.Int(oldLim, "anchorDay")
		if prevDay == resetDay && jsonx.String(oldLim, "anchorTime") == anchorTime {
			if ce := jsonx.String(oldLim, "cycleEnd"); ce != "" {
				cycleEnd = ce
			}
		}
	} else {
		newLim = map[string]any{"cycleStart": now, "usedBytes": monthUsed}
	}
	newLim["enabled"] = true
	newLim["quotaBytes"] = quota
	newLim["resetDay"] = resetDay
	newLim["anchorDay"] = resetDay
	newLim["anchorTime"] = anchorTime
	newLim["cycleEnd"] = cycleEnd
	u["limit"] = newLim
	err = m.WriteTrafficAtomic(doc)
	lock.Release()
	if err != nil {
		return err
	}
	if err := m.Reconcile(sampled); err != nil {
		return fmt.Errorf("用户额度已保存，但封禁规则暂未同步：%w", err)
	}
	m.Term.Info(fmt.Sprintf("已设置 %s / %s 的用户额度，已用流量保留。", tag, label))
	return nil
}

// RemoveUserLimit removes a user's quota and re-syncs ban rules.
func (m *Manager) RemoveUserLimit(tag, label string, assumeYes bool) error {
	if !m.ManagedConfig() {
		return errors.New("用户流量统计尚未配置。")
	}
	tag, label, err := m.SelectUser(tag, label)
	if err != nil {
		return err
	}
	cfg, _ := m.Store.ReadConfig()
	id := m.UserID(cfg, tag, label)
	tDoc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil || !jsonx.Bool(jsonx.MapAt(tDoc, "inbounds", tag, "users", id, "limit"), "enabled") {
		return errors.New("该用户没有流量额度。")
	}
	if !assumeYes {
		ok, err := m.Term.Confirm(fmt.Sprintf("取消 %s / %s 的用户额度？", tag, label), true)
		if err != nil {
			return err
		}
		if !ok {
			m.Term.Info("已取消。")
			return nil
		}
	}
	lock, err := m.AcquireLock()
	if err != nil {
		return err
	}
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err == nil {
		if u := jsonx.MapAt(doc, "inbounds", tag, "users", id); u != nil {
			delete(u, "limit")
		}
		err = m.WriteTrafficAtomic(doc)
	}
	lock.Release()
	if err != nil {
		return err
	}
	if err := m.Reconcile(false); err != nil {
		return fmt.Errorf("额度已取消，但封禁规则暂未同步：%w", err)
	}
	m.Term.Info(fmt.Sprintf("已取消 %s / %s 的用户额度。", tag, label))
	return nil
}

// ResetUser zeroes a user's counters and current cycle usage after taking a fresh baseline.
func (m *Manager) ResetUser(tag, label string, assumeYes bool) error {
	if !m.ManagedConfig() {
		return errors.New("用户流量统计尚未配置。")
	}
	tag, label, err := m.SelectUser(tag, label)
	if err != nil {
		return err
	}
	cfg, _ := m.Store.ReadConfig()
	id := m.UserID(cfg, tag, label)
	if !assumeYes {
		ok, err := m.Term.Confirm(fmt.Sprintf("清零 %s / %s 的用户流量和当前额度周期？", tag, label), true)
		if err != nil {
			return err
		}
		if !ok {
			m.Term.Info("已取消。")
			return nil
		}
	}
	lock, err := m.AcquireLock()
	if err != nil {
		return err
	}
	if err := m.CollectLocked(); err != nil {
		lock.Release()
		return fmt.Errorf("未能取得最新流量计数，未清零：%w", err)
	}
	now := m.Now()
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err == nil {
		u := jsonx.EnsureMap(jsonx.EnsureMap(jsonx.EnsureMap(jsonx.EnsureMap(doc, "inbounds"), tag), "users"), id)
		u["uplinkBytes"] = 0
		u["downlinkBytes"] = 0
		u["cycles"] = map[string]any{}
		if lim := jsonx.Map(u, "limit"); lim != nil && jsonx.Bool(lim, "enabled") {
			day, _ := jsonx.Int(lim, "anchorDay")
			t := jsonx.String(lim, "anchorTime")
			if end, ferr := FirstCycleEnd(now, day, t); ferr == nil {
				lim["usedBytes"] = 0
				lim["cycleStart"] = now
				lim["cycleEnd"] = end
			}
		}
		err = m.WriteTrafficAtomic(doc)
	}
	lock.Release()
	if err != nil {
		return err
	}
	if err := m.Reconcile(true); err != nil {
		return fmt.Errorf("流量已清零，但封禁规则暂未同步：%w", err)
	}
	m.Term.Info(fmt.Sprintf("已清零 %s / %s 的用户流量。", tag, label))
	return nil
}

// ShowUsers renders per-inbound user traffic and quota progress bars.
func (m *Manager) ShowUsers(filterTag string) error {
	m.Term.Heading("流量限制")
	return m.ShowUsersBody(filterTag)
}

// ShowUsersBody renders per-inbound user traffic and quota progress bars without a top Heading.
func (m *Manager) ShowUsersBody(filterTag string) error {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		m.Term.Info("用户流量统计尚未配置。")
		return nil
	}
	tDoc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		m.Term.Info("用户流量统计尚未配置。")
		return nil
	}
	periodStart := defaultStart(tDoc, m.Now())
	inventory := m.Inventory(cfg)
	conflicts := map[string]map[string]bool{}
	for _, c := range inventory {
		if conflicts[c.Tag] == nil {
			conflicts[c.Tag] = map[string]bool{}
		}
		conflicts[c.Tag][c.ID] = c.Ambiguous
	}
	managed := m.ManagedConfig()
	normal := m.Term.Badge("ok", "正常")
	conflict := m.Term.Badge("warn", "冲突")
	exceeded := m.Term.Badge("err", "超额")

	shown := false
	for _, rawInb := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := rawInb.(map[string]any)
		if !ok {
			continue
		}
		tag := jsonx.String(inb, "tag")
		if filterTag != "" && tag != filterTag {
			continue
		}
		shown = true
		_, _ = fmt.Fprintf(m.Term.Out, "\n  ▸ %s\n", tag)
		_, _ = fmt.Fprintf(m.Term.Out, "  %s  %s / %s  %s  占用\n",
			ui.PadRight("用户名称", 12), ui.PadLeft("已用流量", 10), ui.PadRight("月度额度", 10), ui.PadRight("状态", 8))

		users := m.Protocols.ExtractUsers(inb)
		if len(users) == 0 {
			if m.Protocols.BaseUserModel(jsonx.String(inb, "protocol")) == protocol.UserModelAccounts {
				_, _ = fmt.Fprintln(m.Term.Out, "  ○ 此入站没有可统计的认证账号")
			} else {
				_, _ = fmt.Fprintln(m.Term.Out, "  ○ 此入站暂不支持按用户统计")
			}
			continue
		}
		for _, u := range users {
			stateObj := jsonx.MapAt(tDoc, "inbounds", tag, "users", u.ID)
			lim := jsonx.Map(stateObj, "limit")
			cycleBytes, _ := jsonx.Int64(jsonx.Map(stateObj, "cycles"), periodStart)
			usedBytes, _ := jsonx.Int64(lim, "usedBytes")
			quotaBytes, _ := jsonx.Int64(lim, "quotaBytes")
			enabled := lim != nil && jsonx.Bool(lim, "enabled")
			ambig := conflicts[tag][u.ID]

			usedStr := "未统计"
			quotaStr := "∞"
			statusDisp := normal
			bar := "不限额度"
			if enabled && quotaBytes > 0 {
				if !ambig {
					if usedBytes >= quotaBytes {
						statusDisp = exceeded
					}
					bar = ui.RenderProgressBar(usedBytes, quotaBytes)
				}
				quotaStr = ui.FormatBytes(quotaBytes)
				cycleBytes = usedBytes
			}
			if ambig {
				usedStr = "统计冲突"
				statusDisp = conflict
			} else if managed {
				usedStr = ui.FormatBytes(cycleBytes)
			}
			_, _ = fmt.Fprintf(m.Term.Out, "  %s  %s / %s  %s  %s\n",
				ui.ClipCell(u.Label, 12), ui.PadLeft(usedStr, 10), ui.PadRight(quotaStr, 10), ui.PadRight(statusDisp, 8), bar)
		}
	}
	if !shown {
		m.Term.Info("没有可显示的入站。")
	}
	return nil
}

// UserLimitCount returns the total number of users with active quotas.
func (m *Manager) UserLimitCount() int {
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		return 0
	}
	count := 0
	for _, rawInb := range jsonx.Map(doc, "inbounds") {
		im, ok := rawInb.(map[string]any)
		if !ok {
			continue
		}
		for _, rawU := range jsonx.Map(im, "users") {
			if u, ok := rawU.(map[string]any); ok && jsonx.Bool(jsonx.Map(u, "limit"), "enabled") {
				count++
			}
		}
	}
	return count
}

// Collect runs auto-init (when legacy install has users) + serialized collect + reconcile.
func (m *Manager) Collect() error {
	if !m.IsEnabled() {
		return nil
	}
	if !m.initializing && !m.ManagedConfig() {
		if cfg, err := m.Store.ReadConfig(); err == nil && m.HasClients(cfg) {
			if err := m.enable(false, false); err != nil {
				m.Term.Warn("用户统计尚未自动启用，后台会继续重试。")
			}
		}
	}
	if err := m.CollectSerialized(); err != nil {
		if ui.IsReported(err) {
			return err
		}
		return fmt.Errorf("流量采集未完成，现有累计记录已尽量保留：%w", err)
	}
	if err := m.Reconcile(true); err != nil {
		if ui.IsReported(err) {
			return err
		}
		return fmt.Errorf("用户额度规则暂未同步，将在下次采集时重试：%w", err)
	}
	return nil
}

// Refresh ensures runtime is ready and triggers one collection pass.
func (m *Manager) Refresh() error {
	if !m.IsEnabled() {
		if err := m.RuntimeEnsure(); err != nil {
			return err
		}
	}
	return m.Collect()
}

// SystemdWritePaths computes sorted unique ReadWritePaths for the collector sandbox.
func (m *Manager) SystemdWritePaths() (string, error) {
	candidates := []string{
		filepath.Dir(m.Paths.TrafficFile),
		filepath.Dir(m.Paths.TrafficLock),
		filepath.Dir(m.Paths.LockFile),
		filepath.Dir(m.Paths.ConfigFile),
		filepath.Dir(m.Paths.MetaFile),
		m.Paths.LogDir,
	}
	if cfg, err := m.Store.ReadConfig(); err == nil {
		logObj := jsonx.Map(cfg, "log")
		for _, k := range []string{"access", "error"} {
			p := jsonx.String(logObj, k)
			if p == "" || p == "none" || strings.HasPrefix(p, "/dev/") {
				continue
			}
			if !strings.HasPrefix(p, "/") {
				return "", fmt.Errorf("采集服务要求日志使用绝对路径：%s", p)
			}
			candidates = append(candidates, filepath.Dir(p))
		}
	}
	seen := map[string]bool{}
	var paths []string
	for _, p := range candidates {
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		}
		if p == "" || p == "/" || !strings.HasPrefix(p, "/") {
			return "", fmt.Errorf("采集服务写入目录无效或范围过大：%s", p)
		}
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	var quoted []string
	for _, p := range paths {
		if p == m.Paths.LogDir {
			if _, err := os.Stat(p); err != nil {
				p = "-" + p
			}
		}
		p = strings.ReplaceAll(p, `\`, `\\`)
		p = strings.ReplaceAll(p, `"`, `\"`)
		p = strings.ReplaceAll(p, `%`, `%%`)
		quoted = append(quoted, `"`+p+`"`)
	}
	return strings.Join(quoted, " "), nil
}

// TimerInstall installs the systemd timer/service or OpenRC supervise-daemon collector.
func (m *Manager) TimerInstall() error {
	if _, err := os.Stat(m.Paths.QuickCommand); err != nil && m.InstallQuick != nil {
		_ = m.InstallQuick()
	}
	switch m.Platform.DetectInitSystem() {
	case platform.InitSystemd:
		wp, err := m.SystemdWritePaths()
		if err != nil {
			return err
		}
		svcPath := m.Paths.TrafficSystemdService()
		timerPath := m.Paths.TrafficSystemdTimer()
		_ = os.MkdirAll(filepath.Dir(svcPath), 0o755)
		svc := fmt.Sprintf(`[Unit]
Description=Collect xrayctl user traffic and enforce quotas
After=network-online.target

[Service]
Type=oneshot
ExecStart=%s internal-traffic-collect
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=%s
`, m.Paths.QuickCommand, wp)
		timer := `[Unit]
Description=Collect xrayctl traffic every minute

[Timer]
OnBootSec=2min
OnActiveSec=1min
OnUnitInactiveSec=1min
AccuracySec=1s
RandomizedDelaySec=5s

[Install]
WantedBy=timers.target
`
		if err := os.WriteFile(svcPath, []byte(svc), 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(timerPath, []byte(timer), 0o644); err != nil {
			return err
		}
		m.Platform.DaemonReload()
		if err := m.Platform.ServiceEnable("xrayctl-traffic-collect.timer"); err != nil {
			return err
		}
		if err := m.Platform.ServiceRestart("xrayctl-traffic-collect.timer", true); err != nil {
			return err
		}
		_ = m.Store.MetaResourceRegister("trafficService", svcPath)
		_ = m.Store.MetaResourceRegister("trafficTimer", timerPath)
		return nil
	case platform.InitOpenRC:
		rcPath := m.Paths.TrafficOpenRCService()
		_ = os.MkdirAll(filepath.Dir(rcPath), 0o755)
		rc := fmt.Sprintf(`#!/sbin/openrc-run
name="xrayctl traffic collector"
description="Collect xrayctl user traffic and enforce quotas"
command="%s"
command_args="internal-traffic-watch"
command_user="root:root"
supervisor="supervise-daemon"
respawn_delay=3
respawn_max=0
depend() { need net; after xray; }
`, m.Paths.QuickCommand)
		if err := os.WriteFile(rcPath, []byte(rc), 0o755); err != nil {
			return err
		}
		if err := m.Platform.ServiceEnable("xrayctl-traffic-collect"); err != nil {
			return err
		}
		if err := m.Platform.ServiceRestart("xrayctl-traffic-collect", false); err != nil {
			return err
		}
		_ = m.Store.MetaResourceRegister("trafficService", rcPath)
		return nil
	default:
		return errors.New("未检测到 systemd 或 OpenRC，无法安装流量采集任务。")
	}
}

// RefreshSystemdWritePaths rewrites the collector unit only if ReadWritePaths drifted.
func (m *Manager) RefreshSystemdWritePaths() error {
	if m.Platform.DetectInitSystem() != platform.InitSystemd {
		return nil
	}
	svcPath := m.Paths.TrafficSystemdService()
	meta := m.Store.ReadMetaOrEmpty()
	if jsonx.String(jsonx.Map(meta, "managedResources"), "trafficService") != svcPath {
		return nil
	}
	data, err := os.ReadFile(svcPath)
	if err != nil {
		return nil
	}
	expected, err := m.SystemdWritePaths()
	if err != nil {
		return err
	}
	if strings.Contains(string(data), "ReadWritePaths="+expected+"\n") {
		return nil
	}
	return m.TimerInstall()
}

// TimerRemove stops and deletes collector timer/service units.
func (m *Manager) TimerRemove() {
	m.Platform.ServiceDisableNow("xrayctl-traffic-collect.timer")
	m.Platform.ServiceDisableNow("xrayctl-traffic-collect")
	_ = os.Remove(m.Paths.TrafficSystemdService())
	_ = os.Remove(m.Paths.TrafficSystemdTimer())
	_ = os.Remove(m.Paths.TrafficOpenRCService())
	m.Platform.DaemonReload()
}

// CleanupLegacyRules removes legacy kernel firewall traffic counter rules if present.
func (m *Manager) CleanupLegacyRules() error {
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		return nil
	}
	backend := jsonx.String(doc, "backend")
	if backend == "" {
		return nil
	}
	if err := m.clearLegacyBackend(backend); err != nil {
		return err
	}
	for _, k := range []string{"backend", "kernelCounters", "kernelCounterEpoch", "rulesInventory", "rulesEpoch"} {
		delete(doc, k)
	}
	return m.WriteTrafficAtomic(doc)
}

func (m *Manager) clearLegacyBackend(backend string) error {
	switch backend {
	case "nft":
		if !m.Platform.CommandExists("nft") {
			return nil
		}
		res, err := m.Platform.Run("nft", "-j", "list", "table", "inet", legacyNFTTable)
		if err != nil {
			return nil
		}
		var table struct{ Nftables []map[string]json.RawMessage }
		if err := json.Unmarshal([]byte(res.Stdout), &table); err != nil || table.Nftables == nil {
			return errors.New("无法确认旧流量表的归属")
		}
		for _, obj := range table.Nftables {
			raw, ok := obj["rule"]
			if !ok {
				continue
			}
			var rule struct{ Comment string }
			if err := json.Unmarshal(raw, &rule); err != nil || !strings.HasPrefix(rule.Comment, "xrayctl-traffic:") {
				return fmt.Errorf("nftables 表 %s 含有非 xrayctl 规则，拒绝删除。", legacyNFTTable)
			}
		}
		_, err = m.Platform.Run("nft", "delete", "table", "inet", legacyNFTTable)
		return err
	case "iptables":
		for _, cmd := range []string{"iptables", "ip6tables"} {
			if !m.Platform.CommandExists(cmd) {
				continue
			}
			for _, chain := range []string{legacyIPTInChain, legacyIPTOutChain} {
				res, err := m.Platform.Run(cmd, "-t", "filter", "-S", chain)
				if err != nil {
					continue
				}
				for _, line := range strings.Split(res.Stdout, "\n") {
					if strings.HasPrefix(line, "-A "+chain+" ") && !strings.Contains(line, "xrayctl-traffic:") {
						return errors.New("foreign iptables rules")
					}
				}
			}
			for _, pair := range [][2]string{{"INPUT", legacyIPTInChain}, {"OUTPUT", legacyIPTOutChain}} {
				for {
					if _, err := m.Platform.Run(cmd, "-t", "filter", "-C", pair[0], "-j", pair[1]); err != nil {
						break
					}
					if _, err := m.Platform.Run(cmd, "-t", "filter", "-D", pair[0], "-j", pair[1]); err != nil {
						return err
					}
				}
				_, _ = m.Platform.Run(cmd, "-t", "filter", "-F", pair[1])
				_, _ = m.Platform.Run(cmd, "-t", "filter", "-X", pair[1])
			}
		}
	}
	return nil
}

// RuntimeEnsure initializes traffic.json, cleans legacy rules, and installs the collector timer.
func (m *Manager) RuntimeEnsure() error {
	if err := m.InitFile(); err != nil {
		return err
	}
	return m.installCollector()
}

func (m *Manager) installCollector() error {
	if err := m.CleanupLegacyRules(); err != nil {
		m.Term.Warn("旧版入站统计规则未能清理，用户额度仍可使用。")
	}
	return m.TimerInstall()
}

// RuntimeStop removes collector timers and legacy firewall rules.
func (m *Manager) RuntimeStop() error {
	m.TimerRemove()
	if doc, err := jsonx.ReadObject(m.Paths.TrafficFile); err == nil {
		if b := jsonx.String(doc, "backend"); b != "" {
			return m.clearLegacyBackend(b)
		}
	}
	return nil
}

// RemoveAll tears down traffic runtime and deletes traffic.json.
func (m *Manager) RemoveAll() error {
	if err := m.RuntimeStop(); err != nil {
		return err
	}
	_ = os.Remove(m.Paths.TrafficFile)
	_ = os.Remove(filepath.Dir(m.Paths.TrafficFile))
	return nil
}

// AfterConfigChange refreshes collector write paths, renames records, collects, and prunes deleted inbounds.
func (m *Manager) AfterConfigChange(oldTag, newTag string) {
	_ = m.RefreshSystemdWritePaths()
	if _, err := os.Stat(m.Paths.TrafficFile); err != nil {
		return
	}
	if oldTag != "" && newTag != "" {
		_ = m.RenameRecords(oldTag, newTag)
	}
	if m.IsEnabled() {
		_ = m.Collect()
	}
	if oldTag != "" && newTag == "" {
		_ = m.ForgetInbound(oldTag)
	}
}

// SetUsage replaces the billed value of the currently displayed cycle.
// It leaves cumulative transfer, raw collector offsets and reset dates intact.
func (m *Manager) SetUsage(tag, label, amount string) error {
	if _, _, err := m.SelectUser(tag, label); err != nil {
		return err
	}
	raw := strings.TrimSuffix(strings.ToUpper(amount), "GB")
	var n int64
	var err error
	if raw != "0" {
		n, err = ParseQuotaBytes(raw)
		if err != nil {
			return err
		}
	}
	if !m.ManagedConfig() {
		return errors.New("用户流量统计尚未配置")
	}
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return err
	}
	id := m.UserID(cfg, tag, label)
	if id == "" {
		return errors.New("用户不存在或统计身份冲突")
	}
	if err = m.replaceUsage(tag, id, label, n); err != nil {
		return err
	}
	if err = m.Reconcile(true); err != nil {
		return fmt.Errorf("已修改用量，但封禁规则同步失败：%w", err)
	}
	m.Term.Info(fmt.Sprintf("%s / %s 本周期已用量已设为 %d 字节", tag, label, n))
	return nil
}
func (m *Manager) replaceUsage(tag, id, label string, n int64) error {
	lock, err := m.AcquireLock()
	if err != nil {
		return err
	}
	defer lock.Release()
	if err = m.CollectLocked(); err != nil {
		return fmt.Errorf("无法取得最新计数，未修改：%w", err)
	}
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		return err
	}
	u := jsonx.EnsureMap(jsonx.EnsureMap(jsonx.EnsureMap(jsonx.EnsureMap(doc, "inbounds"), tag), "users"), id)
	u["label"] = label
	u["accountingMultiplier"] = 2
	if lim := jsonx.Map(u, "limit"); jsonx.Bool(lim, "enabled") {
		lim["usedBytes"] = n
	} else {
		u["cycles"] = map[string]any{defaultStart(doc, m.Now()): n}
	}
	return m.WriteTrafficAtomic(doc)
}

// UsageSnapshot reports the same accounting period as ShowUsers without
// exposing StatsService identifiers or resetting the collector.
func (m *Manager) UsageSnapshot(tag string) ([]map[string]any, error) {
	cfg, err := m.Store.ReadConfig()
	if err != nil {
		return nil, err
	}
	doc, err := jsonx.ReadObject(m.Paths.TrafficFile)
	if err != nil {
		return nil, err
	}
	start := defaultStart(doc, m.Now())
	rows := []map[string]any{}
	for _, u := range m.Inventory(cfg) {
		if tag != "" && u.Tag != tag {
			continue
		}
		state := jsonx.MapAt(doc, "inbounds", u.Tag, "users", u.ID)
		row := map[string]any{"tag": u.Tag, "user": u.Label, "ambiguous": u.Ambiguous}
		if !u.Ambiguous {
			used := cycleUsage(state, start)
			if limit := jsonx.Map(state, "limit"); jsonx.Bool(limit, "enabled") {
				used, _ = jsonx.Int64(limit, "usedBytes")
				row["quotaBytes"] = limit["quotaBytes"]
				row["cycleEnd"] = limit["cycleEnd"]
			}
			row["usedBytes"] = used
		}
		rows = append(rows, row)
	}
	return rows, nil
}
