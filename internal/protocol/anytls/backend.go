package anytls

import (
	"errors"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
)

func (p inbound) EncodeBackend(in object) error {
	if err := p.ValidateInbound(in); err != nil {
		return err
	}
	front := object{}
	for _, k := range []string{"protocol", "listen", "port", "streamSettings"} {
		front[k] = in[k]
		delete(in, k)
	}
	in["xrayctlFrontend"] = front
	in["protocol"], in["listen"], in["port"] = "vless", "127.0.0.1", in["backendPort"]
	delete(in, "backendPort")
	return nil
}

func (p inbound) DecodeBackend(in object) error {
	if jsonx.String(in, "protocol") != "vless" || jsonx.String(in, "listen") != "127.0.0.1" || in["streamSettings"] != nil {
		return errors.New("AnyTLS 后端必须是仅监听 127.0.0.1 的本机 VLESS 入站")
	}
	front := jsonx.Map(in, "xrayctlFrontend")
	in["backendPort"] = in["port"]
	for _, k := range []string{"protocol", "listen", "port", "streamSettings"} {
		in[k] = front[k]
	}
	delete(in, "xrayctlFrontend")
	return p.ValidateInbound(in)
}
