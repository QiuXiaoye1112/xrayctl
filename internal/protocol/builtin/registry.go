package builtin

import (
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/anytls"
	httpproto "github.com/QiuXiaoye1112/xrayctl/internal/protocol/http"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/hysteria2"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/naive"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/shadowsocks"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/socks"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/tsubasa"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/vless"
)

// NewRegistry returns an independent registry in CLI menu order.
func NewRegistry() *protocol.Registry {
	r := protocol.NewRegistry()
	r.Register(vless.NewProtocol())
	r.Register(anytls.NewProtocol())
	r.Register(naive.NewProtocol())
	r.Register(shadowsocks.NewProtocol())
	r.Register(hysteria2.NewProtocol())
	r.Register(tsubasa.NewProtocol())
	r.Register(socks.NewProtocol())
	r.Register(httpproto.NewProtocol())
	return r
}

// NormalizeOptions resolves CLI names to registry IDs and supplies wizard defaults.
func NormalizeOptions(v map[string]string) {
	switch v["protocol"] {
	case "socks5":
		v["protocol"] = "socks"
	case "ss2022":
		v["protocol"] = "shadowsocks"
	case "hy2", "hysteria2":
		v["protocol"] = "hysteria"
	}

	switch v["protocol"] {
	case "hysteria":
		v["port-mode"] = "normal"
		if v["range"] != "" {
			v["port-mode"] = "hop"
		}
	case "shadowsocks":
		if v["obfs"] == "" {
			v["obfs"] = "off"
		}
	case "tsubasa":
		if v["mode"] == "" {
			v["mode"] = "none"
		}
	}

}
