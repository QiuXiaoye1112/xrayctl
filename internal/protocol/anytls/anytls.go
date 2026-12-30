// Package anytls terminates AnyTLS and forwards authenticated streams to
// Xray using a private VLESS identity per user.
package anytls

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

type inbound struct{ protocol.BaseProtocol }

func NewProtocol() protocol.Protocol { return inbound{} }

func (inbound) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		ID: "anytls", DisplayName: "AnyTLS", ShortName: "AnyTLS", UserModel: protocol.UserModelClients,
		CredentialField: "auth", CredentialLabel: "密码", DefaultNetwork: "tcp", ClientLabelPrompt: "用户名称", ClientConfigLabel: "分享信息", SupportsStream: true, SupportsTransportEdit: true,
	}
}

type object = map[string]any

func (inbound) SocketNetwork(object) string { return "tcp" }

func (inbound) ShortName(object) string { return "AnyTLS" }

func (inbound) DisplayName(object) string { return "AnyTLS" }

func (inbound) TransportLabel(object, object) string { return "tcp" }

func (inbound) SummaryTransport(object, object) string { return "tcp" }

func (inbound) SecurityLabel(object) string { return "tls" }

func (inbound) SummarySecurity(object) string { return "tls" }

func clients(in object) []any { return jsonx.Slice(jsonx.Map(in, "settings"), "clients") }

func label(c object) string { return jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email")) }

func Build(tag, listen string, port, backend int, cert, key, sni string, first object) object {
	return object{"tag": tag, "listen": listen, "port": port, "protocol": "anytls", "backendPort": backend,
		"settings": object{"clients": []any{first}, "decryption": "none"},
		"streamSettings": object{"network": "raw", "security": "tls", "tlsSettings": object{
			"serverName": sni, "minVersion": "1.2", "alpn": []any{"h2", "http/1.1"},
			"certificates": []any{object{"certificateFile": cert, "keyFile": key}}}},
	}
}

func certFiles(in object) (string, string) {
	entries := jsonx.Slice(jsonx.MapAt(in, "streamSettings", "tlsSettings"), "certificates")
	if len(entries) != 1 {
		return "", ""
	}
	c, _ := entries[0].(object)
	return jsonx.String(c, "certificateFile"), jsonx.String(c, "keyFile")
}

func (inbound) ValidateInbound(in object) error {
	port, _ := jsonx.Int(in, "port")
	backend, _ := jsonx.Int(in, "backendPort")
	if !validate.Tag(jsonx.String(in, "tag")) || net.ParseIP(jsonx.String(in, "listen")) == nil || port < 1 || port > 65535 || backend < 1 || backend > 65535 || port == backend {
		return errors.New("AnyTLS 标签、监听地址或端口无效")
	}
	cert, key := certFiles(in)
	if !protocol.UsesTLS(in) || cert == "" || key == "" || jsonx.String(jsonx.MapAt(in, "streamSettings", "tlsSettings"), "serverName") == "" {
		return errors.New("AnyTLS 需要 TLS 证书、私钥和 SNI")
	}
	if jsonx.String(jsonx.Map(in, "settings"), "decryption") != "none" || protocol.StreamNetwork(in) != "raw" {
		return errors.New("AnyTLS 本机后端配置无效")
	}
	if len(clients(in)) == 0 {
		return errors.New("AnyTLS 至少需要一个用户")
	}
	ids, auths, emails, labels := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, raw := range clients(in) {
		c, _ := raw.(object)
		id := strings.ToLower(jsonx.String(c, "id"))
		pw := jsonx.String(c, "auth")
		email := strings.ToLower(jsonx.String(c, "email"))
		if !validate.UUID(id) || pw == "" || email == "" || !validate.EmailLabel(label(c)) || ids[id] || auths[pw] || emails[email] || labels[label(c)] {
			return errors.New("AnyTLS 用户名、密码或内部标识无效或重复")
		}
		ids[id], auths[pw], emails[email], labels[label(c)] = true, true, true, true
	}
	return nil
}

func (p inbound) Wizard(w *protocol.WizardContext) (*protocol.InboundBuildResult, error) {
	w.Term.WizardStep(2, 4, "传输与安全配置")
	cert, key, sni, err := w.PromptTLSCert()
	if err != nil {
		return nil, err
	}
	w.Term.WizardStep(3, 4, "监听参数与连接地址")
	tag, ip, port, err := protocol.PromptStandardListener(w, "anytls-"+protocol.RandomHex(2), "tcp")
	if err != nil {
		return nil, err
	}
	backend, err := w.SuggestPortExcluding(port)
	if err != nil {
		return nil, err
	}
	w.Term.WizardStep(4, 4, "创建初始访问用户")
	name, err := w.PromptClientLabel(tag, "用户名称", "user-"+protocol.RandomHex(2), "", "anytls")
	if err != nil {
		return nil, err
	}
	c, err := p.BuildClient(&protocol.ClientContext{Term: w.Term, Label: name, GenerateUUID: w.GenerateUUID, RandomPassword: w.RandomPassword})
	if err != nil {
		return nil, err
	}
	return &protocol.InboundBuildResult{Inbound: Build(tag, ip, port, backend, cert, key, sni, c), Host: sni}, nil
}

func password(ctx *protocol.ClientContext, prompt, except string) (string, error) {
	def := ctx.RandomPassword()
	for {
		pw := def
		if !ctx.AssumeYes {
			var err error
			pw, err = ctx.Term.PromptSecret(prompt, def)
			if err != nil {
				return "", err
			}
		}
		used := false
		for _, raw := range clients(ctx.Inbound) {
			c, _ := raw.(object)
			if label(c) != except && jsonx.String(c, "auth") == pw {
				used = true
				break
			}
		}
		if pw != "" && !used {
			return pw, nil
		}
		if ctx.AssumeYes {
			return "", errors.New("生成的密码无效或重复")
		}
		ctx.Term.Warn("密码不能为空或与其他用户重复。")
	}
}

func (inbound) BuildClient(ctx *protocol.ClientContext) (object, error) {
	pw, err := password(ctx, "AnyTLS 密码", "")
	if err != nil {
		return nil, err
	}
	id, err := ctx.GenerateUUID()
	if err != nil {
		return nil, err
	}
	return object{"email": ctx.Label, "auth": pw, "id": id, "level": 0}, nil
}

func (inbound) RotateCredential(ctx *protocol.ClientContext) (string, func(object), error) {
	pw, err := password(ctx, "新密码", ctx.Label)
	if err != nil {
		return "", nil, err
	}
	id, err := ctx.GenerateUUID()
	if err != nil {
		return "", nil, err
	}
	return pw, func(in object) {
		for _, raw := range clients(in) {
			c, _ := raw.(object)
			if label(c) == ctx.Label {
				c["auth"], c["id"] = pw, id
			}
		}
	}, nil
}

func (inbound) CanDeleteClient(in object, _ string) error {
	if len(clients(in)) <= 1 {
		return errors.New("AnyTLS 至少需要保留一个用户")
	}
	return nil
}

func (inbound) ModifyMenuItems(string) []protocol.ExtraMenuItem {
	return []protocol.ExtraMenuItem{{Num: 3, Group: "传输与安全", Label: "更换 TLS 证书"}}
}

func (inbound) ModifyTransport(ctx *protocol.EditContext) error {
	cert, key, sni, err := ctx.PromptTLSCert()
	if err != nil {
		return err
	}
	return ctx.UpdateTLSCert(ctx.Tag, cert, key, sni)
}

func (inbound) ShareCard(ctx *protocol.ShareContext) []protocol.CardRow {
	return []protocol.CardRow{{Key: "协议类型", Value: "AnyTLS"}, {Key: "连接地址", Value: fmt.Sprintf("%s:%d", ctx.URIHost, ctx.SharePort)}, {Key: "SNI", Value: protocol.ShareTLSServerName(ctx.Inbound, ctx.Meta, ctx.Tag, ctx.Host, ctx.PublicHost)}}
}

func (inbound) ShareLinks(ctx *protocol.ShareContext) (bool, string, []protocol.ShareEntry, error) {
	sni := protocol.ShareTLSServerName(ctx.Inbound, ctx.Meta, ctx.Tag, ctx.Host, ctx.PublicHost)
	var links []protocol.ShareEntry
	for _, raw := range clients(ctx.Inbound) {
		c, _ := raw.(object)
		name := label(c)
		if ctx.Filter != "" && ctx.Filter != name {
			continue
		}
		uri := url.URL{Scheme: "anytls", User: url.User(jsonx.String(c, "auth")), Host: ctx.URIHost + ":" + strconv.Itoa(ctx.SharePort), RawQuery: url.Values{"sni": {sni}}.Encode(), Fragment: ctx.Tag + "-" + name}
		links = append(links, protocol.ShareEntry{Label: name, URI: uri.String()})
	}
	return true, "anytls", links, nil
}
