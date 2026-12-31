package frontend

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
)

type TLSProfile struct {
	Profile
	ID string
}

func NewTLSProfile(id, title string) TLSProfile {
	return TLSProfile{Profile: Profile{Title: title, CheckTransport: func(in object) error { return checkTransport(title, in) }}, ID: id}
}

func NewTLSManager(store *state.Store, id, title string) *Manager {
	return &Manager{Store: store, ID: id, Title: title, Check: func(in object) error {
		if _, err := tls.LoadX509KeyPair(CertFiles(in)); err != nil {
			return fmt.Errorf("%s 证书无效：%w", title, err)
		}
		return nil
	}}
}

// TLSConfig keeps the last usable certificate during non-atomic renewals.
func TLSConfig(in object) (*tls.Config, func(context.Context), error) {
	cert, key := CertFiles(in)
	var current atomic.Pointer[tls.Certificate]
	reload := func() error {
		pair, err := tls.LoadX509KeyPair(cert, key)
		if err == nil {
			current.Store(&pair)
		}
		return err
	}
	if err := reload(); err != nil {
		return nil, nil, err
	}
	watch := func(ctx context.Context) {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := reload(); err != nil {
					log.Printf("证书重载失败，保留上次可用证书：%v", err)
				}
			}
		}
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: jsonx.StringSlice(jsonx.MapAt(in, "streamSettings", "tlsSettings"), "alpn"), GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return current.Load(), nil }}, watch, nil
}

func (p TLSProfile) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		ID: p.ID, DisplayName: p.Title, ShortName: p.Title, UserModel: protocol.UserModelClients,
		CredentialField: "auth", CredentialLabel: "密码", DefaultNetwork: "tcp", ClientLabelPrompt: "用户名称", ClientConfigLabel: "分享信息", SupportsStream: true, SupportsTransportEdit: true,
	}
}

func (p TLSProfile) SocketNetwork(object) string { return "tcp" }

func (p TLSProfile) ShortName(object) string { return p.Title }

func (p TLSProfile) DisplayName(object) string { return p.Title }

func (p TLSProfile) TransportLabel(object, object) string { return "tcp" }

func (p TLSProfile) SummaryTransport(object, object) string { return "tcp" }

func (p TLSProfile) SecurityLabel(object) string { return "tls" }

func (p TLSProfile) SummarySecurity(object) string { return "tls" }

func BuildTLS(id string, tag, listen string, port, backend int, cert, key, sni string, first object) object {
	return object{"tag": tag, "listen": listen, "port": port, "protocol": id, "backendPort": backend,
		"settings": object{"clients": []any{first}, "decryption": "none"},
		"streamSettings": object{"network": "raw", "security": "tls", "tlsSettings": object{
			"serverName": sni, "minVersion": "1.2", "alpn": []any{"h2", "http/1.1"},
			"certificates": []any{object{"certificateFile": cert, "keyFile": key}}}},
	}
}

func CertFiles(in object) (string, string) {
	entries := jsonx.Slice(jsonx.MapAt(in, "streamSettings", "tlsSettings"), "certificates")
	if len(entries) != 1 {
		return "", ""
	}
	c, _ := entries[0].(object)
	return jsonx.String(c, "certificateFile"), jsonx.String(c, "keyFile")
}

func checkTransport(title string, in object) error {
	cert, key := CertFiles(in)
	if protocol.StreamNetwork(in) != "raw" || !protocol.UsesTLS(in) || cert == "" || key == "" || jsonx.String(jsonx.MapAt(in, "streamSettings", "tlsSettings"), "serverName") == "" {
		return errors.New(title + " 需要 TLS 证书、私钥和 SNI")
	}
	return nil
}

func (p TLSProfile) Wizard(w *protocol.WizardContext) (*protocol.InboundBuildResult, error) {
	return p.WizardWithSettings(w, nil)
}

// WizardWithSettings optionally configures the inbound before creating its first user.
func (p TLSProfile) WizardWithSettings(w *protocol.WizardContext, configure func(object) error) (*protocol.InboundBuildResult, error) {
	total := 4
	if configure != nil {
		total++
	}
	w.Term.WizardStep(2, total, "传输与安全配置")
	cert, key, sni, err := w.PromptTLSCert()
	if err != nil {
		return nil, err
	}
	w.Term.WizardStep(3, total, "监听参数与连接地址")
	tag, ip, port, err := protocol.PromptStandardListener(w, p.ID+"-"+protocol.RandomHex(2), "tcp")
	if err != nil {
		return nil, err
	}
	backend, err := w.SuggestPortExcluding(port)
	if err != nil {
		return nil, err
	}
	in := BuildTLS(p.ID, tag, ip, port, backend, cert, key, sni, nil)
	if configure != nil {
		if err := configure(in); err != nil {
			return nil, err
		}
	}
	w.Term.WizardStep(total, total, "创建初始访问用户")
	name, err := w.PromptClientLabel(tag, "用户名称", "user-"+protocol.RandomHex(2), "", p.ID)
	if err != nil {
		return nil, err
	}
	c, err := p.BuildClient(&protocol.ClientContext{Term: w.Term, Label: name, GenerateUUID: w.GenerateUUID, RandomPassword: w.RandomPassword})
	if err != nil {
		return nil, err
	}
	Clients(in)[0] = c
	return &protocol.InboundBuildResult{Inbound: in, Host: sni}, nil
}

func (p TLSProfile) ModifyMenuItems(string) []protocol.ExtraMenuItem {
	return []protocol.ExtraMenuItem{{Num: 3, Group: "传输与安全", Label: "更换 TLS 证书"}}
}

func (p TLSProfile) ModifyTransport(ctx *protocol.EditContext) error {
	cert, key, sni, err := ctx.PromptTLSCert()
	if err != nil {
		return err
	}
	return ctx.UpdateTLSCert(ctx.Tag, cert, key, sni)
}

func (p TLSProfile) ShareCard(ctx *protocol.ShareContext) []protocol.CardRow {
	return []protocol.CardRow{{Key: "协议类型", Value: p.Title}, {Key: "连接地址", Value: fmt.Sprintf("%s:%d", ctx.URIHost, ctx.SharePort)}, {Key: "SNI", Value: protocol.ShareTLSServerName(ctx.Inbound, ctx.Meta, ctx.Tag, ctx.Host, ctx.PublicHost)}}
}
