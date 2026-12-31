package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/shadowsocks"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/socks"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/vless"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

func TestModifyInboundMenuSequentialNumbers(t *testing.T) {
	c, k := writeTestCertPair(t, t.TempDir(), "example.com")
	k1, _ := shadowsocks.GenerateSS2022Key()
	k2, _ := shadowsocks.GenerateSS2022Key()
	sk, err := socks.BuildSOCKS("sk1", "127.0.0.1", 10801, "alice", "pw")
	if err != nil {
		t.Fatal(err)
	}
	vl := vless.BuildVLESS("vl1", "127.0.0.1", 10802, "alice", map[string]any{"network": "raw", "security": "none"}, "123e4567-e89b-12d3-a456-426614174000")
	ss, err := shadowsocks.BuildShadowsocks("ss1", "127.0.0.1", 10803, "alice", "tcp,udp", k1, k2)
	if err != nil {
		t.Fatal(err)
	}
	hy := mustBuildHy2(t, "hy1", "127.0.0.1", 24444, c, k)

	cases := []struct {
		name      string
		inb       map[string]any
		wantLines []string
	}{
		{
			name: "socks",
			inb:  sk,
			wantLines: []string{
				"    1) 修改入站名称",
				"    2) 修改客户端连接地址",
				"    3) 修改监听端口",
			},
		},
		{
			name: "vless",
			inb:  vl,
			wantLines: []string{
				"    1) 修改入站名称",
				"    2) 修改客户端连接地址",
				"    3) 修改监听端口",
				"    4) 修改传输/安全",
			},
		},
		{
			name: "shadowsocks",
			inb:  ss,
			wantLines: []string{
				"    1) 修改入站名称",
				"    2) 修改客户端连接地址",
				"    3) 修改监听端口",
				"    4) 修改 HTTP 混淆",
			},
		},
		{
			name:      "hysteria2",
			inb:       hy,
			wantLines: []string{"    1) 修改入站名称", "    2) 修改监听端口", "    3) 修改安全方式 / 证书", "    4) 端口跳跃", "    5) 修改上下行限速"},
		},
		{
			name: "vless_tls", inb: vless.BuildVLESS("tls", "127.0.0.1", 10804, "alice", map[string]any{"network": "raw", "security": "tls"}, "123e4567-e89b-12d3-a456-426614174000"),
			wantLines: []string{"    1) 修改入站名称", "    2) 修改监听端口", "    3) 修改传输/安全"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name+"_layout", func(t *testing.T) {
			app, out, _ := setupHy2HopApp(t, []map[string]any{tc.inb}, nil)
			app.Term.IsTTY = true
			tag := jsonx.String(tc.inb, "tag")
			p, ok := app.Protocols.Get(jsonx.String(tc.inb, "protocol"))
			if !ok {
				t.Fatalf("protocol not found for %s", tc.name)
			}
			app.Term.In = strings.NewReader("0\n")
			app.ModifyInboundMenu(&tag, p)
			got := out.String()
			if protocol.UsesTLS(tc.inb) && strings.Contains(got, "修改客户端连接地址") {
				t.Fatal(got)
			}
			prev := -1
			for _, line := range tc.wantLines {
				idx := strings.Index(got, line)
				if idx < 0 {
					t.Fatalf("missing menu line %q in:\n%s", line, got)
				}
				if idx <= prev {
					t.Fatalf("menu line %q out of order in:\n%s", line, got)
				}
				prev = idx
			}
			if strings.Contains(got, "按回车继续") {
				t.Fatalf("exit with 0 must not pause:\n%s", got)
			}
		})
	}

	t.Run("dispatch_sequential_ids", func(t *testing.T) {
		// SOCKS5: choice 3 triggers port modification.
		app, out, _ := setupHy2HopApp(t, []map[string]any{sk}, nil)
		app.Term.IsTTY = true
		tag := "sk1"
		p, _ := app.Protocols.Get("socks")
		app.Term.In = strings.NewReader("3\n10811\n\n0\n")
		app.ModifyInboundMenu(&tag, p)
		cfg, _ := app.Store.ReadConfig()
		_, inb := jsonx.FindInbound(cfg, "sk1")
		if port, _ := jsonx.Int(inb, "port"); port != 10811 {
			t.Fatalf("socks port = %d, want 10811\nout:\n%s", port, out.String())
		}

		if got := out.String(); strings.Count(got, "127.0.0.1:10811") != 1 || strings.Contains(got, "监听端口已更新为") || strings.Contains(got, "配置已应用") {
			t.Fatalf("expected one port update notice: %s", got)
		}

		// Shadowsocks: choice 4 triggers HTTP obfs edit (choose 1 = off -> no change).
		k3, _ := shadowsocks.GenerateSS2022Key()
		k4, _ := shadowsocks.GenerateSS2022Key()
		ss2, _ := shadowsocks.BuildShadowsocks("ss1", "127.0.0.1", 10803, "alice", "tcp,udp", k3, k4)
		app, out, _ = setupHy2HopApp(t, []map[string]any{ss2}, nil)
		app.Term.IsTTY = true
		tag = "ss1"
		p, _ = app.Protocols.Get("shadowsocks")
		app.Term.In = strings.NewReader("4\n1\n\n0\n")
		app.ModifyInboundMenu(&tag, p)
		if !strings.Contains(out.String(), "HTTP 混淆") {
			t.Fatalf("expected choice 4 to trigger shadowsocks transport edit:\n%s", out.String())
		}

		// VLESS: choice 4 triggers transport edit (decline confirmation with n).
		app, out, _ = setupHy2HopApp(t, []map[string]any{vl}, nil)
		app.Term.IsTTY = true
		tag = "vl1"
		p, _ = app.Protocols.Get("vless")
		app.Term.In = strings.NewReader("4\nn\n\n0\n")
		app.ModifyInboundMenu(&tag, p)
		if !strings.Contains(out.String(), "重新选择传输和安全方式") || !strings.Contains(out.String(), "已取消。") {
			t.Fatalf("expected choice 4 to trigger VLESS transport edit:\n%s", out.String())
		}

		// Hysteria2: choice 4 triggers ConfigureHopping; Ctrl+D cancels without Pause().
		app, out, _ = setupHy2HopApp(t, []map[string]any{hy}, map[string]string{"hy1": "30000-40000"})
		app.Term.IsTTY = true
		tag = "hy1"
		p, _ = app.Protocols.Get("hysteria")
		app.Term.In = strings.NewReader("4\n")
		app.ModifyInboundMenu(&tag, p)
		if !strings.Contains(out.String(), "1) 修改范围") {
			t.Fatalf("expected choice 4 to open ConfigureHopping:\n%s", out.String())
		}
		if strings.Contains(out.String(), "按回车继续") {
			t.Fatalf("cancelling ConfigureHopping must not pause:\n%s", out.String())
		}
	})
}

func TestServiceMenuSingleBadgeAndNoDuplicateHeadings(t *testing.T) {
	t.Run("ServiceMenu_single_badge", func(t *testing.T) {
		app, out, _ := newTestApp(t)
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		app.Term.In = strings.NewReader("0\n")
		app.ServiceMenu()
		svcOut := out.String()
		if core := strings.Index(svcOut, "Xray 核心"); core < 0 || core > strings.Index(svcOut, "服务状态") || core > strings.Index(svcOut, "开机自启") {
			t.Fatalf("core version should be first: %s", svcOut)
		}
		for _, label := range []string{"4) 查看日志", "5) BBR启用/关闭", "6) HTTP 混淆"} {
			if !strings.Contains(svcOut, label) {
				t.Fatalf("missing %q in service menu: %s", label, svcOut)
			}
		}
		for _, removed := range []string{"管理面板", "网页面板", "安装 Xray", "7) HTTP 混淆"} {
			if strings.Contains(svcOut, removed) {
				t.Fatalf("unexpected %q in service menu: %s", removed, svcOut)
			}
		}
		for _, bad := range []string{"○ ○", "○ ●", "○ ▲", "○ ✗"} {
			if strings.Contains(svcOut, bad) {
				t.Fatalf("ServiceMenu contains double badge %q:\n%s", bad, svcOut)
			}
		}
	})

	// Verify menus do not duplicate title headers.
	checks := []struct {
		name  string
		run   func(*App)
		title string
	}{
		{"TrafficLimitMenu", func(a *App) { a.TrafficLimitMenu() }, "流量限制"},
		{"OutboundMenu", func(a *App) { a.OutboundMenu() }, "出站概览"},
		{"ClientMenu", func(a *App) { a.ClientMenu("sk1") }, "sk1 的用户"},
		{"ObfsMenu", func(a *App) { a.ObfsMenu() }, "HTTP 混淆插件 (simple-obfs) 状态"},
	}
	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			app, out, _ := newTestApp(t)
			app.Paths.LogDir = t.TempDir()
			app.Store.SetupRuntimeAccess = nil
			app.Store.IsServiceActive = nil
			app.Store.RestartService = nil
			if err := app.Store.WriteDefaultConfig(); err != nil {
				t.Fatal(err)
			}
			sk, _ := socks.BuildSOCKS("sk1", "127.0.0.1", 10801, "alice", "pw")
			cfg, _ := app.Store.ReadConfig()
			cfg["inbounds"] = []any{sk}
			if err := app.Store.WriteConfigAtomic(cfg); err != nil {
				t.Fatal(err)
			}
			app.Term.In = strings.NewReader("0\n")
			tc.run(app)
			if tc.name == "TrafficLimitMenu" {
				if n := strings.Count(out.String(), tc.title); n != 1 {
					t.Fatalf("%s rendered %q %d times:\n%s", tc.name, tc.title, n, out.String())
				}
			} else if strings.Contains(out.String(), tc.title) {
				t.Fatalf("%s rendered duplicate heading %q:\n%s", tc.name, tc.title, out.String())
			}
		})
	}

	// ObfsMenu cases 1, 2, 3 should each emit non-empty feedback messages.
	for _, tc := range []struct {
		choice string
		want   string
	}{
		{"1", "HTTP 混淆组件已就绪"},
		{"2", "HTTP 混淆服务已重启"},
		{"3", "当前没有启用 HTTP 混淆的入站"},
	} {
		t.Run("ObfsMenu_case_"+tc.choice, func(t *testing.T) {
			app, out, _ := newTestApp(t)
			app.Term.IsTTY = true
			if err := app.Store.WriteDefaultConfig(); err != nil {
				t.Fatal(err)
			}
			app.Term.In = strings.NewReader(tc.choice + "\n\n0\n")
			app.ObfsMenu()
			if !strings.Contains(out.String(), tc.want) {
				t.Fatalf("ObfsMenu choice %s missing %q:\n%s", tc.choice, tc.want, out.String())
			}
		})
	}
}

func TestMenuEmptyEnterAndInvalidChoice(t *testing.T) {
	t.Run("empty_enter_redraws_silently", func(t *testing.T) {
		app, out, _ := newTestApp(t)
		app.Term.IsTTY = true
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		app.Term.In = strings.NewReader("\n0\n")
		app.MainMenu()
		if strings.Contains(out.String(), "无效选项") || strings.Contains(out.String(), "按回车继续") {
			t.Fatalf("empty Enter should redraw silently:\n%s", out.String())
		}
	})

	t.Run("invalid_choice_retries_in_place", func(t *testing.T) {
		app, out, _ := newTestApp(t)
		app.Term.IsTTY = true
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		app.Term.In = strings.NewReader("99\n0\n")
		app.MainMenu()
		if got := strings.Count(out.String(), "无效选项。"); got != 1 {
			t.Fatalf("expected 1 invalid option warning, got %d:\n%s", got, out.String())
		}
		if strings.Contains(out.String(), "按回车继续") {
			t.Fatalf("invalid menu choice should retry in place without Pause:\n%s", out.String())
		}
	})
}

func TestSingleItemAutoSelectAndTemplateCancel(t *testing.T) {
	t.Run("select_client_single_auto", func(t *testing.T) {
		app, out, _ := newTestApp(t)
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		sk, _ := socks.BuildSOCKS("sk1", "127.0.0.1", 10801, "alice", "pw")
		cfg, _ := app.Store.ReadConfig()
		cfg["inbounds"] = []any{sk}
		if err := app.Store.WriteConfigAtomic(cfg); err != nil {
			t.Fatal(err)
		}

		label, err := app.Inbound.SelectClient("sk1")
		if err != nil || label != "alice" {
			t.Fatalf("SelectClient = (%q, %v), want (alice, nil)", label, err)
		}
		if strings.Contains(out.String(), "请选择:") {
			t.Fatalf("SelectClient should auto-select single user:\n%s", out.String())
		}
	})

	t.Run("cert_delete_single_auto_confirm", func(t *testing.T) {
		app, out, _ := newTestApp(t)
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		c, k := writeTestCertPair(t, t.TempDir(), "solo.example.com")
		if err := app.Cert.Import("solo.example.com", c, k); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		app.Term.In = strings.NewReader("n\n")
		if err := app.Cert.Delete("", false); err != nil {
			t.Fatalf("Cert.Delete: %v", err)
		}
		if strings.Contains(out.String(), "选择证书") {
			t.Fatalf("Cert.Delete should skip Choose for single cert:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "删除托管证书 solo.example.com？ [Y/n]:") || !strings.Contains(out.String(), "已取消。") {
			t.Fatalf("expected direct named [Y/n] confirm and cancel:\n%s", out.String())
		}
	})

	t.Run("outbound_delete_single_auto_confirm", func(t *testing.T) {
		app, out, _ := newTestApp(t)
		if err := app.Store.WriteDefaultConfig(); err != nil {
			t.Fatal(err)
		}
		cfg, _ := app.Store.ReadConfig()
		cfg["outbounds"] = append(jsonx.Slice(cfg, "outbounds"), map[string]any{
			"tag": "proxy1", "protocol": "socks", "settings": map[string]any{"address": "1.2.3.4", "port": 1080},
		})
		if err := app.Store.WriteConfigAtomic(cfg); err != nil {
			t.Fatal(err)
		}

		app.Term.In = strings.NewReader("n\n")
		if err := app.Outbound.Delete(""); err != nil {
			t.Fatalf("Outbound.Delete: %v", err)
		}
		if strings.Contains(out.String(), "选择出站") {
			t.Fatalf("Outbound.Delete should skip Choose for single proxy outbound:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "删除出站 proxy1？ [Y/n]:") || !strings.Contains(out.String(), "已取消。") {
			t.Fatalf("expected direct named [Y/n] confirm and cancel:\n%s", out.String())
		}
	})

	setupTemplateApp := func(t *testing.T) (*App, string) {
		t.Helper()
		sk, err := socks.BuildSOCKS("sk1", "127.0.0.1", 10801, "alice", "pw")
		if err != nil {
			t.Fatal(err)
		}
		app, _, _ := setupHy2HopApp(t, []map[string]any{sk}, nil)
		app.Term.IsTTY = true
		if err := app.Outbound.CreateTemplate("t1"); err != nil {
			t.Fatal(err)
		}
		if err := app.Outbound.CreateTemplate("t2"); err != nil {
			t.Fatal(err)
		}
		if err := app.Outbound.ApplyInboundTemplate("sk1", "t1", "direct", ""); err != nil {
			t.Fatal(err)
		}
		if err := app.Outbound.ApplyInboundTemplate("sk1", "t2", "direct", ""); err != nil {
			t.Fatal(err)
		}
		return app, "sk1"
	}

	t.Run("select_inbound_template_eof_no_pause", func(t *testing.T) {
		app, tag := setupTemplateApp(t)
		app.Term.In = strings.NewReader("")
		if _, err := app.selectInboundTemplate(tag); !errors.Is(err, ui.ErrCancelled) {
			t.Fatalf("selectInboundTemplate EOF = %v, want ErrCancelled", err)
		}

		for _, tc := range []string{"2\n", "3\n"} {
			t.Run("menu_case_"+strings.TrimSpace(tc), func(t *testing.T) {
				sk, _ := socks.BuildSOCKS("sk1", "127.0.0.1", 10801, "alice", "pw")
				mApp, mOut, _ := setupHy2HopApp(t, []map[string]any{sk}, nil)
				mApp.Term.IsTTY = true
				if err := mApp.Outbound.CreateTemplate("t1"); err != nil {
					t.Fatal(err)
				}
				if err := mApp.Outbound.CreateTemplate("t2"); err != nil {
					t.Fatal(err)
				}
				if err := mApp.Outbound.ApplyInboundTemplate("sk1", "t1", "direct", ""); err != nil {
					t.Fatal(err)
				}
				if err := mApp.Outbound.ApplyInboundTemplate("sk1", "t2", "direct", ""); err != nil {
					t.Fatal(err)
				}
				mOut.Reset()
				mApp.Term.In = strings.NewReader(tc)
				mApp.InboundTemplateManageMenu("sk1")
				if strings.Contains(mOut.String(), "按回车继续") {
					t.Fatalf("InboundTemplateManageMenu(%q) paused on EOF:\n%s", tc, mOut.String())
				}
			})
		}
	})

	t.Run("user_template_remove_single_confirm", func(t *testing.T) {
		sk, _ := socks.BuildSOCKS("sk1", "127.0.0.1", 10801, "alice", "pw")
		app, out, _ := setupHy2HopApp(t, []map[string]any{sk}, nil)
		app.Term.IsTTY = true
		if err := app.Outbound.CreateTemplate("stream"); err != nil {
			t.Fatal(err)
		}
		if err := app.Outbound.ApplyUserTemplate("sk1", "alice", "stream", "direct", ""); err != nil {
			t.Fatal(err)
		}

		out.Reset()
		app.Term.In = strings.NewReader("2\nn\n\n0\n")
		app.UserTemplateMenu("sk1", "alice", "alice")
		if strings.Contains(out.String(), "选择要移除的模板") {
			t.Fatalf("expected single user template auto-select:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "从用户 alice 移除模板 stream？ [Y/n]:") || !strings.Contains(out.String(), "已取消。") {
			t.Fatalf("expected named [Y/n] confirm and cancel notice:\n%s", out.String())
		}
		if got := app.Outbound.UserTemplateBindings("sk1", "alice"); len(got) != 1 {
			t.Fatalf("expected template binding preserved after cancel, got %v", got)
		}
	})
}

func TestConfigureHoppingConflictingDefaultAndLayout(t *testing.T) {
	c, k := writeTestCertPair(t, t.TempDir(), "example.com")
	t.Run("omits_conflicting_default_when_enabling", func(t *testing.T) {
		app, out, _ := setupHy2HopApp(t,
			[]map[string]any{
				mustBuildHy2(t, "hy1", "127.0.0.1", 24444, c, k),
				mustBuildHy2(t, "hy2", "127.0.0.1", 24445, c, k),
			},
			map[string]string{"hy1": "30000-50000"},
		)
		app.Term.In = strings.NewReader("51000-52000\n")
		if err := app.Hy2.ConfigureHopping("hy2", false); err != nil {
			t.Fatalf("ConfigureHopping: %v\n%s", err, out.String())
		}
		if strings.Contains(out.String(), "[30000-50000]") {
			t.Fatalf("ConfigureHopping should omit conflicting default:\n%s", out.String())
		}
	})

	t.Run("reassign_and_disable", func(t *testing.T) {
		app, out, _ := setupHy2HopApp(t,
			[]map[string]any{mustBuildHy2(t, "hy1", "127.0.0.1", 24444, c, k)},
			map[string]string{"hy1": "30000-40000"},
		)
		app.Term.In = strings.NewReader("1\n24000-25000\n2\n")
		for _, want := range []string{"原端口 24444", "端口跳跃已关闭"} {
			out.Reset()
			if err := app.Hy2.ConfigureHopping("hy1", false); err != nil {
				t.Fatal(err)
			}
			if got := out.String(); strings.Count(got, "信息 · ") != 1 || !strings.Contains(got, want) {
				t.Fatalf("expected one notice containing %q: %s", want, got)
			}
		}
	})
	t.Run("modify_layout_and_cancel", func(t *testing.T) {
		app, out, _ := setupHy2HopApp(t,
			[]map[string]any{mustBuildHy2(t, "hy1", "127.0.0.1", 24444, c, k)},
			map[string]string{"hy1": "30000-40000"},
		)
		app.Term.IsTTY = true
		app.Term.In = strings.NewReader("0\n\n")
		err := app.Hy2.ConfigureHopping("hy1", false)
		if !errors.Is(err, ui.ErrCancelled) {
			t.Fatalf("ConfigureHopping(EOF) = %v, want ErrCancelled", err)
		}
		got := out.String()
		for _, unwanted := range []string{"\x1b[2J", "0) 返回", "当前跳跃范围", "端口跳跃 · "} {
			if strings.Contains(got, unwanted) {
				t.Fatalf("unexpected page element %q in inline choice: %s", unwanted, got)
			}
		}
		for _, want := range []string{"    1) 修改范围", "    2) 关闭端口跳跃"} {
			if n := strings.Count(got, want); n != 1 {
				t.Fatalf("expected %q exactly once, got %d:\n%s", want, n, got)
			}
		}
		if n := strings.Count(got, "无效选项。"); n != 1 {
			t.Fatalf("expected 1 invalid option warning (empty enter silent), got %d:\n%s", n, got)
		}
	})
}

func TestAlignedNoticesAndEmptyStates(t *testing.T) {
	sk, _ := socks.BuildSOCKS("sk1", "127.0.0.1", 10801, "alice", "pw")
	app, out, errBuf := setupHy2HopApp(t, []map[string]any{sk}, nil)
	app.Term.Info("你好")
	app.Term.Warn("注意")
	app.Term.Error("出错")
	if !strings.HasPrefix(out.String(), "\n  信息 · 你好\n") || !strings.Contains(out.String(), "\n  警告 · 注意\n") {
		t.Fatalf("expected 2-space indented Info/Warn, got %q", out.String())
	}
	if !strings.HasPrefix(errBuf.String(), "\n  错误 · 出错\n") {
		t.Fatalf("expected 2-space indented Error, got %q", errBuf.String())
	}

	out.Reset()
	app.Paths.CloudflareINI = filepath.Join(t.TempDir(), "missing.ini")
	if err := app.Cert.DeleteCloudflareCredentials(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "当前未配置 Cloudflare 凭据。") {
		t.Fatalf("expected unconfigured CF notice:\n%s", out.String())
	}

	out.Reset()
	if err := app.Outbound.CreateTemplate("tpl1"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "模板 tpl1 已创建。") {
		t.Fatalf("expected CreateTemplate info notice:\n%s", out.String())
	}

	out.Reset()
	if err := app.Inbound.DeleteClient("sk1", "alice", true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "已删除用户 alice。") {
		t.Fatalf("expected DeleteClient info notice:\n%s", out.String())
	}

	// Empty state in TemplateLibraryMenu and InboundOutboundDetailMenu indentation.
	if err := app.Store.WriteMetaAtomic(map[string]any{"schema": 1}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	app.Term.In = strings.NewReader("0\n")
	app.TemplateLibraryMenu()
	if !strings.Contains(out.String(), "  ○ 暂无模板") {
		t.Fatalf("expected aligned empty state in TemplateLibraryMenu:\n%s", out.String())
	}

	app2, out2, _ := setupHy2HopApp(t, []map[string]any{sk}, nil)
	app2.Term.In = strings.NewReader("0\n")
	app2.InboundOutboundDetailMenu("sk1")
	got := out2.String()
	for _, want := range []string{"  默认出站", "  分流规则", "  公共模板", "  用户策略", "    默认出站："} {
		if !strings.Contains(got, want) {
			t.Fatalf("InboundOutboundDetailMenu missing %q:\n%s", want, got)
		}
	}
	_ = os.RemoveAll(app.Paths.ConfigDir)
}

func TestTLSAddressFollowsCertificate(t *testing.T) {
	c, k := writeTestCertPair(t, t.TempDir(), "new.example.com")
	for _, kind := range []string{"hysteria", "vless"} {
		t.Run(kind, func(t *testing.T) {
			hy := mustBuildHy2(t, "test", "127.0.0.1", 24444, c, k)
			if kind == "vless" {
				hy = vless.BuildVLESS("test", "127.0.0.1", 24444, "alice", map[string]any{"network": "raw", "security": "tls"}, "123e4567-e89b-12d3-a456-426614174000")
			}
			app, out, _ := setupHy2HopApp(t, []map[string]any{hy}, nil)
			app.Term.IsTTY = true
			app.Inbound.AfterConfigChange = nil
			if err := app.Inbound.ModifyClientAddress("test", "address"); err == nil || !strings.Contains(err.Error(), "证书") {
				t.Fatalf("address edit: %v", err)
			}
			app.Inbound.PromptTLSCert = func() (string, string, string, error) { return c, k, "new.example.com", nil }
			app.Term.In = strings.NewReader("y\n2\n1\n")
			if err := app.Inbound.ModifyTransport("test"); err != nil {
				t.Fatalf("%v %s", err, out.String())
			}
			if got := jsonx.String(jsonx.InboundMeta(app.Store.ReadMetaOrEmpty(), "test"), "host"); got != "new.example.com" {
				t.Fatalf("host = %q", got)
			}
			if app.Inbound.EffectiveListen("test") != "127.0.0.1" {
				t.Fatal("changed local bind")
			}
			if err := app.Share.PrintLinks("test", ""); err != nil || !strings.Contains(out.String(), "@new.example.com:24444") || !strings.Contains(out.String(), "sni=new.example.com") {
				t.Fatalf("%v %s", err, out.String())
			}
		})
	}
}

func TestBackOnlyOnMenuPages(t *testing.T) {
	app, out, _ := setupHy2HopApp(t, nil, nil)
	app.Term.IsTTY = true
	// A zero inside the transport list must not unwind to encryption or the menu.
	app.Term.In = strings.NewReader("1\n2\n0\n")
	_, err := app.Inbound.BuildInbound()
	if !errors.Is(err, ui.ErrCancelled) {
		t.Fatal(err)
	}
	got := out.String()
	for _, label := range []string{"选择入站协议", "选择加密方式", "选择传输方式", "无效选项。"} {
		if strings.Count(got, label) != 1 {
			t.Fatalf("expected one %q in %s", label, got)
		}
	}
	if strings.Contains(got, "0)") || strings.Contains(got, "返回") {
		t.Fatalf("navigation in picker: %s", got)
	}

	c, k := writeTestCertPair(t, t.TempDir(), "example.com")
	hy := mustBuildHy2(t, "hy", "127.0.0.1", 24444, c, k)
	app, out, _ = setupHy2HopApp(t, []map[string]any{hy}, map[string]string{"hy": "30000-40000"})
	app.Term.IsTTY = true
	app.Term.In = strings.NewReader("3\n4\n1\n51000-52000\n\n0\n0\n")
	app.ManageInboundMenu("hy")
	if app.Hy2.HopRangeForTag("hy") != "51000-52000" || strings.Contains(out.String(), "端口跳跃 · hy") {
		t.Fatalf("expected inline range update: %s", out.String())
	}
	got = out.String()
	for _, page := range []string{"入站 · hy", "修改入站信息 · hy", "修改入站信息 · hy", "入站 · hy"} {
		_, after, found := strings.Cut(got, page)
		if !found {
			t.Fatalf("missing page %q in %s", page, out.String())
		}
		_, got, found = strings.Cut(after, "0) 返回")
		if !found {
			t.Fatalf("missing back on %s", page)
		}
	}
}

func TestSingleActionNotice(t *testing.T) {
	sk, err := socks.BuildSOCKS("sk", "0.0.0.0", 10801, "alice", "pw")
	if err != nil {
		t.Fatal(err)
	}
	app, out, _ := setupHy2HopApp(t, []map[string]any{sk}, nil)
	app.Term.In = strings.NewReader("1\n1\n")
	if err := app.Inbound.ModifyClientAddress("sk", "address"); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Count(got, "信息 · ") != 1 || !strings.Contains(got, ":10801") {
		t.Fatalf("expected one address update notice: %s", got)
	}
	out.Reset()
	if err := app.Outbound.AddDomainRule("sk", "exact", "example.org", "direct", false); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Count(got, "信息 · ") != 1 || !strings.Contains(got, "已添加域名规则") {
		t.Fatalf("expected one routing notice: %s", got)
	}
}

func TestCertMenuRejectsRemovedRenewalOption(t *testing.T) {
	app, out, stderr := newTestApp(t)
	app.Term.In = strings.NewReader("6\n0\n")
	app.CertMenu()
	got := out.String() + stderr.String()
	if strings.Contains(got, "6)") || !strings.Contains(got, "无效选项") {
		t.Fatalf("unexpected certificate menu:\n%s", got)
	}
}

func TestInboundProtocolColumns(t *testing.T) {
	a, out, _ := newTestApp(t)
	if err := a.Store.EnsureConfig(); err != nil {
		t.Fatal(err)
	}
	var rows []any
	port := 12000
	for _, id := range []string{"tsubasa", "naive", "anytls"} {
		in := trafficInbound(t, id, id+"-ipv6", func() int { port++; return port }, "cert", "key", func(err error) {
			if err != nil {
				t.Fatal(err)
			}
		})
		in["listen"] = "2001:db8::1"
		rows = append(rows, in)
	}
	if err := a.Store.WriteConfigAtomic(map[string]any{"inbounds": rows}); err != nil {
		t.Fatal(err)
	}
	for _, overview := range []bool{false, true} {
		out.Reset()
		if overview {
			a.Service.ShowMainInbounds()
		} else if err := a.Inbound.List(); err != nil {
			t.Fatal(err)
		}
		table := out.String()
		_, body, ok := strings.Cut(table, "  标签")
		lines := strings.Split(strings.TrimRight("  标签"+body, "\n"), "\n")
		if !ok || len(lines) != 4 || (!overview && !strings.Contains(table, "Tsubasa v2")) {
			t.Fatal(table)
		}
		for i, name := range []string{"Tsubasa", "NaiveProxy", "AnyTLS"} {
			row := lines[i+1]
			cells := map[string]string{"协议": name, "端口": "1200", "用户": "2     "}
			if !overview {
				cells["监听"] = "2001:db8::1"
			}
			for label, cell := range cells {
				headerPrefix, _, found := strings.Cut(lines[0], label)
				rowPrefix, _, present := strings.Cut(row, cell)
				if !found || !present || ui.DisplayWidth(headerPrefix) != ui.DisplayWidth(rowPrefix) {
					t.Fatalf("%s column misaligned\n%s", label, table)
				}
			}
		}
	}
}
