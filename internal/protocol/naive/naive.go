// Package naive terminates NaiveProxy and forwards authenticated streams to
// Xray using a private VLESS identity per user.
package naive

import (
	"net/url"
	"strconv"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/frontend"
)

type object = map[string]any
type inbound struct{ frontend.TLSProfile }

func NewProtocol() protocol.Protocol { return inbound{frontend.NewTLSProfile("naive", "NaiveProxy")} }

func Build(tag, listen string, port, backend int, cert, key, sni string, first object) object {
	return frontend.BuildTLS("naive", tag, listen, port, backend, cert, key, sni, first)
}

func (inbound) ShareLinks(ctx *protocol.ShareContext) (bool, string, []protocol.ShareEntry, error) {
	var links []protocol.ShareEntry
	for _, raw := range frontend.Clients(ctx.Inbound) {
		c, _ := raw.(object)
		name := frontend.Label(c)
		if ctx.Filter != "" && ctx.Filter != name {
			continue
		}
		uri := url.URL{Scheme: "naive+https", User: url.UserPassword(name, jsonx.String(c, "auth")), Host: ctx.URIHost + ":" + strconv.Itoa(ctx.SharePort), Fragment: ctx.Tag + "-" + name}
		links = append(links, protocol.ShareEntry{Label: name, URI: uri.String()})
	}
	return true, "naive", links, nil
}
