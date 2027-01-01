package hysteria2

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
)

type hysteriaProtocol struct{ protocol.BaseProtocol }

func NewProtocol() protocol.Protocol { return hysteriaProtocol{} }

func (hysteriaProtocol) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		ID:                    "hysteria",
		DisplayName:           "Hysteria2",
		ShortName:             "HY2",
		UserModel:             protocol.UserModelClients,
		CredentialField:       "auth",
		CredentialLabel:       "密码",
		DefaultNetwork:        "udp",
		SupportsTransportEdit: true,
		ClientLabelPrompt:     "用户名称",
		ClientConfigLabel:     "分享信息",
	}
}

// Xray gives clients precedence over legacy users, even when clients is empty.
func (hysteriaProtocol) ClientListKey(inbound map[string]any) string {
	settings := jsonx.Map(inbound, "settings")
	if settings["clients"] == nil && settings["users"] != nil {
		return "users"
	}
	return "clients"
}

func clientList(inbound map[string]any) []any {
	return jsonx.Slice(jsonx.Map(inbound, "settings"), hysteriaProtocol{}.ClientListKey(inbound))
}

func (hysteriaProtocol) ValidateInbound(inbound map[string]any) error {
	settings := jsonx.Map(inbound, "settings")
	ss := jsonx.Map(inbound, "streamSettings")
	ver, _ := jsonx.Int(settings, "version")
	switch {
	case ver != 2:
		return errors.New("Hysteria2 的 settings.version 必须为 2")
	case clientList(inbound) == nil:
		return errors.New("Hysteria2 的 settings.clients 或 settings.users 必须为数组")
	case protocol.StreamNetwork(inbound) != "hysteria" || jsonx.String(ss, "security") != "tls":
		return errors.New("Hysteria2 需要 hysteria 传输和 TLS")
	}
	// Xray uses the default transport when hysteriaSettings is omitted.
	if ss["hysteriaSettings"] != nil {
		if v, _ := jsonx.Int(jsonx.Map(ss, "hysteriaSettings"), "version"); v != 2 {
			return errors.New("Hysteria2 的 streamSettings.hysteriaSettings.version 必须为 2")
		}
	}
	return nil
}

func (hysteriaProtocol) IsUserEligible(inbound map[string]any) bool {
	settings := jsonx.Map(inbound, "settings")
	ver, _ := jsonx.Int(settings, "version")
	return ver == 2 && clientList(inbound) != nil
}

func (hysteriaProtocol) SocketNetwork(map[string]any) string                    { return "udp" }
func (hysteriaProtocol) ShortName(map[string]any) string                        { return "HY2" }
func (hysteriaProtocol) DisplayName(map[string]any) string                      { return "Hysteria2" }
func (hysteriaProtocol) TransportLabel(map[string]any, map[string]any) string   { return "quic" }
func (hysteriaProtocol) SummaryTransport(map[string]any, map[string]any) string { return "quic" }
func (hysteriaProtocol) SecurityLabel(inbound map[string]any) string {
	return jsonx.StringOr(jsonx.Map(inbound, "streamSettings"), "security", "none")
}
func (hysteriaProtocol) SummarySecurity(inbound map[string]any) string {
	return jsonx.StringOr(jsonx.Map(inbound, "streamSettings"), "security", "none")
}
func (hysteriaProtocol) TLSALPN(string) []string { return []string{"h3"} }

// BuildHysteria constructs a Hysteria2 inbound object.
func BuildHysteria(tag, listen string, port int, email, password, cert, key, sni, upMbps, downMbps string) (map[string]any, error) {
	if email == "" || password == "" {
		return nil, errors.New("Hysteria2 入站必须设置用户名称和密码。")
	}
	if cert == "" || key == "" || sni == "" {
		return nil, errors.New("Hysteria2 入站必须配置 TLS 证书和 SNI。")
	}
	ss := map[string]any{
		"network":  "hysteria",
		"security": "tls",
		"tlsSettings": map[string]any{
			"serverName":   sni,
			"alpn":         []any{"h3"},
			"minVersion":   "1.2",
			"certificates": []any{map[string]any{"certificateFile": cert, "keyFile": key}},
		},
		"hysteriaSettings": map[string]any{"version": 2},
	}
	qp := map[string]any{}
	if upMbps != "" {
		qp["brutalUp"] = upMbps + " mbps"
	}
	if downMbps != "" {
		qp["brutalDown"] = downMbps + " mbps"
	}
	if len(qp) > 0 {
		ss["finalmask"] = map[string]any{"quicParams": qp}
	}
	return map[string]any{
		"tag":      tag,
		"listen":   listen,
		"port":     port,
		"protocol": "hysteria",
		"settings": map[string]any{
			"version": 2,
			"clients": []any{map[string]any{"email": email, "auth": password, "level": 0}},
		},
		"streamSettings": ss,
		"sniffing": map[string]any{
			"enabled":      true,
			"destOverride": []any{"http", "tls", "quic"},
			"routeOnly":    true,
		},
	}, nil
}

// Hy2BandwidthDisplay formats a brutalUp/brutalDown value (e.g. "50 mbps") for UI.
func Hy2BandwidthDisplay(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "不限"
	}
	var digits strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		} else if digits.Len() > 0 {
			break
		}
	}
	n, err := strconv.Atoi(digits.String())
	if err != nil || n <= 0 {
		return "不限"
	}
	return fmt.Sprintf("%d Mbps", n)
}

func hy2AuthExists(inbound map[string]any, auth, exceptLabel string) bool {
	for _, raw := range clientList(inbound) {
		c, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if jsonx.String(c, "auth") == auth {
			if exceptLabel == "" || jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email")) != exceptLabel {
				return true
			}
		}
	}
	return false
}

func (hysteriaProtocol) Wizard(ctx *protocol.WizardContext) (*protocol.InboundBuildResult, error) {
	ctx.Term.WizardStep(2, 4, "传输与安全配置")
	cert, key, sni, err := ctx.PromptTLSCert()
	if err != nil {
		return nil, err
	}
	ctx.Term.WizardStep(3, 4, "监听参数与连接地址")
	rnd := ctx.RandomHex
	if rnd == nil {
		rnd = protocol.RandomHex
	}
	tag, err := ctx.PromptTag("hysteria2-" + rnd(2))
	if err != nil {
		return nil, err
	}
	listen, err := ctx.PromptIP("选择要绑定的本机")
	if err != nil {
		return nil, err
	}
	hopChoice, err := ctx.Term.Select("port-mode", "端口模式", []string{"normal", "hop"}, "普通端口", "端口跳跃")
	if err != nil {
		return nil, err
	}
	var port int
	var metaPatch map[string]any
	if hopChoice == 2 && ctx.PromptHy2Hopping != nil {
		var hopRange string
		var enabled bool
		port, hopRange, enabled, err = ctx.PromptHy2Hopping(tag, listen)
		if err != nil {
			return nil, err
		}
		if enabled && hopRange != "" {
			metaPatch = map[string]any{
				"hysteria2PortHopping": map[string]any{"enabled": true, "range": hopRange},
			}
		}
	} else {
		port, err = ctx.PromptPort(0, "", listen, "udp")
		if err != nil {
			return nil, err
		}
	}
	if ctx.ReportListener != nil {
		ctx.ReportListener(listen, port)
	}
	ctx.Term.WizardStep(4, 4, "创建初始访问用户")
	email, err := ctx.PromptClientLabel(tag, "用户名称", "user-"+rnd(2), "", "hysteria")
	if err != nil {
		return nil, err
	}
	defPw := ""
	if ctx.RandomPassword != nil {
		defPw = ctx.RandomPassword()
	}
	password, err := ctx.Term.PromptSecret("Hysteria2 密码", defPw)
	if err != nil {
		return nil, err
	}
	up, err := ctx.Term.Field("up").PromptOptionalPositiveInt("上行限制 Mbps（留空=不限）")
	if err != nil {
		return nil, err
	}
	down, err := ctx.Term.Field("down").PromptOptionalPositiveInt("下行限制 Mbps（留空=不限）")
	if err != nil {
		return nil, err
	}
	inb, err := BuildHysteria(tag, listen, port, email, password, cert, key, sni, up, down)
	if err != nil {
		return nil, err
	}
	return &protocol.InboundBuildResult{
		Inbound:   inb,
		Host:      listen,
		MetaPatch: metaPatch,
	}, nil
}

func (hysteriaProtocol) ModifyTransport(ctx *protocol.EditContext) error {
	cert, key, sni, err := ctx.PromptTLSCert()
	if err != nil {
		return err
	}
	if ctx.UpdateTLSCert == nil {
		return errors.New("TLS 证书更新接口不可用")
	}
	return ctx.UpdateTLSCert(ctx.Tag, cert, key, sni)
}

func (hysteriaProtocol) BuildClient(ctx *protocol.ClientContext) (map[string]any, error) {
	defPw := ""
	if ctx.RandomPassword != nil {
		defPw = ctx.RandomPassword()
	}
	var password string
	var err error
	for {
		password, err = ctx.Term.PromptSecret("密码", defPw)
		if err != nil {
			return nil, err
		}
		if !hy2AuthExists(ctx.Inbound, password, "") {
			break
		}
		ctx.Term.Warn("该密码已被此入站的其他用户使用，请换一个密码。")
	}
	return map[string]any{"email": ctx.Label, "auth": password, "level": 0}, nil
}

func (hysteriaProtocol) RotateCredential(ctx *protocol.ClientContext) (string, func(map[string]any), error) {
	generated := ""
	if ctx.RandomPassword != nil {
		generated = ctx.RandomPassword()
	}
	if generated == "" {
		return "", nil, errors.New("无法生成新密码，未修改凭据。")
	}
	val := generated
	if !ctx.AssumeYes {
		for {
			var err error
			val, err = ctx.Term.PromptSecret("新密码", generated)
			if err != nil {
				return "", nil, err
			}
			if !hy2AuthExists(ctx.Inbound, val, ctx.Label) {
				break
			}
			ctx.Term.Warn("该密码已被此入站的其他用户使用，请换一个密码。")
		}
	}
	label := ctx.Label
	return val, func(inbound map[string]any) {
		for _, raw := range clientList(inbound) {
			c, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email")) == label {
				c["auth"] = val
			}
		}
	}, nil
}

func (hysteriaProtocol) ShareCard(ctx *protocol.ShareContext) []protocol.CardRow {
	sni := protocol.ShareTLSServerName(ctx.Inbound, ctx.Meta, ctx.Tag, ctx.Host, ctx.PublicHost)
	portStr := strconv.Itoa(ctx.SharePort)
	if ctx.HopRangeForTag != nil {
		if hr := ctx.HopRangeForTag(ctx.Tag); hr != "" {
			portStr = hr
		}
	}
	qp := jsonx.MapAt(ctx.Inbound, "streamSettings", "finalmask", "quicParams")
	rows := []protocol.CardRow{
		{Key: "协议与传输", Value: "Hysteria2 · QUIC · TLS"},
		{Key: "连接地址", Value: ctx.URIHost + ":" + portStr},
	}
	if ctx.HopRangeForTag != nil {
		if hr := ctx.HopRangeForTag(ctx.Tag); hr != "" {
			rows = append(rows, protocol.CardRow{Key: "端口跳跃", Value: fmt.Sprintf("%s → UDP %d", hr, ctx.Port)})
		}
	}
	rows = append(rows,
		protocol.CardRow{Key: "TLS SNI", Value: sni},
		protocol.CardRow{Key: "上行 / 下行", Value: Hy2BandwidthDisplay(jsonx.String(qp, "brutalUp")) + " / " + Hy2BandwidthDisplay(jsonx.String(qp, "brutalDown"))},
	)
	return rows
}

func (hysteriaProtocol) ShareLinks(ctx *protocol.ShareContext) (bool, string, []protocol.ShareEntry, error) {
	sni := protocol.ShareTLSServerName(ctx.Inbound, ctx.Meta, ctx.Tag, ctx.Host, ctx.PublicHost)
	portSpec := strconv.Itoa(ctx.SharePort)
	if ctx.HopRangeForTag != nil {
		if hr := ctx.HopRangeForTag(ctx.Tag); hr != "" {
			portSpec = hr
		}
	}
	endpoint := ctx.URIHost + ":" + portSpec
	var entries []protocol.ShareEntry
	for _, raw := range clientList(ctx.Inbound) {
		c, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		label := jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email"))
		if ctx.Filter != "" && label != ctx.Filter {
			continue
		}
		uri := fmt.Sprintf("hysteria2://%s@%s?sni=%s#%s",
			url.QueryEscape(jsonx.String(c, "auth")), endpoint, url.QueryEscape(sni), url.PathEscape(ctx.Tag+"-"+label))
		entries = append(entries, protocol.ShareEntry{Label: label, URI: uri})
	}
	return true, "hysteria2", entries, nil
}

func (hysteriaProtocol) ModifyMenuHeader(ctx *protocol.MenuActionContext, inbound map[string]any) []protocol.CardRow {
	qp := jsonx.MapAt(inbound, "streamSettings", "finalmask", "quicParams")
	rows := []protocol.CardRow{
		{Key: "上行 / 下行", Value: Hy2BandwidthDisplay(jsonx.String(qp, "brutalUp")) + " / " + Hy2BandwidthDisplay(jsonx.String(qp, "brutalDown"))},
	}
	if ctx != nil && ctx.HopRangeForTag != nil {
		if hr := ctx.HopRangeForTag(ctx.Tag); hr != "" {
			rows = append(rows, protocol.CardRow{Key: "端口跳跃", Value: hr})
		}
	}
	return rows
}

func (hysteriaProtocol) ModifyMenuItems(string) []protocol.ExtraMenuItem {
	return []protocol.ExtraMenuItem{
		{Group: "安全", Num: 3, Label: "修改安全方式 / 证书"},
		{Group: "Hysteria2", Num: 5, Label: "端口跳跃"},
		{Group: "Hysteria2", Num: 6, Label: "修改上下行限速"},
	}
}

func (hysteriaProtocol) ModifyMenuAction(ctx *protocol.MenuActionContext, choice int) (bool, error) {
	switch choice {
	case 3:
		if ctx.RunModifyTransport != nil {
			return true, ctx.RunModifyTransport(ctx.Tag)
		}
		return true, nil
	case 5:
		if ctx.RunHy2HopConfigure != nil {
			return true, ctx.RunHy2HopConfigure(ctx.Tag)
		}
		return true, nil
	case 6:
		if ctx.RunHy2ModifyBW != nil {
			return true, ctx.RunHy2ModifyBW(ctx.Tag)
		}
		return true, nil
	default:
		return false, nil
	}
}

func (hysteriaProtocol) NodeSummaryExtra(tag string, inbound, _ map[string]any, hopRange func(string) string) []protocol.CardRow {
	qp := jsonx.MapAt(inbound, "streamSettings", "finalmask", "quicParams")
	var rows []protocol.CardRow
	if hopRange != nil {
		if hr := hopRange(tag); hr != "" {
			port, _ := jsonx.Int(inbound, "port")
			rows = append(rows, protocol.CardRow{Key: "端口跳跃", Value: fmt.Sprintf("%s → UDP %d", hr, port)})
		}
	}
	rows = append(rows, protocol.CardRow{Key: "上行 / 下行", Value: Hy2BandwidthDisplay(jsonx.String(qp, "brutalUp")) + " / " + Hy2BandwidthDisplay(jsonx.String(qp, "brutalDown"))})
	return rows
}
