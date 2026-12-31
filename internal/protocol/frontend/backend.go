package frontend

import (
	"errors"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
)

func (p Profile) EncodeBackend(in object) error {
	if err := p.ValidateInbound(in); err != nil {
		return err
	}
	front := object{}
	for _, k := range []string{"protocol", "listen", "port", "streamSettings"} {
		if value, ok := in[k]; ok {
			front[k] = value
		}
		delete(in, k)
	}
	in["xrayctlFrontend"] = front
	in["protocol"], in["listen"], in["port"] = "vless", "127.0.0.1", in["backendPort"]
	delete(in, "backendPort")
	return nil
}

func (p Profile) DecodeBackend(in object) error {
	if jsonx.String(in, "protocol") != "vless" || jsonx.String(in, "listen") != "127.0.0.1" || in["streamSettings"] != nil {
		return errors.New(p.Title + " 后端必须是仅监听 127.0.0.1 的本机 VLESS 入站")
	}
	front := jsonx.Map(in, "xrayctlFrontend")
	in["backendPort"] = in["port"]
	for _, k := range []string{"protocol", "listen", "port", "streamSettings"} {
		delete(in, k)
		if value, ok := front[k]; ok {
			in[k] = value
		}
	}
	delete(in, "xrayctlFrontend")
	return p.ValidateInbound(in)
}
