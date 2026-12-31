package tsubasa

import (
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

func TestWizardBackendAndShare(t *testing.T) {
	p := NewProtocol()
	term := ui.NewDefault()
	term.In = strings.NewReader("2\na+b:@ /?\n")
	term.Out = io.Discard
	res, err := p.Wizard(&protocol.WizardContext{
		Term:      term,
		PromptTag: func(string) (string, error) { return "node", nil },
		PromptIP:  func(string) (string, error) { return "::1", nil },
		PromptPort: func(_ int, _, _, network string) (int, error) {
			if network != "udp" {
				t.Fatal(network)
			}
			return 8443, nil
		},
		SuggestPortExcluding: func(n int) (int, error) {
			if n != 8443 {
				t.Fatal(n)
			}
			return 17890, nil
		},
		PromptClientLabel: func(_, _, _, _, id string) (string, error) {
			if id != "tsubasa" {
				t.Fatal(id)
			}
			return "测试用户", nil
		},
		GenerateUUID:   func() (string, error) { return protocol.GenerateUUID(""), nil },
		RandomPassword: func() string { return "fallback" },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(modes) != 2 || modes[0].id != "none" || res.MetaPatch[modeKey] != "quic" {
		t.Fatal("unexpected choices or metadata", res.MetaPatch)
	}
	in := res.Inbound
	reg := protocol.NewRegistry()
	reg.Register(p)
	cfg := object{"inbounds": []any{in}}
	data, err := reg.MarshalConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := jsonx.DecodeObject(data)
	if err != nil {
		t.Fatal(err)
	}
	_, native := jsonx.FindInbound(disk, "node")
	port, _ := jsonx.Int(native, "port")
	if native["protocol"] != "vless" || native["listen"] != "127.0.0.1" || port != 17890 || in["protocol"] != "tsubasa" {
		t.Fatal("backend not isolated")
	}
	if err = reg.DecodeConfig(disk); err != nil || !jsonx.Equal(cfg, disk) {
		t.Fatal("roundtrip", err)
	}
	_, _, links, err := p.ShareLinks(&protocol.ShareContext{Meta: object{"inbounds": object{"node": res.MetaPatch}}, Inbound: in, Tag: "node", Filter: "测试用户", URIHost: "[::1]", SharePort: 8443})
	if err != nil || len(links) != 1 {
		t.Fatal(err)
	}
	u, err := url.Parse(links[0].URI)
	if err != nil || u.Scheme != "tsubasa" || u.User.Username() != "a+b:@ /?" || u.Host != "[::1]:8443" || u.Fragment != "node-测试用户" || u.RawQuery != "look=quic&hello=browser" {
		t.Fatal("invalid link", err)
	}
}

func TestCredentialLimit(t *testing.T) {
	in := Build("node", "127.0.0.1", 8443, 17890, nil)
	var users []any
	for i := 0; i < 65; i++ {
		name := fmt.Sprintf("user%d", i)
		users = append(users, object{"email": name, "id": protocol.GenerateUUID(""), "auth": "pw-" + name})
	}
	settings := jsonx.Map(in, "settings")
	settings["clients"] = users[:64]
	if err := NewProtocol().ValidateInbound(in); err != nil {
		t.Fatal(err)
	}
	settings["clients"] = users
	if NewProtocol().ValidateInbound(in) == nil {
		t.Fatal("accepted 65 users")
	}
}
