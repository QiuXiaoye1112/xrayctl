package extension

import (
	"fmt"
	"sync"
)

// CardRow represents a key-value display row contributed by an extension.
type CardRow struct {
	Key   string
	Value string
}

// AddressChangeRequest passes context when modifying an inbound address or port.
type AddressChangeRequest struct {
	Tag      string
	EditMode string // "address", "port", or "both"
	Address  string
	Port     int
	Network  string
	Cfg      map[string]any
	Meta     map[string]any
	MetaOut  map[string]any
}

// TxContext carries transaction state across prepare/after-write/after-restart/rollback.
type TxContext struct {
	CandidateCfg   map[string]any
	SourceMeta     map[string]any
	ConfigSnapshot map[string]any
	MetaSnapshot   map[string]any
	OldActive      bool
	MetaMutator    string
	MutatorTag     string
	MetaPatch      map[string]any
	ListenerChange bool
	Scratch        map[string]any
}

// UninstallStep executes a single labeled cleanup action.
type UninstallStep func(label string, fn func() error)

// Extension defines the uniform contract for protocol-adjacent sidecar or
// host-level extensions (e.g. HTTP obfuscation relays, UDP port hopping NAT).
type Extension interface {
	Name() string

	// Socket & port integration
	EffectiveSocket(inbound map[string]any, meta map[string]any) (listen string, port int, ok bool)
	OwnSocketMatch(tag string, details string, meta map[string]any) bool
	PortReserved(port int, address string, exceptTag string, cfg, meta map[string]any) bool
	ValidatePortConflict(port int, address, network, exceptTag string, cfg, meta map[string]any) error
	ValidateAddressChange(tag, editMode, address string, port int, network string, cfg, meta map[string]any) error
	PrepareAddressChange(req *AddressChangeRequest) (configMutated bool, err error)

	// Inbound lifecycle
	PreAdd(tag string, metaPatch map[string]any) error
	PostAdd(tag string, inbound map[string]any, metaPatch map[string]any)
	PostRename(oldTag, newTag string)
	PostDelete(tag string)
	TransformMetaOnRename(inboundMeta map[string]any, oldTag, newTag string)

	// Transaction & restore lifecycle
	TxPrepare(ctx *TxContext) error
	TxAfterWrite(ctx *TxContext) error
	TxAfterRestart(ctx *TxContext) error
	TxRollback(ctx *TxContext) error
	RestoreVerify(cfg, meta map[string]any) error
	RestoreRollback(cfg, meta map[string]any) error
	RestorePost(cfg, meta map[string]any)

	// Service, status, logs, summary
	PostXrayInstall()
	ServiceAction(phase string, action string)
	StatusCardRows() []CardRow
	StatusDetail()
	ShowLogs(lines int) error
	NodeSummaryExtra(tag string, inbound, meta map[string]any) []CardRow

	// Uninstall
	Uninstall(phase string, metaSnapshot map[string]any, step UninstallStep)
	ResidualPaths() []string
}

// BaseExtension provides default no-op implementations so extensions only
// override the hooks they actually need.
type BaseExtension struct{}

func (BaseExtension) EffectiveSocket(map[string]any, map[string]any) (string, int, bool) {
	return "", 0, false
}
func (BaseExtension) OwnSocketMatch(string, string, map[string]any) bool { return false }
func (BaseExtension) PortReserved(int, string, string, map[string]any, map[string]any) bool {
	return false
}
func (BaseExtension) ValidatePortConflict(int, string, string, string, map[string]any, map[string]any) error {
	return nil
}
func (BaseExtension) ValidateAddressChange(string, string, string, int, string, map[string]any, map[string]any) error {
	return nil
}
func (BaseExtension) PrepareAddressChange(*AddressChangeRequest) (bool, error) { return false, nil }
func (BaseExtension) PreAdd(string, map[string]any) error                      { return nil }
func (BaseExtension) PostAdd(string, map[string]any, map[string]any)           {}
func (BaseExtension) PostRename(string, string)                                {}
func (BaseExtension) PostDelete(string)                                        {}
func (BaseExtension) TransformMetaOnRename(map[string]any, string, string)     {}
func (BaseExtension) TxPrepare(*TxContext) error                               { return nil }
func (BaseExtension) TxAfterWrite(*TxContext) error                            { return nil }
func (BaseExtension) TxAfterRestart(*TxContext) error                          { return nil }
func (BaseExtension) TxRollback(*TxContext) error                              { return nil }
func (BaseExtension) RestoreVerify(map[string]any, map[string]any) error       { return nil }
func (BaseExtension) RestoreRollback(map[string]any, map[string]any) error     { return nil }
func (BaseExtension) RestorePost(map[string]any, map[string]any)               {}
func (BaseExtension) PostXrayInstall()                                         {}
func (BaseExtension) ServiceAction(string, string)                             {}
func (BaseExtension) StatusCardRows() []CardRow                                { return nil }
func (BaseExtension) StatusDetail()                                            {}
func (BaseExtension) ShowLogs(int) error                                       { return nil }
func (BaseExtension) NodeSummaryExtra(string, map[string]any, map[string]any) []CardRow {
	return nil
}
func (BaseExtension) Uninstall(string, map[string]any, UninstallStep) {}
func (BaseExtension) ResidualPaths() []string                         { return nil }

// Registry stores registered runtime extensions in deterministic order.
type Registry struct {
	mu   sync.RWMutex
	list []Extension
	byID map[string]int
}

// NewRegistry creates an empty extension Registry.
func NewRegistry() *Registry {
	return &Registry{byID: map[string]int{}}
}

// Register adds or replaces an extension preserving initial insertion order.
func (r *Registry) Register(ext Extension) {
	if ext == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if idx, ok := r.byID[ext.Name()]; ok {
		r.list[idx] = ext
		return
	}
	r.byID[ext.Name()] = len(r.list)
	r.list = append(r.list, ext)
}

// Clear removes all registered extensions (useful in unit tests).
func (r *Registry) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.list = nil
	r.byID = map[string]int{}
}

// All returns a snapshot slice of registered extensions in order.
func (r *Registry) All() []Extension {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Extension, len(r.list))
	copy(out, r.list)
	return out
}

// EffectiveSocket returns the first extension-overridden socket, or the raw inbound listen/port.
func (r *Registry) EffectiveSocket(inbound, meta map[string]any) (string, int) {
	for _, ext := range r.All() {
		if listen, port, ok := ext.EffectiveSocket(inbound, meta); ok {
			return listen, port
		}
	}
	listen, _ := inbound["listen"].(string)
	if listen == "" {
		listen = "0.0.0.0"
	}
	port := 0
	if v, ok := inbound["port"].(interface{ Int64() (int64, error) }); ok {
		if n, err := v.Int64(); err == nil {
			port = int(n)
		}
	} else if f, ok := inbound["port"].(float64); ok {
		port = int(f)
	} else if i, ok := inbound["port"].(int); ok {
		port = i
	}
	return listen, port
}

// OwnSocketMatch returns true if any extension recognizes details as belonging to tag.
func (r *Registry) OwnSocketMatch(tag, details string, meta map[string]any) bool {
	for _, ext := range r.All() {
		if ext.OwnSocketMatch(tag, details, meta) {
			return true
		}
	}
	return false
}

// PortReserved returns true if any extension reserves port on address.
func (r *Registry) PortReserved(port int, address, exceptTag string, cfg, meta map[string]any) bool {
	for _, ext := range r.All() {
		if ext.PortReserved(port, address, exceptTag, cfg, meta) {
			return true
		}
	}
	return false
}

// ValidatePortConflict returns the first conflict error from registered extensions.
func (r *Registry) ValidatePortConflict(port int, address, network, exceptTag string, cfg, meta map[string]any) error {
	for _, ext := range r.All() {
		if err := ext.ValidatePortConflict(port, address, network, exceptTag, cfg, meta); err != nil {
			return err
		}
	}
	return nil
}

// ValidateAddressChange checks all extensions before committing an address/port change.
func (r *Registry) ValidateAddressChange(tag, editMode, address string, port int, network string, cfg, meta map[string]any) error {
	for _, ext := range r.All() {
		if err := ext.ValidateAddressChange(tag, editMode, address, port, network, cfg, meta); err != nil {
			return err
		}
	}
	return nil
}

// TransformMetaOnRename allows every extension to adjust its metadata on inbound rename.
func (r *Registry) TransformMetaOnRename(inboundMeta map[string]any, oldTag, newTag string) {
	for _, ext := range r.All() {
		ext.TransformMetaOnRename(inboundMeta, oldTag, newTag)
	}
}

// ResidualPaths aggregates residual paths reported by all extensions.
func (r *Registry) ResidualPaths() []string {
	var paths []string
	for _, ext := range r.All() {
		paths = append(paths, ext.ResidualPaths()...)
	}
	return paths
}

// DefaultRegistry is the global runtime extension registry used by the CLI.
var DefaultRegistry = NewRegistry()

// Helper to ensure errors carry extension context if desired.
func WrapErr(ext Extension, op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("extension %s %s: %w", ext.Name(), op, err)
}
