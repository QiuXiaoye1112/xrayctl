// Package frontend shares local VLESS identities and service management across protocol frontends.
package frontend

import (
	"errors"
	"net"
	"strings"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

type Profile struct {
	protocol.BaseProtocol
	Title          string
	CheckTransport func(object) error
}

func Clients(in object) []any { return jsonx.Slice(jsonx.Map(in, "settings"), "clients") }

func Label(c object) string { return jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email")) }

func (p Profile) ValidateInbound(in object) error {
	port, _ := jsonx.Int(in, "port")
	backend, _ := jsonx.Int(in, "backendPort")
	if !validate.Tag(jsonx.String(in, "tag")) || net.ParseIP(jsonx.String(in, "listen")) == nil || port < 1 || port > 65535 || backend < 1 || backend > 65535 || port == backend {
		return errors.New(p.Title + " 标签、监听地址或端口无效")
	}
	if err := p.CheckTransport(in); err != nil {
		return err
	}
	if jsonx.String(jsonx.Map(in, "settings"), "decryption") != "none" {
		return errors.New(p.Title + " 本机后端配置无效")
	}
	if len(Clients(in)) == 0 {
		return errors.New(p.Title + " 至少需要一个用户")
	}
	ids, auths, emails, labels := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, raw := range Clients(in) {
		c, _ := raw.(object)
		id := strings.ToLower(jsonx.String(c, "id"))
		pw := jsonx.String(c, "auth")
		email := strings.ToLower(jsonx.String(c, "email"))
		if !validate.UUID(id) || pw == "" || email == "" || !validate.EmailLabel(Label(c)) || ids[id] || auths[pw] || emails[email] || labels[Label(c)] {
			return errors.New(p.Title + " 用户名、密码或内部标识无效或重复")
		}
		ids[id], auths[pw], emails[email], labels[Label(c)] = true, true, true, true
	}
	return nil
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
		for _, raw := range Clients(ctx.Inbound) {
			c, _ := raw.(object)
			if Label(c) != except && jsonx.String(c, "auth") == pw {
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

func (p Profile) BuildClient(ctx *protocol.ClientContext) (object, error) {
	pw, err := password(ctx, p.Title+" 密码", "")
	if err != nil {
		return nil, err
	}
	id, err := ctx.GenerateUUID()
	if err != nil {
		return nil, err
	}
	return object{"email": ctx.Label, "auth": pw, "id": id, "level": 0}, nil
}

func (p Profile) RotateCredential(ctx *protocol.ClientContext) (string, func(object), error) {
	pw, err := password(ctx, "新密码", ctx.Label)
	if err != nil {
		return "", nil, err
	}
	id, err := ctx.GenerateUUID()
	if err != nil {
		return "", nil, err
	}
	return pw, func(in object) {
		for _, raw := range Clients(in) {
			c, _ := raw.(object)
			if Label(c) == ctx.Label {
				c["auth"], c["id"] = pw, id
			}
		}
	}, nil
}

func (p Profile) CanDeleteClient(in object, _ string) error {
	if len(Clients(in)) <= 1 {
		return errors.New(p.Title + " 至少需要保留一个用户")
	}
	return nil
}
