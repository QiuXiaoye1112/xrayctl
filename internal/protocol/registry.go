package protocol

import (
	"fmt"
	"strings"
	"sync"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
)

// Registry stores all registered Protocol implementations in deterministic order.
type Registry struct {
	mu    sync.RWMutex
	order []string
	items map[string]Protocol
}

// NewRegistry creates an empty Protocol Registry.
func NewRegistry() *Registry {
	return &Registry{items: map[string]Protocol{}}
}

// Register adds or replaces a Protocol implementation.
func (r *Registry) Register(p Protocol) {
	if p == nil {
		return
	}
	id := p.Capabilities().ID
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.items[id]; !exists {
		r.order = append(r.order, id)
	}
	r.items[id] = p
}

// Clear removes all registered protocols (useful for isolated tests).
func (r *Registry) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.order = nil
	r.items = map[string]Protocol{}
}

// Get returns the protocol with the given ID.
func (r *Registry) Get(id string) (Protocol, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.items[id]
	return p, ok
}

// All returns all registered protocols in registration order.
func (r *Registry) All() []Protocol {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Protocol, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.items[id])
	}
	return out
}

// IDs returns registered protocol IDs in registration order.
func (r *Registry) IDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, len(r.order))
	copy(out, r.order)
	return out
}

// DisplayList returns display names joined by "、" for CLI help output.
func (r *Registry) DisplayList() string {
	var names []string
	for _, p := range r.All() {
		caps := p.Capabilities()
		if caps.DisplayName != "" {
			names = append(names, caps.DisplayName)
		} else {
			names = append(names, strings.ToUpper(caps.ID))
		}
	}
	return strings.Join(names, "、")
}

// IsKnown reports whether id is a registered protocol.
func (r *Registry) IsKnown(id string) bool {
	_, ok := r.Get(id)
	return ok
}

// BaseUserModel returns the protocol's declared UserModel regardless of inbound state.
func (r *Registry) BaseUserModel(id string) UserModel {
	p, ok := r.Get(id)
	if !ok {
		return UserModelNone
	}
	m := p.Capabilities().UserModel
	if m == "" {
		return UserModelClients
	}
	return m
}

// ActiveUserModel returns the inbound's active UserModel if eligible, else UserModelNone.
func (r *Registry) ActiveUserModel(inbound map[string]any) UserModel {
	id := jsonx.String(inbound, "protocol")
	p, ok := r.Get(id)
	if !ok || !p.IsUserEligible(inbound) {
		return UserModelNone
	}
	return p.Capabilities().UserModel
}

// ValidateInbound checks whether inbound uses a supported protocol and valid schema.
func (r *Registry) ValidateInbound(inbound map[string]any) error {
	id := jsonx.String(inbound, "protocol")
	p, ok := r.Get(id)
	if !ok {
		return fmt.Errorf("不支持的协议：%s", id)
	}
	return p.ValidateInbound(inbound)
}

// SocketNetwork returns the listening network spec ("tcp", "udp", "tcp,udp") for inbound.
func (r *Registry) SocketNetwork(inbound map[string]any) string {
	id := jsonx.String(inbound, "protocol")
	if p, ok := r.Get(id); ok {
		if n := p.SocketNetwork(inbound); n != "" {
			return n
		}
	}
	return "tcp"
}

// ClientListKey selects the protocol's settings key for both reads and edits.
func (r *Registry) ClientListKey(inbound map[string]any) string {
	if p, ok := r.Get(jsonx.String(inbound, "protocol")); ok {
		return p.ClientListKey(inbound)
	}
	return "clients"
}

func (r *Registry) ClientList(inbound map[string]any) []any {
	return jsonx.Slice(jsonx.Map(inbound, "settings"), r.ClientListKey(inbound))
}

// ExtractUsers extracts authenticated users uniformly across clients and accounts models.
func (r *Registry) ExtractUsers(inbound map[string]any) []AuthUser {
	model := r.ActiveUserModel(inbound)
	settings := jsonx.Map(inbound, "settings")
	switch model {
	case UserModelClients:
		raw := r.ClientList(inbound)
		users := make([]AuthUser, 0, len(raw))
		for _, item := range raw {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			email := jsonx.String(m, "email")
			_, hasLabel := m["xrayctlLabel"]
			label := jsonx.String(m, "xrayctlLabel")
			if label == "" {
				label = email
			}
			lvl, _ := jsonx.Int(m, "level")
			users = append(users, AuthUser{
				ID:              email,
				RawID:           email,
				Label:           label,
				HasManagedLabel: hasLabel && m["xrayctlLabel"] != nil,
				Model:           UserModelClients,
				Level:           lvl,
			})
		}
		return users
	case UserModelAccounts:
		raw := jsonx.Slice(settings, "accounts")
		if len(raw) == 0 {
			raw = jsonx.Slice(settings, "users")
		}
		users := make([]AuthUser, 0, len(raw))
		for _, item := range raw {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			u := jsonx.String(m, "user")
			pw := jsonx.String(m, "pass")
			users = append(users, AuthUser{
				ID:              u,
				RawID:           u,
				Label:           u,
				HasManagedLabel: true,
				Pass:            pw,
				Model:           UserModelAccounts,
			})
		}
		return users
	default:
		return nil
	}
}

// HasAuthUsers reports whether inbound currently has at least one eligible authenticated user.
func (r *Registry) HasAuthUsers(inbound map[string]any) bool {
	return len(r.ExtractUsers(inbound)) > 0
}

// UserCount returns the total number of configured clients/accounts on inbound.
func (r *Registry) UserCount(inbound map[string]any) int {
	id := jsonx.String(inbound, "protocol")
	settings := jsonx.Map(inbound, "settings")
	if r.BaseUserModel(id) == UserModelClients {
		return len(r.ClientList(inbound))
	}
	raw := jsonx.Slice(settings, "accounts")
	if len(raw) == 0 {
		raw = jsonx.Slice(settings, "users")
	}
	return len(raw)
}

// Summarize produces an InboundSummary using the registered protocol and an
// optional effective-socket callback (typically extension.Registry.EffectiveSocket).
func (r *Registry) Summarize(inbound, meta map[string]any, effSocket func(inb, meta map[string]any) (string, int)) InboundSummary {
	tag := jsonx.String(inbound, "tag")
	rawProto := jsonx.String(inbound, "protocol")
	listen := jsonx.StringOr(inbound, "listen", "0.0.0.0")
	port, _ := jsonx.Int(inbound, "port")
	if effSocket != nil {
		listen, port = effSocket(inbound, meta)
	}
	s := InboundSummary{
		Tag:              tag,
		RawProtocol:      rawProto,
		ShortName:        rawProto,
		DisplayName:      strings.ToUpper(rawProto),
		Port:             port,
		Listen:           listen,
		Transport:        "-",
		SummaryTransport: "-",
		Security:         "none",
		SummarySecurity:  "none",
		UserCount:        r.UserCount(inbound),
	}
	if p, ok := r.Get(rawProto); ok {
		s.ShortName = p.ShortName(inbound)
		s.DisplayName = p.DisplayName(inbound)
		s.Transport = p.TransportLabel(inbound, meta)
		s.SummaryTransport = p.SummaryTransport(inbound, meta)
		s.Security = p.SecurityLabel(inbound)
		s.SummarySecurity = p.SummarySecurity(inbound)
	}
	return s
}

// TLSALPN returns the ALPN list for a protocol and transport method.
func (r *Registry) TLSALPN(protocolID, method string) []string {
	if p, ok := r.Get(protocolID); ok {
		return p.TLSALPN(method)
	}
	if method == "websocket" {
		return []string{"http/1.1"}
	}
	return []string{"h2", "http/1.1"}
}
