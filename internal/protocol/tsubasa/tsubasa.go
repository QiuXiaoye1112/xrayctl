// Package tsubasa terminates Tsubasa v2 Streams on UDP and relays each
// authenticated flow to a private VLESS inbound.
package tsubasa

import (
	"errors"
	"net/url"
	"strconv"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/frontend"
)

type object = map[string]any
type inbound struct{ frontend.Profile }

func NewProtocol() protocol.Protocol {
	return inbound{frontend.Profile{Title: "Tsubasa", CheckTransport: checkTransport}}
}

func checkTransport(in object) error {
	if in["streamSettings"] != nil {
		return errors.New("Tsubasa 不支持额外的 Xray 传输设置")
	}
	if len(frontend.Clients(in)) > 64 {
		return errors.New("Tsubasa 每个入站最多支持 64 个用户")
	}
	return nil
}

func (inbound) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{ID: "tsubasa", DisplayName: "Tsubasa", ShortName: "Tsubasa",
		UserModel: protocol.UserModelClients, CredentialField: "auth", CredentialLabel: "密码",
		DefaultNetwork: "udp", ClientLabelPrompt: "用户名称", ClientConfigLabel: "分享信息"}
}

func (inbound) SocketNetwork(object) string { return "udp" }

func (inbound) ShortName(object) string { return "Tsubasa" }

func (inbound) DisplayName(object) string { return "Tsubasa" }

func (inbound) TransportLabel(object, object) string { return "udp" }

func (inbound) SummaryTransport(object, object) string { return "udp" }

func (inbound) SecurityLabel(object) string { return "Tsubasa v2" }

func (inbound) SummarySecurity(object) string { return "Tsubasa v2" }

func Build(tag, listen string, port, backend int, first object) object {
	return object{"protocol": "tsubasa", "tag": tag, "listen": listen, "port": port, "backendPort": backend,
		"settings": object{"clients": []any{first}, "decryption": "none"}}
}

func (p inbound) Wizard(w *protocol.WizardContext) (*protocol.InboundBuildResult, error) {
	w.Term.WizardStep(2, 3, "监听参数与连接地址")
	tag, ip, port, err := protocol.PromptStandardListener(w, "tsubasa-"+protocol.RandomHex(2), "udp")
	if err != nil {
		return nil, err
	}
	backend, err := w.SuggestPortExcluding(port)
	if err != nil {
		return nil, err
	}
	w.Term.WizardStep(3, 3, "创建初始访问用户")
	name, err := w.PromptClientLabel(tag, "用户名称", "user-"+protocol.RandomHex(2), "", "tsubasa")
	if err != nil {
		return nil, err
	}
	c, err := p.BuildClient(&protocol.ClientContext{Term: w.Term, Label: name, GenerateUUID: w.GenerateUUID, RandomPassword: w.RandomPassword})
	if err != nil {
		return nil, err
	}
	return &protocol.InboundBuildResult{Inbound: Build(tag, ip, port, backend, c), Host: ip}, nil
}

func (inbound) ShareCard(ctx *protocol.ShareContext) []protocol.CardRow {
	return []protocol.CardRow{{Key: "协议类型", Value: "Tsubasa"}, {Key: "连接地址", Value: ctx.URIHost + ":" + strconv.Itoa(ctx.SharePort)}}
}

func (inbound) ShareLinks(ctx *protocol.ShareContext) (bool, string, []protocol.ShareEntry, error) {
	var entries []protocol.ShareEntry
	for _, raw := range frontend.Clients(ctx.Inbound) {
		c, _ := raw.(object)
		name := frontend.Label(c)
		if ctx.Filter != "" && ctx.Filter != name {
			continue
		}
		u := url.URL{Scheme: "tsubasa", User: url.User(jsonx.String(c, "auth")), Host: ctx.URIHost + ":" + strconv.Itoa(ctx.SharePort), Fragment: ctx.Tag + "-" + name}
		entries = append(entries, protocol.ShareEntry{Label: name, URI: u.String()})
	}
	return true, "tsubasa", entries, nil
}
