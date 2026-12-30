package vless

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

type vlessProtocol struct{ protocol.BaseProtocol }

func NewProtocol() protocol.Protocol { return vlessProtocol{} }

func (vlessProtocol) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		ID:                    "vless",
		DisplayName:           "VLESS",
		ShortName:             "vless",
		UserModel:             protocol.UserModelClients,
		CredentialField:       "id",
		CredentialLabel:       "UUID",
		DefaultNetwork:        "tcp",
		SupportsStream:        true,
		SupportsReality:       true,
		SupportsTransportEdit: true,
		ClientLabelPrompt:     "用户名称/邮箱",
		ClientConfigLabel:     "分享信息",
	}
}

func (vlessProtocol) ValidateInbound(inbound map[string]any) error {
	method := protocol.StreamNetwork(inbound)
	switch method {
	case "raw", "xhttp", "websocket":
		return nil
	default:
		return fmt.Errorf("不支持的 VLESS 传输方式：%s", method)
	}
}

func (vlessProtocol) SocketNetwork(map[string]any) string { return "tcp" }
func (vlessProtocol) ShortName(map[string]any) string     { return "vless" }
func (vlessProtocol) DisplayName(map[string]any) string   { return "VLESS" }

func (vlessProtocol) TransportLabel(inbound, _ map[string]any) string {
	m := protocol.StreamNetwork(inbound)
	if m == "websocket" {
		return "ws"
	}
	return m
}

func (vlessProtocol) SummaryTransport(inbound, _ map[string]any) string {
	return protocol.StreamNetwork(inbound)
}

func (vlessProtocol) SecurityLabel(inbound map[string]any) string {
	return jsonx.StringOr(jsonx.Map(inbound, "streamSettings"), "security", "none")
}

func (vlessProtocol) SummarySecurity(inbound map[string]any) string {
	return jsonx.StringOr(jsonx.Map(inbound, "streamSettings"), "security", "none")
}

// BuildVLESS constructs a standard VLESS inbound object.
func BuildVLESS(tag, listen string, port int, email string, stream map[string]any, uuid string) map[string]any {
	method := jsonx.StringOr(stream, "network", jsonx.StringOr(stream, "method", "raw"))
	security := jsonx.String(stream, "security")
	user := map[string]any{
		"id":    uuid,
		"email": email,
		"level": 0,
	}
	if method == "raw" && security != "none" {
		user["flow"] = "xtls-rprx-vision"
	}
	return map[string]any{
		"tag":      tag,
		"listen":   listen,
		"port":     port,
		"protocol": "vless",
		"settings": map[string]any{
			"clients":    []any{user},
			"decryption": "none",
		},
		"streamSettings": stream,
		"sniffing": map[string]any{
			"enabled":      true,
			"destOverride": []any{"http", "tls", "quic"},
			"routeOnly":    true,
		},
	}
}

func (vlessProtocol) Wizard(ctx *protocol.WizardContext) (*protocol.InboundBuildResult, error) {
	stream, pubKey, err := protocol.BuildStreamSettings(ctx.Term, true, ctx.XrayBin, ctx.PromptTLSCert, ctx.RandomHex)
	if err != nil {
		return nil, err
	}
	ctx.Term.WizardStep(3, 4, "监听参数与连接地址")
	rnd := ctx.RandomHex
	if rnd == nil {
		rnd = protocol.RandomHex
	}
	tag, listen, port, err := protocol.PromptStandardListener(ctx, "vless-"+rnd(2), "tcp")
	if err != nil {
		return nil, err
	}
	ctx.Term.WizardStep(4, 4, "创建初始访问用户")
	email, err := ctx.PromptClientLabel(tag, "首个用户名称/邮箱", "user-"+rnd(2), "", "vless")
	if err != nil {
		return nil, err
	}
	genUUID := ctx.GenerateUUID
	if genUUID == nil {
		genUUID = func() (string, error) { return protocol.GenerateUUID(ctx.XrayBin), nil }
	}
	uuid, err := genUUID()
	if err != nil {
		return nil, err
	}
	return &protocol.InboundBuildResult{
		Inbound:   BuildVLESS(tag, listen, port, email, stream, uuid),
		Host:      listen,
		PublicKey: pubKey,
	}, nil
}

func (vlessProtocol) ModifyTransport(ctx *protocol.EditContext) error {
	ctx.Term.Warn("修改传输后，所有客户端都要同步更新配置。")
	ok, err := ctx.Term.Confirm(fmt.Sprintf("为 %s 重新选择传输和安全方式？", ctx.Tag), true)
	if err != nil {
		return err
	}
	if !ok {
		ctx.Term.Info("已取消。")
		return nil
	}
	stream, _, err := protocol.BuildStreamSettings(ctx.Term, true, ctx.XrayBin, ctx.PromptTLSCert, protocol.RandomHex)
	if err != nil {
		return err
	}
	method := jsonx.StringOr(stream, "network", jsonx.StringOr(stream, "method", "raw"))
	security := jsonx.String(stream, "security")
	host := ctx.PublicHost
	if security == "tls" {
		host = jsonx.String(jsonx.Map(stream, "tlsSettings"), "serverName")
	}
	err = ctx.CommitInboundSet(func(cfg map[string]any) error {
		_, inb := jsonx.FindInbound(cfg, ctx.Tag)
		if inb == nil {
			return fmt.Errorf("找不到入站：%s", ctx.Tag)
		}
		inb["streamSettings"] = stream
		settings := jsonx.EnsureMap(inb, "settings")
		clients := jsonx.Slice(settings, "clients")
		for _, raw := range clients {
			c, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if method == "raw" && security != "none" {
				c["flow"] = "xtls-rprx-vision"
			} else {
				delete(c, "flow")
			}
		}
		return nil
	}, host, nil)
	if err != nil {
		return err
	}
	if ctx.AfterConfigChange != nil {
		ctx.AfterConfigChange()
	}
	msg := "传输已更新"
	if security == "tls" {
		msg += " · SNI：" + host
	}
	ctx.Term.Info(msg + "。请重新导出客户端分享链接。")
	return nil
}

func (vlessProtocol) BuildClient(ctx *protocol.ClientContext) (map[string]any, error) {
	id, err := ctx.GenerateUUID()
	if err != nil {
		return nil, err
	}
	method := protocol.StreamNetwork(ctx.Inbound)
	security := jsonx.StringOr(jsonx.Map(ctx.Inbound, "streamSettings"), "security", "none")
	user := map[string]any{
		"id":    id,
		"email": ctx.Label,
		"level": 0,
	}
	if method == "raw" && security != "none" {
		user["flow"] = "xtls-rprx-vision"
	}
	return user, nil
}

func (vlessProtocol) RotateCredential(ctx *protocol.ClientContext) (string, func(map[string]any), error) {
	generated, err := ctx.GenerateUUID()
	if err != nil || !validate.UUID(generated) {
		return "", nil, fmt.Errorf("无法生成有效 UUID，未修改凭据。")
	}
	val := generated
	if !ctx.AssumeYes {
		val, err = ctx.Term.PromptValidated("新 UUID", generated, validate.UUID, "UUID 格式无效，请重新输入。")
		if err != nil {
			return "", nil, err
		}
	}
	label := ctx.Label
	return val, func(inbound map[string]any) {
		for _, raw := range jsonx.Slice(jsonx.Map(inbound, "settings"), "clients") {
			c, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			cur := jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email"))
			if cur == label {
				c["id"] = val
			}
		}
	}, nil
}

func vlessFlow(inbound map[string]any) string {
	clients := jsonx.Slice(jsonx.Map(inbound, "settings"), "clients")
	if len(clients) == 0 {
		return ""
	}
	if m, ok := clients[0].(map[string]any); ok {
		return jsonx.String(m, "flow")
	}
	return ""
}

func (vlessProtocol) ShareCard(ctx *protocol.ShareContext) []protocol.CardRow {
	ss := jsonx.Map(ctx.Inbound, "streamSettings")
	method := protocol.StreamNetwork(ctx.Inbound)
	security := jsonx.StringOr(ss, "security", "none")
	flow := vlessFlow(ctx.Inbound)
	protoVal := fmt.Sprintf("VLESS · %s · %s", strings.ToUpper(method), strings.ToUpper(security))
	if flow != "" {
		protoVal += " (" + flow + ")"
	}
	rows := []protocol.CardRow{
		{Key: "协议与传输", Value: protoVal},
		{Key: "连接地址", Value: fmt.Sprintf("%s:%d", ctx.URIHost, ctx.SharePort)},
	}
	switch method {
	case "websocket":
		rows = append(rows, protocol.CardRow{Key: "WS 路径", Value: jsonx.StringOr(jsonx.Map(ss, "wsSettings"), "path", "/")})
	case "xhttp":
		rows = append(rows, protocol.CardRow{Key: "XHTTP 路径", Value: jsonx.StringOr(jsonx.Map(ss, "xhttpSettings"), "path", "/") + " (mode: auto)"})
	}
	switch security {
	case "tls":
		sni := protocol.ShareTLSServerName(ctx.Inbound, ctx.Meta, ctx.Tag, ctx.Host, ctx.PublicHost)
		rows = append(rows, protocol.CardRow{Key: "TLS SNI", Value: sni}, protocol.CardRow{Key: "指纹 (fp)", Value: "chrome"})
	case "reality":
		rs := jsonx.Map(ss, "realitySettings")
		sni := "-"
		if names := jsonx.StringSlice(rs, "serverNames"); len(names) > 0 && names[0] != "" {
			sni = names[0]
		}
		sid := "-"
		if sids := jsonx.StringSlice(rs, "shortIds"); len(sids) > 0 && sids[0] != "" {
			sid = sids[0]
		}
		pbk := "需安装 Xray 后生成"
		if ctx.RealityPubKey != nil {
			if p, err := ctx.RealityPubKey(ctx.Tag); err == nil && p != "" {
				pbk = p
			}
		}
		rows = append(rows,
			protocol.CardRow{Key: "伪装 SNI", Value: sni},
			protocol.CardRow{Key: "公钥 (pbk)", Value: pbk},
			protocol.CardRow{Key: "Short ID", Value: sid},
			protocol.CardRow{Key: "指纹 (fp)", Value: "chrome"},
		)
	}
	return rows
}

func vlessLinkQuery(ctx *protocol.ShareContext) string {
	ss := jsonx.Map(ctx.Inbound, "streamSettings")
	method := protocol.StreamNetwork(ctx.Inbound)
	security := jsonx.StringOr(ss, "security", "none")
	var q string
	switch method {
	case "raw":
		q = "type=tcp"
	case "websocket":
		path := jsonx.StringOr(jsonx.Map(ss, "wsSettings"), "path", "/")
		q = "type=ws&path=" + url.QueryEscape(path)
	case "xhttp":
		path := jsonx.StringOr(jsonx.Map(ss, "xhttpSettings"), "path", "/")
		q = "type=xhttp&path=" + url.QueryEscape(path) + "&mode=auto"
	default:
		q = "type=" + url.QueryEscape(method)
	}
	q += "&security=" + url.QueryEscape(security)
	switch security {
	case "tls":
		sni := protocol.ShareTLSServerName(ctx.Inbound, ctx.Meta, ctx.Tag, ctx.Host, ctx.PublicHost)
		q += "&sni=" + url.QueryEscape(sni)
		if method == "websocket" {
			q += "&host=" + url.QueryEscape(sni)
		}
		q += "&fp=chrome"
	case "reality":
		rs := jsonx.Map(ss, "realitySettings")
		sni := ""
		if names := jsonx.StringSlice(rs, "serverNames"); len(names) > 0 {
			sni = names[0]
		}
		sid := ""
		if sids := jsonx.StringSlice(rs, "shortIds"); len(sids) > 0 {
			sid = sids[0]
		}
		pbk := ""
		if ctx.RealityPubKey != nil {
			pbk, _ = ctx.RealityPubKey(ctx.Tag)
		}
		q += "&sni=" + url.QueryEscape(sni) + "&fp=chrome&pbk=" + url.QueryEscape(pbk) + "&sid=" + url.QueryEscape(sid) + "&spx=%2F"
	}
	if flow := vlessFlow(ctx.Inbound); flow != "" {
		q += "&flow=" + url.QueryEscape(flow)
	}
	return q
}

func (vlessProtocol) ShareLinks(ctx *protocol.ShareContext) (bool, string, []protocol.ShareEntry, error) {
	query := vlessLinkQuery(ctx)
	endpoint := fmt.Sprintf("%s:%d", ctx.URIHost, ctx.SharePort)
	var entries []protocol.ShareEntry
	for _, raw := range jsonx.Slice(jsonx.Map(ctx.Inbound, "settings"), "clients") {
		c, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		label := jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email"))
		if ctx.Filter != "" && label != ctx.Filter {
			continue
		}
		uri := fmt.Sprintf("vless://%s@%s?%s#%s",
			jsonx.String(c, "id"), endpoint, query, url.PathEscape(ctx.Tag+"-"+label))
		entries = append(entries, protocol.ShareEntry{Label: label, URI: uri})
	}
	return true, "vless", entries, nil
}
