package http

import (
	"errors"
	"fmt"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
)

type httpProtocol struct{ protocol.BaseProtocol }

func NewProtocol() protocol.Protocol { return httpProtocol{} }

func (httpProtocol) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		ID:                 "http",
		DisplayName:        "HTTP",
		ShortName:          "http",
		UserModel:          protocol.UserModelAccounts,
		CredentialField:    "pass",
		CredentialLabel:    "密码",
		DefaultNetwork:     "tcp",
		ClientLabelPrompt:  "用户名",
		ClientConfigLabel:  "客户端配置",
		StatsIneligibleMsg: "该 HTTP 入站没有已配置的认证账号。",
	}
}

func httpHasAuth(inbound map[string]any) bool {
	settings := jsonx.Map(inbound, "settings")
	raw := jsonx.Slice(settings, "accounts")
	if len(raw) == 0 {
		raw = jsonx.Slice(settings, "users")
	}
	return len(raw) > 0
}

func (httpProtocol) SocketNetwork(map[string]any) string                    { return "tcp" }
func (httpProtocol) ShortName(map[string]any) string                        { return "http" }
func (httpProtocol) DisplayName(map[string]any) string                      { return "HTTP" }
func (httpProtocol) TransportLabel(map[string]any, map[string]any) string   { return "-" }
func (httpProtocol) SummaryTransport(map[string]any, map[string]any) string { return "-" }

func (httpProtocol) SecurityLabel(inbound map[string]any) string {
	if httpHasAuth(inbound) {
		return "password"
	}
	return "noauth"
}

func (httpProtocol) SummarySecurity(inbound map[string]any) string {
	if httpHasAuth(inbound) {
		return "password"
	}
	return "noauth"
}

// BuildHTTP constructs an HTTP proxy inbound object.
func BuildHTTP(tag, listen string, port int, username, password string) (map[string]any, error) {
	if username == "" || password == "" {
		return nil, errors.New("HTTP 入站必须设置用户名和密码。")
	}
	acct := map[string]any{"user": username, "pass": password}
	return map[string]any{
		"tag":      tag,
		"listen":   listen,
		"port":     port,
		"protocol": "http",
		"settings": map[string]any{
			"accounts":         []any{acct},
			"users":            []any{jsonx.Clone(acct)},
			"allowTransparent": false,
		},
	}, nil
}

func (httpProtocol) Wizard(ctx *protocol.WizardContext) (*protocol.InboundBuildResult, error) {
	ctx.Term.WizardStep(2, 3, "监听参数与连接地址")
	rnd := ctx.RandomHex
	if rnd == nil {
		rnd = protocol.RandomHex
	}
	tag, listen, port, err := protocol.PromptStandardListener(ctx, "http-"+rnd(2), "tcp")
	if err != nil {
		return nil, err
	}
	ctx.Term.WizardStep(3, 3, "创建初始访问用户")
	user, pass, err := protocol.PromptNewAccount(ctx)
	if err != nil {
		return nil, err
	}
	inb, err := BuildHTTP(tag, listen, port, user, pass)
	if err != nil {
		return nil, err
	}
	return &protocol.InboundBuildResult{Inbound: inb, Host: listen}, nil
}

func (httpProtocol) BuildClient(ctx *protocol.ClientContext) (map[string]any, error) {
	return protocol.DefaultAccountBuildClient(ctx)
}

func (httpProtocol) RotateCredential(ctx *protocol.ClientContext) (string, func(map[string]any), error) {
	return protocol.DefaultAccountRotate(ctx)
}

func (httpProtocol) ShareCard(ctx *protocol.ShareContext) []protocol.CardRow {
	label := "无认证"
	if httpHasAuth(ctx.Inbound) {
		label = "账号密码认证"
	}
	return []protocol.CardRow{
		{Key: "协议类型", Value: "HTTP (" + label + ")"},
		{Key: "连接地址", Value: fmt.Sprintf("%s:%d", ctx.URIHost, ctx.SharePort)},
	}
}

func (httpProtocol) ShareLinks(ctx *protocol.ShareContext) (bool, string, []protocol.ShareEntry, error) {
	if !httpHasAuth(ctx.Inbound) {
		return false, "http", nil, nil
	}
	return protocol.AccountShareLinks("http", jsonx.Map(ctx.Inbound, "settings"), ctx)
}
