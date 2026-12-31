package frontend

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
)

type runner struct {
	fail     bool
	commands []string
}

func (r *runner) LookPath(s string) (string, error) { return s, nil }

func (r *runner) Run(_ context.Context, cmd string, args ...string) (platform.CmdResult, error) {
	line := cmd + " " + strings.Join(args, " ")
	r.commands = append(r.commands, line)
	if r.fail && strings.Contains(line, "restart xrayctl-") {
		r.fail = false
		return platform.CmdResult{}, errors.New("start failed")
	}
	return platform.CmdResult{}, nil
}

func TestServiceLifecycle(t *testing.T) {
	for id, title := range map[string]string{"anytls": "AnyTLS", "tsubasa": "Tsubasa"} {
		for _, init := range []string{"systemd", "openrc"} {
			t.Run(id+"/"+init, func(t *testing.T) {
				r := &runner{}
				paths := &config.Paths{SystemdUnitDir: t.TempDir(), OpenRCInitDir: t.TempDir(), PlatformOverride: init, QuickCommand: "/usr/local/sbin/xrayctl", RuntimeUser: "xray", RuntimeGroup: "xrayctl", SystemdUnit: "xray.service", ServiceName: "xray"}
				m := &Manager{ID: id, Title: title, Store: &state.Store{Paths: paths, Platform: platform.New(paths, r)}}
				cfg := object{"inbounds": []any{object{"tag": "node", "backendPort": 17890, "protocol": id, "settings": object{"clients": []any{object{"id": "internal-id"}}}}}}
				tx := &extension.TxContext{CandidateCfg: cfg, OldActive: true, Scratch: object{}}
				if init == "systemd" {
					r.fail = true
					if m.TxAfterRestart(tx) == nil {
						t.Fatal("service start failure was ignored")
					}
					if err := m.TxRollback(tx); err != nil || m.owned("node") {
						t.Fatal("failed service was not rolled back", err)
					}
				}
				if err := m.TxAfterRestart(tx); err != nil {
					t.Fatal(err)
				}
				b, err := os.ReadFile(m.path("node"))
				if err != nil || !strings.Contains(string(b), "internal-"+id+"-serve node") || strings.Contains(string(b), "internal-id") {
					t.Fatal("unit", err)
				}
				if m.ValidatePortConflict(17890, "127.0.0.1", "tcp", "", cfg, nil) == nil {
					t.Fatal("backend port unreserved")
				}
				count := len(r.commands)
				cand := jsonx.Clone(cfg)
				cand["routing"] = object{"rules": []any{}}
				if err := m.syncChanges(cfg, cand, true); err != nil || count != len(r.commands) {
					t.Fatal("routing-only change restarted frontend", err)
				}
				if err := m.TxRollback(tx); err != nil || m.owned("node") {
					t.Fatal("add rollback", err)
				}
				if err := os.WriteFile(m.path("node"), []byte("untouched"), 0644); err != nil {
					t.Fatal(err)
				}
				if m.setup("node", true) == nil {
					t.Fatal("overwrote foreign service")
				}
				if err := m.remove("node"); err != nil {
					t.Fatal(err)
				}
				if b, _ := os.ReadFile(m.path("node")); string(b) != "untouched" {
					t.Fatal("removed foreign service")
				}
			})
		}
	}
}
