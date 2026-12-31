package internal_test

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/extension"
	"github.com/QiuXiaoye1112/xrayctl/internal/inbound"
	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/outbound"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/service"
	"github.com/QiuXiaoye1112/xrayctl/internal/share"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	"github.com/QiuXiaoye1112/xrayctl/internal/traffic"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

// Keep external wire libraries confined to their frontend and real probes.
// Keep all other packages on the standard library and internal interfaces.
func TestExternalDependenciesConfinedToFrontends(t *testing.T) {
	err := filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			name, _ := strconv.Unquote(imp.Path.Value)
			first, _, _ := strings.Cut(name, "/")
			if !strings.Contains(first, ".") || strings.HasPrefix(name, "github.com/QiuXiaoye1112/xrayctl/") {
				continue
			}
			anyTLS := filepath.Dir(path) == "protocol/anytls" || path == "cli/anytls_real_test.go"
			tsubasa := filepath.Dir(path) == "protocol/tsubasa" || path == "cli/tsubasa_real_test.go"
			if anyTLS && name == "github.com/sagernet/sing-anytls" || path == "cli/tsubasa_real_test.go" && name == "github.com/metacubex/mihomo/transport/tsubasa" {
				continue
			}
			if (anyTLS || tsubasa || filepath.Dir(path) == "protocol/naive") && (strings.HasPrefix(name, "github.com/sagernet/sing/common/") || name == "github.com/sagernet/sing-vmess/vless") {
				continue
			}
			t.Errorf("%s: unexpected external dependency %s", path, name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNoProtocolOrExtensionLeaksInCore(t *testing.T) {
	corePkgs := []string{
		"protocol", "state", "traffic", "outbound", "inbound", "share", "cert", "service", "uninstall", "cli",
	}
	alwaysForbiddenProtocols := map[string]bool{
		"anytls":      true,
		"naive":       true,
		"tsubasa":     true,
		"vless":       true,
		"shadowsocks": true,
		"hysteria":    true,
		"hysteria2":   true,
	}
	socksHTTPForbidden := map[string]bool{
		"socks": true,
		"http":  true,
	}
	fset := token.NewFileSet()
	for _, pkg := range corePkgs {
		dir := filepath.Join(".", pkg)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir %s: %v", dir, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			path := filepath.Join(dir, e.Name())
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			for _, imp := range file.Imports {
				impPath, _ := strconv.Unquote(imp.Path.Value)
				if pkg != "cli" && strings.Contains(impPath, "/internal/protocol/") {
					t.Errorf("%s imports concrete protocol package %q (only internal/cli may wire implementations)", path, impPath)
				}
			}
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				val, err := strconv.Unquote(lit.Value)
				if err != nil {
					return true
				}
				pos := fset.Position(lit.Pos())
				if alwaysForbiddenProtocols[val] {
					t.Errorf("%s:%d: forbidden inbound protocol literal %q in core package %s", path, pos.Line, val, pkg)
				}
				if socksHTTPForbidden[val] && pkg != "outbound" && !(pkg == "cert" && val == "http") {
					t.Errorf("%s:%d: forbidden protocol literal %q in core package %s", path, pos.Line, val, pkg)
				}
				return true
			})
		}
	}
}

func TestNoUnmarkedPrintAndReturnError(t *testing.T) {
	isWarnOrError := func(stmt ast.Stmt) bool {
		exprStmt, ok := stmt.(*ast.ExprStmt)
		if !ok {
			return false
		}
		call, ok := exprStmt.X.(*ast.CallExpr)
		if !ok {
			return false
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "Warn" && sel.Sel.Name != "Error") {
			return false
		}
		if recv, ok := sel.X.(*ast.SelectorExpr); ok && recv.Sel.Name == "Term" {
			return true
		}
		if recv, ok := sel.X.(*ast.Ident); ok && (recv.Name == "term" || recv.Name == "t") {
			return true
		}
		return false
	}
	isReportedOrNil := func(expr ast.Expr) bool {
		if id, ok := expr.(*ast.Ident); ok && id.Name == "nil" {
			return true
		}
		call, ok := expr.(*ast.CallExpr)
		if ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "ui" && sel.Sel.Name == "Reported" {
					return true
				}
			}
		}
		return false
	}
	checkStmts := func(fset *token.FileSet, path string, stmts []ast.Stmt) {
		for i := 0; i < len(stmts); i++ {
			if !isWarnOrError(stmts[i]) {
				continue
			}
			for j := i + 1; j < len(stmts); j++ {
				if isWarnOrError(stmts[j]) {
					break
				}
				if _, isIf := stmts[j].(*ast.IfStmt); isIf {
					break
				}
				ret, ok := stmts[j].(*ast.ReturnStmt)
				if !ok {
					continue
				}
				if len(ret.Results) == 0 {
					break
				}
				last := ret.Results[len(ret.Results)-1]
				if !isReportedOrNil(last) {
					pos := fset.Position(stmts[i].Pos())
					t.Errorf("%s:%d: Term.Warn/Error followed by unmarked error return (either remove the print and return a Chinese error, or wrap with ui.Reported)", path, pos.Line)
				}
				break
			}
		}
	}

	fset := token.NewFileSet()
	err := filepath.Walk(".", func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel := filepath.ToSlash(path)
		if strings.HasPrefix(rel, "ui/") || strings.HasPrefix(rel, "cli/") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.BlockStmt:
				checkStmts(fset, rel, node.List)
			case *ast.CaseClause:
				checkStmts(fset, rel, node.Body)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal/: %v", err)
	}
}

func TestAllConfirmDefaultYes(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.Walk(".", func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel := filepath.ToSlash(path)
		if strings.HasPrefix(rel, "ui/") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Confirm" {
				return true
			}
			pos := fset.Position(call.Pos())
			if len(call.Args) != 2 {
				t.Errorf("%s:%d: Confirm must pass (prompt, true)", rel, pos.Line)
				return true
			}
			id, ok := call.Args[1].(*ast.Ident)
			if !ok || id.Name != "true" {
				t.Errorf("%s:%d: Confirm defaultYes must be true ([Y/n])", rel, pos.Line)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal/: %v", err)
	}
}

// mockProtocol implements protocol.Protocol for a brand-new hypothetical protocol
// to prove core modules work without any edits when a new protocol is registered.
type mockProtocol struct {
	protocol.BaseProtocol
}

func (mockProtocol) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		ID:                "mockproto",
		DisplayName:       "MockProto",
		ShortName:         "MOCK",
		UserModel:         protocol.UserModelClients,
		CredentialField:   "token",
		CredentialLabel:   "Token",
		DefaultNetwork:    "tcp",
		ClientLabelPrompt: "用户名称",
		ClientConfigLabel: "分享信息",
	}
}

func (mockProtocol) SocketNetwork(map[string]any) string                    { return "tcp" }
func (mockProtocol) ShortName(map[string]any) string                        { return "MOCK" }
func (mockProtocol) DisplayName(map[string]any) string                      { return "MockProto" }
func (mockProtocol) TransportLabel(map[string]any, map[string]any) string   { return "mock" }
func (mockProtocol) SummaryTransport(map[string]any, map[string]any) string { return "mock" }
func (mockProtocol) SecurityLabel(map[string]any) string                    { return "none" }
func (mockProtocol) SummarySecurity(map[string]any) string                  { return "none" }
func (mockProtocol) Wizard(*protocol.WizardContext) (*protocol.InboundBuildResult, error) {
	return nil, nil
}
func (mockProtocol) BuildClient(ctx *protocol.ClientContext) (map[string]any, error) {
	return map[string]any{"email": ctx.Label, "token": "tok-" + ctx.Label, "level": 0}, nil
}
func (mockProtocol) RotateCredential(ctx *protocol.ClientContext) (string, func(map[string]any), error) {
	newTok := "rot-" + ctx.Label
	return newTok, func(inb map[string]any) {
		settings := jsonx.EnsureMap(inb, "settings")
		for _, raw := range jsonx.Slice(settings, "clients") {
			c, _ := raw.(map[string]any)
			if jsonx.String(c, "xrayctlLabel") == ctx.Label || jsonx.String(c, "email") == ctx.Label {
				c["token"] = newTok
			}
		}
	}, nil
}
func (mockProtocol) ShareCard(ctx *protocol.ShareContext) []protocol.CardRow {
	return []protocol.CardRow{{Key: "协议", Value: "MockProto"}}
}
func (mockProtocol) ShareLinks(ctx *protocol.ShareContext) (bool, string, []protocol.ShareEntry, error) {
	var entries []protocol.ShareEntry
	for _, raw := range jsonx.Slice(jsonx.Map(ctx.Inbound, "settings"), "clients") {
		c, _ := raw.(map[string]any)
		label := jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email"))
		tok := jsonx.String(c, "token")
		if ctx.Filter != "" && label != ctx.Filter {
			continue
		}
		entries = append(entries, protocol.ShareEntry{Label: label, URI: "mock://" + tok + "@" + ctx.URIHost + ":" + strconv.Itoa(ctx.SharePort) + "#" + label})
	}
	return true, "mock", entries, nil
}

func testPathsForMock(dir string) *config.Paths {
	cfgDir := filepath.Join(dir, "etc")
	libDir := filepath.Join(dir, "lib")
	return &config.Paths{
		ConfigDir:           cfgDir,
		ConfigFile:          filepath.Join(cfgDir, "config.json"),
		MetaFile:            filepath.Join(cfgDir, "xrayctl.meta.json"),
		CertDir:             filepath.Join(cfgDir, "certs"),
		LogDir:              filepath.Join(dir, "log"),
		BackupDir:           filepath.Join(dir, "backup"),
		BackupOwnershipFile: filepath.Join(dir, "backup", ".xrayctl-owned"),
		TrafficFile:         filepath.Join(libDir, "traffic.json"),
		TrafficLock:         filepath.Join(dir, "traffic.lock"),
		LockFile:            filepath.Join(dir, "xrayctl.lock"),
		TmpDir:              dir,
		XrayBin:             filepath.Join(dir, "missing-xray"),
		ServiceName:         "xray",
		PlatformOverride:    "systemd",
		Testing:             true,
		TrafficNow:          "2026-05-10 12:00:00",
	}
}

func TestMockProtocolExtensibility(t *testing.T) {
	dir := t.TempDir()
	paths := testPathsForMock(dir)
	var out, errBuf bytes.Buffer
	term := &ui.Terminal{In: strings.NewReader("bob\n\n"), Out: &out, Err: &errBuf, NoColor: true}
	plat := platform.New(paths, nil)
	protoReg := protocol.NewRegistry()
	protoReg.Register(mockProtocol{})
	extReg := extension.NewRegistry()

	store := state.New(paths, plat, term, protoReg, extReg)
	inbMgr := inbound.New(paths, plat, store, term, protoReg, extReg)
	shareGen := share.New(paths, store, inbMgr, term, protoReg)
	trafficMgr := traffic.New(paths, plat, store, term, protoReg)
	outMgr := outbound.New(store, term, protoReg)
	svcMgr := service.New(paths, plat, store, term, protoReg, extReg)
	svcMgr.OutboundDisplay = outbound.DisplayName
	svcMgr.OutboundDefault = outbound.InboundDefault

	// 1. State store validates & commits mockproto inbound.
	cfg := map[string]any{
		"log": map[string]any{"loglevel": "warning"},
		"inbounds": []any{
			map[string]any{
				"tag":      "mock-in",
				"listen":   "127.0.0.1",
				"port":     18443,
				"protocol": "mockproto",
				"settings": map[string]any{
					"clients": []any{
						map[string]any{"email": "alice", "token": "tok-alice", "level": 0},
					},
				},
			},
		},
		"outbounds": []any{
			map[string]any{"tag": "direct", "protocol": "freedom"},
			map[string]any{"tag": "blocked", "protocol": "blackhole"},
		},
	}
	if err := store.CommitInboundSet(cfg, "mock-in", "example.com", nil); err != nil {
		t.Fatalf("state CommitInboundSet: %v", err)
	}

	// 2. Traffic inventory, identity prep, and quota deny rule work with zero changes.
	loaded, err := store.ReadConfig()
	if err != nil {
		t.Fatalf("ReadConfig: %v", err)
	}
	prepped, err := trafficMgr.PrepareIdentities(loaded)
	if err != nil {
		t.Fatalf("PrepareIdentities: %v", err)
	}
	inv := trafficMgr.Inventory(prepped)
	if len(inv) != 1 || inv[0].Label != "alice" || inv[0].Tag != "mock-in" {
		t.Fatalf("unexpected inventory: %+v", inv)
	}
	tdoc := traffic.DefaultTrafficJSON()
	tdoc["inbounds"] = map[string]any{
		"mock-in": map[string]any{
			"users": map[string]any{
				inv[0].ID: map[string]any{
					"limit": map[string]any{"enabled": true, "usedBytes": 100, "quotaBytes": 50},
				},
			},
		},
	}
	limited := traffic.BuildLimitConfig(prepped, tdoc, inv)
	if len(jsonx.Slice(jsonx.Map(limited, "routing"), "rules")) != 1 {
		t.Fatalf("expected deny rule for over-quota mockproto user, got %#v", limited["routing"])
	}

	// 3. Outbound routing recognizes mockproto inbound & user identity.
	if err := outMgr.AssignOutbound("mock-in", "direct"); err != nil {
		t.Fatalf("outbound AssignOutbound: %v", err)
	}
	labels := outMgr.UserLabels("mock-in")
	if len(labels) != 1 || labels[0] != "alice" {
		t.Fatalf("outbound UserLabels: %v", labels)
	}
	if err := outMgr.UserDefaultSet("mock-in", "alice", "direct"); err != nil {
		t.Fatalf("outbound UserDefaultSet: %v", err)
	}

	// 4. Inbound client add, rename, rotate, delete work generically.
	if err := inbMgr.AddClient("mock-in"); err != nil {
		t.Fatalf("inbound AddClient: %v", err)
	}
	if !inbMgr.ClientLabelExists("mock-in", "bob") {
		t.Fatal("expected bob to be added")
	}
	if err := inbMgr.RenameClient("mock-in", "bob", "bobby"); err != nil {
		t.Fatalf("inbound RenameClient: %v", err)
	}
	if err := inbMgr.RotateClientCredential("mock-in", "bobby", true); err != nil {
		t.Fatalf("inbound RotateClientCredential: %v", err)
	}
	if err := inbMgr.DeleteClient("mock-in", "bobby", true); err != nil {
		t.Fatalf("inbound DeleteClient: %v", err)
	}

	// 5. Share generator renders mock:// link and Base64 subscription.
	out.Reset()
	if err := shareGen.PrintLinks("mock-in", "alice"); err != nil {
		t.Fatalf("share PrintLinks: %v", err)
	}
	if !strings.Contains(out.String(), "mock://tok-alice@example.com:18443#alice") {
		t.Fatalf("unexpected share output:\n%s", out.String())
	}
	out.Reset()
	if err := shareGen.PrintSubscription("mock-in"); err != nil {
		t.Fatalf("share PrintSubscription: %v", err)
	}
	if strings.TrimSpace(out.String()) == "" {
		t.Fatal("expected non-empty base64 subscription")
	}

	// 6. Service summary renders mockproto node summary.
	out.Reset()
	svcMgr.ShowNodeSummary("mock-in")
	if !strings.Contains(out.String(), "MockProto") && !strings.Contains(out.String(), "mock") {
		t.Fatalf("unexpected node summary:\n%s", out.String())
	}
}
