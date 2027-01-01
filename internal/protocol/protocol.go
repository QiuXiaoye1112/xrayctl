package protocol

import (
	"fmt"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

// UserModel classifies how an inbound stores authenticated users.
// Core modules (traffic, outbound, state, inbound) inspect ONLY UserModel
// instead of switching on concrete protocol names.
type UserModel string

const (
	UserModelNone     UserModel = "none"
	UserModelClients  UserModel = "clients"
	UserModelAccounts UserModel = "accounts"
)

// AuthUser is the protocol-agnostic representation of an authenticated user.
type AuthUser struct {
	ID              string
	Label           string
	RawID           string
	HasManagedLabel bool
	Pass            string
	Model           UserModel
	Level           int
}

// CardRow represents a single key-value display row in cards/summaries.
type CardRow struct {
	Key   string
	Value string
}

// ShareEntry represents a single shareable URI entry for a user or anonymous inbound.
type ShareEntry struct {
	Label string
	URI   string
}

// ExtraMenuItem describes a protocol-specific entry in the modify-inbound menu.
type ExtraMenuItem struct {
	// Edit optionally updates a single inbound. The menu commits changed settings.
	Edit  func(*ui.Terminal, map[string]any) (changed bool, err error)
	Group string
	Num   int
	Label string
}

// InboundSummary holds display fields extracted uniformly for tables/cards.
type InboundSummary struct {
	Tag              string
	RawProtocol      string
	ShortName        string
	DisplayName      string
	Port             int
	Listen           string
	Transport        string
	SummaryTransport string
	Security         string
	SummarySecurity  string
	UserCount        int
}

// InboundBuildResult is returned by Wizard.
type InboundBuildResult struct {
	Inbound   map[string]any
	Host      string
	PublicKey string
	MetaPatch map[string]any
}

// Capabilities describes static protocol metadata and flags.
type Capabilities struct {
	ID                    string
	DisplayName           string
	ShortName             string
	UserModel             UserModel
	CredentialField       string
	CredentialLabel       string
	DefaultNetwork        string
	SupportsStream        bool
	SupportsReality       bool
	SupportsTransportEdit bool
	ClientLabelPrompt     string
	ClientConfigLabel     string
	StatsIneligibleMsg    string
	RouteIneligibleMsg    string
}

// WizardContext supplies interactive prompts and shared services to protocol wizards
// without creating import cycles.
type WizardContext struct {
	Term                 *ui.Terminal
	TotalSteps           int
	CertDir              string
	XrayBin              string
	PromptTag            func(defaultTag string) (string, error)
	PromptIP             func(label string) (string, error)
	PromptPort           func(defaultPort int, exceptTag, listen, network string) (int, error)
	PromptClientLabel    func(tag, prompt, def, current, protocol string) (string, error)
	AccountExistsGlobal  func(label, exceptTag, exceptLabel string) bool
	PromptTLSCert        func() (cert, key, sni string, err error)
	ReportListener       func(listen string, port int)
	SuggestPortExcluding func(excluded int) (int, error)
	// Optional sidecar/extension callbacks supplied by the wiring layer.
	PromptHy2Hopping func(tag, listen string) (port int, hopRange string, enabled bool, err error)
	GenerateUUID     func() (string, error)
	RandomHex        func(n int) string
	RandomPassword   func() string
}

// EditContext supplies helpers for transport/security editing.
type EditContext struct {
	UpdateShareMeta      func(patch map[string]any) error
	Term                 *ui.Terminal
	Tag                  string
	Inbound              map[string]any
	Meta                 map[string]any
	PublicHost           string
	EffectiveListen      string
	EffectivePort        int
	PromptTLSCert        func() (cert, key, sni string, err error)
	SuggestPortExcluding func(excluded int) (int, error)
	EnsureObfsInstalled  func() error
	StopObfsService      func(tag string)
	RemoveObfsService    func(tag string)
	SetupObfsService     func(tag string) error
	IsObfsActive         func(tag string) bool
	UpdateTLSCert        func(tag, cert, key, sni string) error
	CommitInboundSet     func(cfgMutate func(cfg map[string]any) error, host string, metaPatch map[string]any) error
	AfterConfigChange    func()
	XrayBin              string
}

// ClientContext supplies helpers for client creation, rotation, and deletion checks.
type ClientContext struct {
	Term           *ui.Terminal
	Tag            string
	Label          string
	Inbound        map[string]any
	AssumeYes      bool
	GenerateUUID   func() (string, error)
	RandomPassword func() string
}

// ShareContext supplies helpers for rendering share cards and links.
type ShareContext struct {
	Tag            string
	Filter         string
	Host           string
	URIHost        string
	Port           int
	SharePort      int
	Inbound        map[string]any
	Meta           map[string]any
	RealityPubKey  func(tag string) (string, error)
	PublicHost     func(tag string) (string, error)
	HopRangeForTag func(tag string) string
}

// MenuActionContext supplies callbacks for protocol-specific edit menu actions.
type MenuActionContext struct {
	Tag                string
	RunModifyTransport func(tag string) error
	RunHy2HopConfigure func(tag string) error
	RunHy2ModifyBW     func(tag string) error
	HopRangeForTag     func(tag string) string
}

// Protocol defines the compile-time contract every inbound protocol implements.
// Adding a new protocol means implementing Protocol (embedding BaseProtocol for
// optional hooks) in its own package under internal/protocol/ and registering it.
type Protocol interface {
	Capabilities() Capabilities

	// Validation & model queries
	ValidateInbound(inbound map[string]any) error
	IsUserEligible(inbound map[string]any) bool
	SocketNetwork(inbound map[string]any) string
	ShortName(inbound map[string]any) string
	DisplayName(inbound map[string]any) string
	TransportLabel(inbound, meta map[string]any) string
	SummaryTransport(inbound, meta map[string]any) string
	SecurityLabel(inbound map[string]any) string
	SummarySecurity(inbound map[string]any) string
	TLSALPN(method string) []string

	// Wizard & transport edit
	Wizard(ctx *WizardContext) (*InboundBuildResult, error)
	ModifyTransport(ctx *EditContext) error
	PrepareAddressChange(editMode string, inbound map[string]any) bool

	// Client lifecycle hooks
	ClientListKey(inbound map[string]any) string
	BuildClient(ctx *ClientContext) (map[string]any, error)
	RotateCredential(ctx *ClientContext) (newValue string, mutate func(inbound map[string]any), err error)
	CanDeleteClient(inbound map[string]any, label string) error

	// Share / delivery
	SharePort(ctx *ShareContext) int
	ShareCard(ctx *ShareContext) []CardRow
	ShareLinks(ctx *ShareContext) (authenticated bool, scheme string, entries []ShareEntry, err error)

	// Menu & summary hooks
	ModifyMenuHeader(ctx *MenuActionContext, inbound map[string]any) []CardRow
	ModifyMenuItems(tag string) []ExtraMenuItem
	ModifyMenuAction(ctx *MenuActionContext, choice int) (handled bool, err error)
	NodeSummaryExtra(tag string, inbound, meta map[string]any, hopRange func(string) string) []CardRow
}

// BaseProtocol provides sensible defaults for optional Protocol methods.
type BaseProtocol struct{}

func (BaseProtocol) ClientListKey(map[string]any) string  { return "clients" }
func (BaseProtocol) ValidateInbound(map[string]any) error { return nil }
func (BaseProtocol) IsUserEligible(map[string]any) bool   { return true }
func (BaseProtocol) TLSALPN(method string) []string {
	if method == "websocket" {
		return []string{"http/1.1"}
	}
	return []string{"h2", "http/1.1"}
}
func (BaseProtocol) ModifyTransport(*EditContext) error {
	return fmt.Errorf("此协议没有可修改的传输设置")
}
func (BaseProtocol) PrepareAddressChange(string, map[string]any) bool { return false }
func (BaseProtocol) CanDeleteClient(map[string]any, string) error     { return nil }
func (BaseProtocol) SharePort(ctx *ShareContext) int                  { return ctx.Port }
func (BaseProtocol) ModifyMenuHeader(*MenuActionContext, map[string]any) []CardRow {
	return nil
}
func (BaseProtocol) ModifyMenuItems(string) []ExtraMenuItem { return nil }
func (BaseProtocol) ModifyMenuAction(*MenuActionContext, int) (bool, error) {
	return false, nil
}
func (BaseProtocol) NodeSummaryExtra(string, map[string]any, map[string]any, func(string) string) []CardRow {
	return nil
}

// DefaultClientBuild implements standard account-model ({user, pass}) creation.
func DefaultAccountBuildClient(ctx *ClientContext) (map[string]any, error) {
	def := ""
	if ctx.RandomPassword != nil {
		def = ctx.RandomPassword()
	}
	pw, err := ctx.Term.PromptSecret("密码", def)
	if err != nil {
		return nil, err
	}
	return map[string]any{"user": ctx.Label, "pass": pw}, nil
}

// DefaultAccountRotate implements standard account-model password rotation.
func DefaultAccountRotate(ctx *ClientContext) (string, func(map[string]any), error) {
	generated := ""
	if ctx.RandomPassword != nil {
		generated = ctx.RandomPassword()
	}
	if generated == "" {
		return "", nil, fmt.Errorf("无法生成新密码，未修改凭据。")
	}
	val := generated
	if !ctx.AssumeYes {
		var err error
		val, err = ctx.Term.PromptSecret("新密码", generated)
		if err != nil {
			return "", nil, err
		}
	}
	label := ctx.Label
	return val, func(inbound map[string]any) {
		settings := jsonx.EnsureMap(inbound, "settings")
		raw := jsonx.Slice(settings, "accounts")
		if len(raw) == 0 {
			raw = jsonx.Slice(settings, "users")
		}
		updated := make([]any, 0, len(raw))
		for _, item := range raw {
			m := jsonx.Clone(item.(map[string]any))
			if jsonx.String(m, "user") == label {
				m["pass"] = val
			}
			updated = append(updated, m)
		}
		settings["accounts"] = updated
		settings["users"] = jsonx.Clone(updated)
	}, nil
}

// PromptStandardListener prompts tag, bind IP, and port for standard inbounds.
func PromptStandardListener(ctx *WizardContext, defaultTag, bindNetwork string) (tag, listen string, port int, err error) {
	tag, err = ctx.PromptTag(defaultTag)
	if err != nil {
		return "", "", 0, err
	}
	listen, err = ctx.PromptIP("选择要绑定的本机")
	if err != nil {
		return "", "", 0, err
	}
	port, err = ctx.PromptPort(0, "", listen, bindNetwork)
	if err != nil {
		return "", "", 0, err
	}
	if ctx.ReportListener != nil {
		ctx.ReportListener(listen, port)
	}
	return tag, listen, port, nil
}

// PromptNewAccount prompts a globally-unique (unless scoped) username and secret.
func PromptNewAccount(ctx *WizardContext) (username, password string, err error) {
	for {
		username, err = ctx.Term.Field("user").PromptValidated("用户名", "", validate.EmailLabel, "用户名无效，请重新输入。")
		if err != nil {
			return "", "", err
		}
		if ctx.AccountExistsGlobal != nil && ctx.AccountExistsGlobal(username, "", "") {
			ctx.Term.Warn("此用户名已存在")
			continue
		}
		break
	}
	password, err = ctx.Term.PromptSecret("密码", "")
	if err != nil {
		return "", "", err
	}
	return username, password, nil
}

// ShareTLSServerName resolves the SNI used in share URIs and parameter cards.
func ShareTLSServerName(inbound, meta map[string]any, tag, host string, publicHost func(string) (string, error)) string {
	if sni := jsonx.String(jsonx.MapAt(inbound, "streamSettings", "tlsSettings"), "serverName"); sni != "" {
		return sni
	}
	if sni := jsonx.String(jsonx.InboundMeta(meta, tag), "shareTlsServerName"); sni != "" {
		return sni
	}
	if host != "" {
		return host
	}
	if publicHost != nil {
		if h, err := publicHost(tag); err == nil {
			return h
		}
	}
	return ""
}
