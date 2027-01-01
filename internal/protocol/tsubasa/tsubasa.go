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
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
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
		DefaultNetwork: "udp", SupportsTransportEdit: true, ClientLabelPrompt: "用户名称", ClientConfigLabel: "分享信息"}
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
	w.Term.WizardStep(2, 4, "混淆方式")
	mode, err := chooseMode(w.Term, "")
	if err != nil {
		return nil, err
	}
	w.Term.WizardStep(3, 4, "监听参数与连接地址")
	tag, ip, port, err := protocol.PromptStandardListener(w, "tsubasa-"+protocol.RandomHex(2), "udp")
	if err != nil {
		return nil, err
	}
	backend, err := w.SuggestPortExcluding(port)
	if err != nil {
		return nil, err
	}
	w.Term.WizardStep(4, 4, "创建初始访问用户")
	name, err := w.PromptClientLabel(tag, "用户名称", "user-"+protocol.RandomHex(2), "", "tsubasa")
	if err != nil {
		return nil, err
	}
	c, err := p.BuildClient(&protocol.ClientContext{Term: w.Term, Label: name, GenerateUUID: w.GenerateUUID, RandomPassword: w.RandomPassword})
	if err != nil {
		return nil, err
	}
	return &protocol.InboundBuildResult{Inbound: Build(tag, ip, port, backend, c), Host: ip, MetaPatch: object{modeKey: mode.id}}, nil
}

func (inbound) ShareCard(ctx *protocol.ShareContext) []protocol.CardRow {
	return []protocol.CardRow{{Key: "协议类型", Value: "Tsubasa"}, {Key: "混淆方式", Value: shareMode(ctx.Meta, ctx.Tag).label}, {Key: "连接地址", Value: ctx.URIHost + ":" + strconv.Itoa(ctx.SharePort)}}
}

func (inbound) ShareLinks(ctx *protocol.ShareContext) (bool, string, []protocol.ShareEntry, error) {
	mode := shareMode(ctx.Meta, ctx.Tag)
	var entries []protocol.ShareEntry
	for _, raw := range frontend.Clients(ctx.Inbound) {
		c, _ := raw.(object)
		name := frontend.Label(c)
		if ctx.Filter != "" && ctx.Filter != name {
			continue
		}
		u := url.URL{Scheme: "tsubasa", RawQuery: mode.query, User: url.User(jsonx.String(c, "auth")), Host: ctx.URIHost + ":" + strconv.Itoa(ctx.SharePort), Fragment: ctx.Tag + "-" + name}
		entries = append(entries, protocol.ShareEntry{Label: name, URI: u.String()})
	}
	return true, "tsubasa", entries, nil
}

// The listener detects the wire format per handshake. Keep client choices
// in share metadata so edits never restart Xray or the frontend.
const modeKey = "tsubasaMode"

type clientMode struct{ id, label, query string }

var modes = []clientMode{
	{"none", "无混淆", ""},
	{"quic", "Chrome QUIC 拟态", "look=quic&hello=browser"},
}

func shareMode(meta object, tag string) clientMode {
	id := jsonx.String(jsonx.InboundMeta(meta, tag), modeKey)
	for _, mode := range modes {
		if mode.id == id {
			return mode
		}
	}
	return modes[0]
}

func chooseMode(term *ui.Terminal, current string) (clientMode, error) {
	labels := make([]string, len(modes))
	for i, m := range modes {
		labels[i] = m.label
		if current == m.id {
			labels[i] += "（当前）"
		}
	}
	n, err := term.Select("mode", "", []string{"none", "quic"}, labels...)
	if err != nil {
		return clientMode{}, err
	}
	return modes[n-1], nil
}

func (inbound) ModifyMenuItems(string) []protocol.ExtraMenuItem {
	return []protocol.ExtraMenuItem{{Num: 3, Group: "分享设置", Label: "修改混淆方式"}}
}

func (inbound) ModifyTransport(ctx *protocol.EditContext) error {
	current := shareMode(ctx.Meta, ctx.Tag)
	ctx.Term.Section("混淆方式")
	next, err := chooseMode(ctx.Term, current.id)
	if err != nil || next.id == current.id {
		return err
	}
	if err := ctx.UpdateShareMeta(object{modeKey: next.id}); err != nil {
		return err
	}
	ctx.Term.Info("混淆方式已更新，请重新导入分享链接或刷新订阅。")
	return nil
}
