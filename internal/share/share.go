package share

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/inbound"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

// Generator renders node parameter cards, share links, and Base64 subscriptions
// strictly through the Protocol interface.
type Generator struct {
	Paths          *config.Paths
	Store          *state.Store
	Inbound        *inbound.Manager
	Term           *ui.Terminal
	Protocols      *protocol.Registry
	HopRangeForTag func(tag string) string
}

// New creates a share link Generator.
func New(paths *config.Paths, store *state.Store, inbMgr *inbound.Manager, term *ui.Terminal, protoReg *protocol.Registry) *Generator {
	if protoReg == nil {
		protoReg = store.Protocols
	}
	return &Generator{
		Paths:     paths,
		Store:     store,
		Inbound:   inbMgr,
		Term:      term,
		Protocols: protoReg,
	}
}

// ShareInboundTags returns tags of all valid, supported inbounds.
func (g *Generator) ShareInboundTags() []string {
	cfg, err := g.Store.ReadConfig()
	if err != nil {
		return nil
	}
	var tags []string
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		inb, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if g.Protocols.ValidateInbound(inb) == nil {
			tags = append(tags, jsonx.String(inb, "tag"))
		}
	}
	return tags
}

func (g *Generator) buildShareLinks(tag, filter string) (host, uriHost string, sharePort int, cards []protocol.CardRow, auth bool, scheme string, entries []protocol.ShareEntry, err error) {
	cfg, err := g.Store.ReadConfig()
	if err != nil {
		return "", "", 0, nil, false, "", nil, err
	}
	_, inb := jsonx.FindInbound(cfg, tag)
	if inb == nil {
		return "", "", 0, nil, false, "", nil, fmt.Errorf("找不到入站：%s", tag)
	}
	if err := g.Protocols.ValidateInbound(inb); err != nil {
		return "", "", 0, nil, false, "", nil, errors.New("该入站使用已停止支持的协议或传输；仅允许查看或删除。")
	}
	p, ok := g.Protocols.Get(jsonx.String(inb, "protocol"))
	if !ok {
		return "", "", 0, nil, false, "", nil, errors.New("不支持的协议。")
	}
	host, err = g.Inbound.PublicHostForTag(tag)
	if err != nil {
		return "", "", 0, nil, false, "", nil, err
	}
	uriHost = host
	if strings.Contains(uriHost, ":") && !strings.HasPrefix(uriHost, "[") {
		uriHost = "[" + uriHost + "]"
	}
	meta := g.Store.ReadMetaOrEmpty()
	_, port := g.Inbound.EffectiveSocket(inb, meta)
	sctx := &protocol.ShareContext{
		Tag:            tag,
		Filter:         filter,
		Host:           host,
		URIHost:        uriHost,
		Port:           port,
		SharePort:      port,
		Inbound:        inb,
		Meta:           meta,
		PublicHost:     g.Inbound.PublicHostForTag,
		HopRangeForTag: g.HopRangeForTag,
		RealityPubKey: func(t string) (string, error) {
			priv := jsonx.String(jsonx.MapAt(inb, "streamSettings", "realitySettings"), "privateKey")
			return protocol.DeriveRealityPublicKey(g.Paths.XrayBin, priv)
		},
	}
	sctx.SharePort = p.SharePort(sctx)
	cards = p.ShareCard(sctx)
	auth, scheme, entries, err = p.ShareLinks(sctx)
	return host, uriHost, sctx.SharePort, cards, auth, scheme, entries, err
}

// PrintLinks prints the parameter card and share URIs for tag.
func (g *Generator) PrintLinks(tag, filter string) error {
	if err := g.Store.EnsureConfig(); err != nil {
		return err
	}
	var err error
	if tag == "" {
		tag, err = g.Inbound.SelectInbound(inbound.FilterAll)
		if err != nil {
			return err
		}
	}
	_, uriHost, sharePort, cards, auth, scheme, entries, err := g.buildShareLinks(tag, filter)
	if err != nil {
		return err
	}
	g.Term.Heading(tag + " · 节点交付")
	g.Term.CardOpen("连接参数 · " + tag)
	for _, row := range cards {
		g.Term.CardKV(row.Key, row.Value, 12)
	}
	g.Term.CardClose()

	if auth {
		for i, e := range entries {
			_, _ = fmt.Fprintf(g.Term.Out, "\n  ▸ [%d] 用户: %s\n链接: %s\n", i+1, e.Label, e.URI)
		}
	} else {
		link := fmt.Sprintf("%s://%s:%d#%s", scheme, uriHost, sharePort, url.PathEscape(tag))
		_, _ = fmt.Fprintf(g.Term.Out, "\n  ▸ 用户: 无认证\n链接: %s\n", link)
	}
	_, _ = fmt.Fprintln(g.Term.Out)
	g.Term.Rule(2)
	return nil
}

// PrintAllLinks prints share cards and links for all supported inbounds.
func (g *Generator) PrintAllLinks() error {
	if err := g.Store.EnsureConfig(); err != nil {
		return err
	}
	tags := g.ShareInboundTags()
	if len(tags) == 0 {
		g.Term.Warn("没有可生成分享链接的入站。")
		return nil
	}
	for _, tag := range tags {
		if err := g.PrintLinks(tag, ""); err != nil {
			return err
		}
	}
	return nil
}

// PrintSubscription outputs a Base64-encoded newline-separated URI subscription.
func (g *Generator) PrintSubscription(tag string) error {
	if err := g.Store.EnsureConfig(); err != nil {
		return err
	}
	var tags []string
	if tag != "" {
		tags = []string{tag}
	} else {
		tags = g.ShareInboundTags()
	}
	var links []string
	for _, t := range tags {
		_, uriHost, sharePort, _, auth, scheme, entries, err := g.buildShareLinks(t, "")
		if err != nil {
			if tag != "" {
				return err
			}
			continue
		}
		if auth {
			for _, e := range entries {
				if e.URI != "" {
					links = append(links, e.URI)
				}
			}
		} else {
			links = append(links, fmt.Sprintf("%s://%s:%d#%s", scheme, uriHost, sharePort, url.PathEscape(t)))
		}
	}
	if len(links) == 0 {
		return errors.New("没有可生成订阅的代理分享链接。")
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(strings.Join(links, "\n")))
	_, err := fmt.Fprintln(g.Term.Out, encoded)
	return err
}
