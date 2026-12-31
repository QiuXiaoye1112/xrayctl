package anytls

import (
	"net/url"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/frontend"
)

func fixture() object {
	return Build("node", "::1", 8443, 17890, "cert", "key", "any.test", object{"email": "internal-id", "xrayctlLabel": "alice", "id": "123e4567-e89b-12d3-a456-426614174001", "auth": "a+b:@ /?"})
}

func TestBackendRoundTripAndShare(t *testing.T) {
	p := NewProtocol()
	reg := protocol.NewRegistry()
	reg.Register(p)
	in := fixture()
	cfg := object{"inbounds": []any{object{"protocol": "vless", "tag": "regular"}, in}}
	data, err := reg.MarshalConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	disk, err := jsonx.DecodeObject(data)
	if err != nil {
		t.Fatal(err)
	}
	_, native := jsonx.FindInbound(disk, "node")
	if native["protocol"] != "vless" || native["listen"] != "127.0.0.1" || native["streamSettings"] != nil || in["protocol"] != "anytls" {
		t.Fatal("frontend not isolated")
	}
	wrong := jsonx.Clone(disk)
	_, bad := jsonx.FindInbound(wrong, "node")
	bad["listen"] = "0.0.0.0"
	if reg.DecodeConfig(wrong) == nil {
		t.Fatal("allowed exposed backend")
	}
	if err := reg.DecodeConfig(disk); err != nil || !jsonx.Equal(cfg, disk) {
		t.Fatal("round trip", err)
	}
	_, _, links, err := p.ShareLinks(&protocol.ShareContext{Inbound: in, Tag: "node", Filter: "alice", Host: "::1", URIHost: "[::1]", SharePort: 8443})
	if err != nil || len(links) != 1 {
		t.Fatal(err)
	}
	u, err := url.Parse(links[0].URI)
	if err != nil || u.Scheme != "anytls" || u.Host != "[::1]:8443" || u.User.Username() != "a+b:@ /?" || u.Query().Get("sni") != "any.test" || u.Fragment != "node-alice" {
		t.Fatal("invalid link", err)
	}
	if strings.Contains(u.String(), "internal-id") || strings.Contains(u.String(), "17890") {
		t.Fatal("leaked backend")
	}
	if p.CanDeleteClient(in, "alice") == nil {
		t.Fatal("last user deletion")
	}
	_, rotate, err := p.RotateCredential(&protocol.ClientContext{Label: "alice", Inbound: in, AssumeYes: true, RandomPassword: func() string { return "new" }, GenerateUUID: func() (string, error) { return "123e4567-e89b-12d3-a456-426614174002", nil }})
	if err != nil {
		t.Fatal(err)
	}
	rotate(in)
	c := frontend.Clients(in)[0].(object)
	if c["auth"] != "new" || c["email"] != "internal-id" || c["id"] != "123e4567-e89b-12d3-a456-426614174002" {
		t.Fatal("rotation changed accounting identity or kept stale credentials")
	}
}

func TestRejectAmbiguousUsers(t *testing.T) {
	for _, key := range []string{"auth", "id", "email", "xrayctlLabel"} {
		in := fixture()
		other := object{"email": "another-id", "xrayctlLabel": "bob", "id": "123e4567-e89b-12d3-a456-426614174002", "auth": "second"}
		other[key] = frontend.Clients(in)[0].(object)[key]
		jsonx.Map(in, "settings")["clients"] = append(frontend.Clients(in), other)
		if NewProtocol().ValidateInbound(in) == nil {
			t.Error("accepted duplicate", key)
		}
	}
}
