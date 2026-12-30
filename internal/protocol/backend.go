package protocol

import (
	"fmt"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
)

// LocalBackend maps a managed frontend to a native Xray inbound. The user
// list stays on the native inbound so accounting and routing share one ID.
type LocalBackend interface {
	EncodeBackend(in map[string]any) error
	DecodeBackend(in map[string]any) error
}

// MarshalConfig leaves the in-memory candidate untouched, including on failure.
func (r *Registry) MarshalConfig(cfg map[string]any) ([]byte, error) {
	var copyCfg map[string]any
	for i, raw := range jsonx.Slice(cfg, "inbounds") {
		in, _ := raw.(map[string]any)
		if _, exists := in["xrayctlFrontend"]; exists {
			return nil, fmt.Errorf("配置包含未解码的前端：%s", jsonx.String(in, "tag"))
		}
		p, _ := r.Get(jsonx.String(in, "protocol"))
		backend, ok := p.(LocalBackend)
		if !ok {
			continue
		}
		if copyCfg == nil {
			copyCfg = jsonx.Clone(cfg)
		}
		target := jsonx.Slice(copyCfg, "inbounds")[i].(map[string]any)
		if err := backend.EncodeBackend(target); err != nil {
			return nil, err
		}
	}
	if copyCfg != nil {
		cfg = copyCfg
	}
	return jsonx.MarshalPretty(cfg)
}

// DecodeConfig is only used with freshly parsed on-disk Xray configs.
func (r *Registry) DecodeConfig(cfg map[string]any) error {
	for _, raw := range jsonx.Slice(cfg, "inbounds") {
		in, _ := raw.(map[string]any)
		if _, exists := in["xrayctlFrontend"]; !exists {
			continue
		}
		p, _ := r.Get(jsonx.String(jsonx.Map(in, "xrayctlFrontend"), "protocol"))
		backend, ok := p.(LocalBackend)
		if !ok {
			return fmt.Errorf("不支持的入站前端：%s", jsonx.String(in, "tag"))
		}
		if err := backend.DecodeBackend(in); err != nil {
			return err
		}
	}
	return nil
}
