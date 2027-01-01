package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

func TestManualCoverage(t *testing.T) {
	a, out, diag := newTestApp(t)
	a.Term.In = noRead{t}
	run := func(cmd string) string {
		t.Helper()
		out.Reset()
		diag.Reset()
		if rc := a.Dispatch(strings.Fields(cmd)); rc != 0 || diag.Len() != 0 {
			t.Fatalf("%s rc=%d %s", cmd, rc, diag)
		}
		return out.String()
	}
	index := run("help")
	if index != run("--help") || index != run("-h") {
		t.Fatal("inconsistent index")
	}
	full := run("help all")
	seen := map[string]bool{}
	for _, h := range manual {
		if seen[h.path] || h.detail == "" || !strings.Contains(index, h.usage()+"\n") {
			t.Fatalf("missing or duplicate %q", h.path)
		}
		seen[h.path] = true
		detail := run("help " + h.path)
		if detail != run(h.path+" --help") {
			t.Fatalf("inconsistent help for %s", h.path)
		}
		for _, piece := range []string{h.usage(), h.detail, "示例\n  xrayctl " + h.path} {
			if !strings.Contains(detail, piece) || !strings.Contains(full, piece) {
				t.Errorf("missing %s in %s", piece, h.path)
			}
		}
		if strings.Contains(h.args, "<") && h.example == "" {
			t.Errorf("missing arguments in example for %s", h.path)
		}
	}
	for _, alias := range helpAliases {
		if !seen[alias[1]] || run("help "+alias[0]) != run("help "+alias[1]) {
			t.Errorf("alias %v", alias)
		}
	}
	for path, flags := range fields {
		body := run("help " + path)
		if !seen[path] {
			body = full
		}
		for _, flag := range strings.Fields(flags) {
			if !strings.Contains(body, "--"+flag) {
				t.Errorf("undocumented %s --%s", path, flag)
			}
		}
	}
	for _, proto := range strings.Fields("vless naive anytls hy2 ss2022 tsubasa http socks5") {
		if !seen["inbound add "+proto] {
			t.Error(proto)
		}
	}
}

func TestHelpScopeAndErrors(t *testing.T) {
	a, out, diag := newTestApp(t)
	a.Term.In = noRead{t}
	for _, cmd := range []string{"--json help inbound add naive", "inbound add naive --help --json", "help inbound add unknown --json", "help outbound user rule --json"} {
		out.Reset()
		diag.Reset()
		rc := a.Dispatch(strings.Fields(cmd))
		var r struct {
			Ok            bool
			Code          int
			Output, Error string
		}
		if json.Unmarshal(out.Bytes(), &r) != nil || rc != r.Code || r.Ok != (rc == 0) {
			t.Fatalf("%s %s", cmd, out)
		}
		switch {
		case strings.Contains(cmd, "unknown"):
			if rc == 0 || r.Error == "" {
				t.Fatal(out)
			}
		case strings.Contains(cmd, "naive"):
			if !strings.Contains(r.Output, "--website") || strings.Contains(r.Output, "--obfs") {
				t.Fatal(out)
			}
		default:
			if !strings.Contains(r.Output, "outbound user rule add") || strings.Contains(r.Output, "template") {
				t.Fatal(out)
			}
		}
	}
}

// Validate named options using the real parser, without running example mutations.
func TestManualExampleOptions(t *testing.T) {
	for _, h := range manual {
		for _, example := range strings.Split(h.example, "\n") {
			args := strings.Fields(h.path + " " + example)
			if len(args) < 2 {
				continue
			}
			key := strings.Join(args[:2], " ")
			allowed, ok := fields[key]
			if !ok {
				continue
			}
			var opts []string
			for _, s := range args[2:] {
				if s == "<" {
					break
				}
				if s == "--dry-run" {
					if !supportsPreview(key) {
						t.Fatal(h.path)
					}
					continue
				}
				if s == "--json" || s == "--non-interactive" {
					continue
				}
				if len(opts) > 0 && opts[len(opts)-1] == "--password-file" {
					s = "-"
				}
				opts = append(opts, s)
			}
			b := &ui.Batch{Values: map[string]string{}}
			pos, err := parseFields(strings.NewReader("example\n"), opts, allowed, b)
			if err == nil && (len(pos) > 0 || len(opts) > 0) {
				err = prepare(key, pos, b)
			}
			if err != nil {
				t.Errorf("%s %s: %v", h.path, example, err)
			}
		}
	}
}
