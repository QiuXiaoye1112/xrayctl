package socks

import (
	"errors"
	"fmt"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
)

type socksProtocol struct{ protocol.BaseProtocol }

func NewProtocol() protocol.Protocol { return socksProtocol{} }

func (socksProtocol) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		ID:                 "socks",
		DisplayName:        "SOCKS5",
		ShortName:          "socks",
		UserModel:          protocol.UserModelAccounts,
		CredentialField:    "pass",
		CredentialLabel:    "密码",
		DefaultNetwork:     "tcp,udp",
		ClientLabelPrompt:  "用户名",
		ClientConfigLabel:  "客户端配置",
		StatsIneligibleMsg: "该 SOCKS5 入站没有已启用的用户名密码账号。",
		RouteIneligibleMsg: "无认证 SOCKS5 入站不支持用户路由。",
	}
}

func (socksProtocol) IsUserEligible(inbound map[string]any) bool {
	return jsonx.String(jsonx.Map(inbound, "settings"), "auth") == "password"
}

func (socksProtocol) SocketNetwork(inbound map[string]any) string {
	settings := jsonx.Map(inbound, "settings")
	if v, ok := settings["udp"].(bool); ok && !v {
		return "tcp"
	}
	return "tcp,udp"
}

func (socksProtocol) ShortName(map[string]any) string   { return "socks" }
func (socksProtocol) DisplayName(map[string]any) string { return "SOCKS" }
func (socksProtocol) TransportLabel(map[string]any, map[string]any) string {
	return "-"
}
func (socksProtocol) SummaryTransport(map[string]any, map[string]any) string {
	return "-"
}
func (socksProtocol) SecurityLabel(inbound map[string]any) string {
	return jsonx.StringOr(jsonx.Map(inbound, "settings"), "auth", "noauth")
}
func (socksProtocol) SummarySecurity(inbound map[string]any) string {
	return jsonx.StringOr(jsonx.Map(inbound, "settings"), "auth", "noauth")
}

// BuildSOCKS constructs a password-authenticated SOCKS5 inbound object.
func BuildSOCKS(tag, listen string, port int, username, password string) (map[string]any, error) {
	if username == "" || password == "" {
		return nil, errors.New("SOCKS5 入站必须设置用户名和密码。")
	}
	acct := map[string]any{"user": username, "pass": password}
	return map[string]any{
		"tag":      tag,
		"listen":   listen,
		"port":     port,
		"protocol": "socks",
		"settings": map[string]any{
			"auth":     "password",
			"accounts": []any{acct},
			"users":    []any{jsonx.Clone(acct)},
			"udp":      true,
		},
	}, nil
}

func (socksProtocol) Wizard(ctx *protocol.WizardContext) (*protocol.InboundBuildResult, error) {
	ctx.Term.WizardStep(2, 3, "监听参数与连接地址")
	rnd := ctx.RandomHex
	if rnd == nil {
		rnd = protocol.RandomHex
	}
	tag, listen, port, err := protocol.PromptStandardListener(ctx, "socks-"+rnd(2), "tcp,udp")
	if err != nil {
		return nil, err
	}
	ctx.Term.WizardStep(3, 3, "创建初始访问用户")
	user, pass, err := protocol.PromptNewAccount(ctx)
	if err != nil {
		return nil, err
	}
	inb, err := BuildSOCKS(tag, listen, port, user, pass)
	if err != nil {
		return nil, err
	}
	return &protocol.InboundBuildResult{Inbound: inb, Host: listen}, nil
}

func (socksProtocol) PrepareAddressChange(editMode string, inbound map[string]any) bool {
	if editMode == "port" {
		return false
	}
	settings := jsonx.Map(inbound, "settings")
	if settings != nil && jsonx.Bool(settings, "udp") {
		ip := jsonx.String(settings, "ip")
		if ip == "0.0.0.0" || ip == "::" {
			delete(settings, "ip")
			return true
		}
	}
	return false
}

func (socksProtocol) BuildClient(ctx *protocol.ClientContext) (map[string]any, error) {
	return protocol.DefaultAccountBuildClient(ctx)
}

func (socksProtocol) RotateCredential(ctx *protocol.ClientContext) (string, func(map[string]any), error) {
	return protocol.DefaultAccountRotate(ctx)
}

func (socksProtocol) ShareCard(ctx *protocol.ShareContext) []protocol.CardRow {
	auth := jsonx.StringOr(jsonx.Map(ctx.Inbound, "settings"), "auth", "noauth")
	label := "无认证"
	if auth == "password" {
		label = "账号密码认证"
	}
	return []protocol.CardRow{
		{Key: "协议类型", Value: "SOCKS5 (" + label + ")"},
		{Key: "连接地址", Value: fmt.Sprintf("%s:%d", ctx.URIHost, ctx.SharePort)},
	}
}

func (socksProtocol) ShareLinks(ctx *protocol.ShareContext) (bool, string, []protocol.ShareEntry, error) {
	settings := jsonx.Map(ctx.Inbound, "settings")
	if jsonx.String(settings, "auth") != "password" {
		return false, "socks5", nil, nil
	}
	return protocol.AccountShareLinks("socks5", settings, ctx)
}
