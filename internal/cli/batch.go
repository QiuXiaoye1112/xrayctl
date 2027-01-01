package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/QiuXiaoye1112/xrayctl/internal/cert"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/builtin"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

// Dispatch keeps legacy invocations interactive. Named options opt into a
// single, bounded operation and never feed keystrokes into a menu.
func (a *App) Dispatch(argv []string) (code int) {
	if len(argv) > 0 && strings.HasPrefix(argv[0], "internal-") {
		return a.dispatch(argv)
	}
	t := a.Term
	saved := *t
	preview := a.Store.Preview
	defer func() {
		t.Out, t.Err, t.Batch = saved.Out, saved.Err, saved.Batch
		t.NoColor, t.IsTTY = saved.NoColor, saved.IsTTY
		a.Store.Preview = preview
	}()
	var out, diag bytes.Buffer
	if slices.Contains(argv, "--json") {
		t.Out = &out
		t.Err = &diag
		t.NoColor = true
		defer func() {
			result := map[string]any{"dryRun": a.Store.Preview, "ok": code == 0, "code": code, "output": strings.TrimSpace(out.String()), "error": strings.TrimSpace(diag.String())}
			var data any
			if json.Unmarshal(out.Bytes(), &data) == nil {
				result["data"] = data
			}
			if err := json.NewEncoder(saved.Out).Encode(result); err != nil {
				code = 1
			}
		}()
	}
	if slices.Contains(argv, "--help") || slices.Contains(argv, "-h") || len(argv) > 0 && argv[0] == "help" {
		a.commandHelp(argv)
		return 0
	}
	var args []string
	batch := &ui.Batch{Values: map[string]string{}, JSON: slices.Contains(argv, "--json")}
	active := false
	for _, s := range argv {
		switch s {
		case "--json", "--non-interactive":
			active = true
		case "--dry-run":
			active = true
			a.Store.Preview = true
		default:
			args = append(args, s)
		}
	}
	if len(args) == 0 || args[0] == "menu" {
		if active {
			t.Error("请指定具体子命令")
			return 1
		}
		return a.dispatch(args)
	}
	if args[0] == "--version" {
		args[0] = "version"
	}
	if strings.HasPrefix(args[0], "internal-") {
		t.Error("内部服务不接受全局参数")
		return 1
	}
	if len(args) > 1 {
		switch args[0] + " " + args[1] {
		case "inbound edit":
			args[1] = "modify"
		case "inbound stream":
			args[1] = "transport"
		case "inbound camouflage":
			args[1] = "website"
		case "outbound remove":
			args[1] = "delete"
		}
	}
	key := ""
	if len(args) > 1 {
		key = args[0] + " " + args[1]
	}
	if active && (key == "config edit" || args[0] == "bbr" && len(args) == 1) {
		t.Error("该操作需要交互终端，请指定非交互子命令")
		return 1
	}
	if a.Store.Preview {
		switch key {
		case "inbound transport", "inbound website", "inbound modify", "inbound cert", "inbound bandwidth", "inbound hopping", "inbound add", "client add", "outbound add", "outbound modify":
		default:
			t.Error("该命令暂不支持 --dry-run，未执行")
			return 1
		}
	}
	opts, known := fields[key]
	if known {
		pos, err := parseFields(t.In, args[2:], opts, batch)
		if err != nil {
			t.Error(err.Error())
			return 1
		}
		direct := len(pos) > 0 && slices.Contains([]string{"inbound add", "outbound add", "inbound cert", "inbound website", "inbound hopping", "inbound bandwidth", "outbound modify"}, key)
		if len(pos) > 1 && slices.Contains([]string{"client add", "inbound modify", "inbound transport", "outbound delete"}, key) {
			direct = true
		}
		if len(batch.Values) > 0 || batch.Yes || direct {
			active = true
		}
		args = append([]string{args[0], args[1]}, pos...)
	} else {
		for _, arg := range args {
			if strings.HasPrefix(arg, "--") && arg != "--yes" {
				t.Error("未知参数：" + arg)
				return 1
			}
		}
	}
	if active {
		t.Batch = batch
		t.IsTTY = false
		t.NoColor = true
		if known {
			if err := prepare(key, args[2:], batch); err != nil {
				t.Error(err.Error())
				return 1
			}
		}
		if key == "cert cloudflare" && len(args) == 2 {
			t.Error("请指定 status、set 或 delete")
			return 1
		}
	}
	return a.dispatch(args)
}

const tlsFields = "cert cert-file key-file sni"
const streamFields = tlsFields + " security network path target mode obfs obfs-host"

var fields = map[string]string{
	"inbound add":       streamFields + " protocol tag address port user password-file website up down range",
	"inbound transport": streamFields + " yes",
	"inbound modify":    "address port",
	"inbound website":   "",
	"inbound cert":      tlsFields,
	"inbound hopping":   "",
	"inbound bandwidth": "",
	"client add":        "user password-file",
	"outbound add":      "protocol tag address port user password-file",
	"outbound modify":   "address port user password-file no-auth",
	"outbound delete":   "yes",
	"cert issue":        "verify webroot yes",
	"cert cloudflare":   "key-stdin yes",
	"outbound template": "yes",
}

func parseFields(in io.Reader, args []string, allowed string, b *ui.Batch) ([]string, error) {
	var pos []string
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		s := args[i]
		if !strings.HasPrefix(s, "--") {
			if strings.TrimSpace(s) == "" || strings.ContainsAny(s, "\r\n") {
				return nil, errors.New("位置参数不能为空")
			}
			pos = append(pos, s)
			continue
		}
		k := s[2:]
		if !slices.Contains(strings.Fields(allowed), k) || seen[k] {
			return nil, fmt.Errorf("未知或重复参数 --%s", k)
		}
		seen[k] = true
		if k == "yes" {
			b.Yes = true
			continue
		}
		if k == "no-auth" {
			b.Values[k] = "true"
			continue
		}
		var v string
		if k != "key-stdin" {
			i++
			if i >= len(args) || strings.HasPrefix(args[i], "--") {
				return nil, fmt.Errorf("--%s 缺少值", k)
			}
			v = args[i]
		}
		if k == "password-file" || k == "key-stdin" {
			reader := in
			if k == "password-file" && v != "-" {
				f, e := os.Open(v)
				if e != nil {
					return nil, e
				}
				defer f.Close()
				info, e := f.Stat()
				if e != nil || !info.Mode().IsRegular() {
					return nil, errors.New("密码文件必须是普通文件")
				}
				reader = f
			}
			if f, ok := reader.(*os.File); ok && f == os.Stdin {
				if info, err := f.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
					return nil, errors.New("请通过管道或文件重定向传入凭据")
				}
			}
			if reader == nil {
				return nil, errors.New("缺少凭据输入")
			}
			data, e := io.ReadAll(io.LimitReader(reader, 8193))
			if e != nil || len(data) > 8192 {
				return nil, errors.New("凭据读取失败或过长")
			}
			v = strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
			if k == "password-file" {
				k = "password"
			} else {
				k = "key"
			}
		}
		if strings.TrimSpace(v) == "" || strings.ContainsAny(v, "\r\n\x00") {
			return nil, fmt.Errorf("--%s 需要非空单行值", k)
		}
		b.Values[k] = v
	}
	return pos, nil
}

func prepare(key string, p []string, b *ui.Batch) error {
	v := b.Values
	bad := fmt.Errorf("参数不完整或冲突，查看 xrayctl %s --help", key)
	switch key {
	case "inbound add", "outbound add":
		if len(p) > 1 || len(p) == 1 && v["protocol"] != "" {
			return bad
		}
		if len(p) == 1 {
			v["protocol"] = p[0]
		}
		builtin.NormalizeOptions(v)
		if v["protocol"] == "" {
			return bad
		}
		if key == "outbound add" {
			v["auth"] = "none"
			if v["user"] != "" || v["password"] != "" {
				v["auth"] = "password"
			}
		}
	case "client add":
		if len(p) < 1 || len(p) > 2 || len(p) == 2 && v["user"] != "" {
			return bad
		}
		if len(p) == 2 {
			v["user"] = p[1]
		}
		if v["user"] == "" {
			return bad
		}
	case "inbound modify", "outbound modify", "inbound transport":
		if key == "outbound modify" && (v["user"] == "") != (v["password"] == "") {
			return bad
		}
		if len(p) != 1 || len(v) == 0 {
			return bad
		}
	case "inbound cert":
		if len(p) < 1 || len(p) > 2 || len(p) == 2 && v["cert"] != "" {
			return bad
		}
		if len(p) == 2 {
			v["cert"] = p[1]
		}
	case "inbound website",
		"inbound hopping":
		if len(p) != 2 {
			return bad
		}
	case "inbound bandwidth":
		if len(p) != 3 {
			return bad
		}
	case "outbound delete":
		if len(p) != 1 {
			return bad
		}
	case "cert issue":
		if len(p) != 2 || !cert.AutomatedVerification(v["verify"]) || (v["verify"] == "webroot") != (v["webroot"] != "") {
			return bad
		}
	case "cert cloudflare":
		if len(p) == 2 && p[0] == "set" && v["key"] != "" && !b.Yes {
			v["email"] = p[1]
			return nil
		}
		if len(p) != 1 || len(v) > 0 || p[0] == "set" {
			return bad
		}
	}
	return nil
}

func (a *App) commandHelp(argv []string) {
	var path []string
	for _, s := range argv {
		if s != "help" && !strings.HasPrefix(s, "-") {
			path = append(path, s)
		}
	}
	if len(path) == 0 {
		a.ShowHelp()
		return
	}
	var buf bytes.Buffer
	out := a.Term.Out
	a.Term.Out = &buf
	a.ShowHelp()
	a.Term.Out = out
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "xrayctl "+path[0]) {
			fmt.Fprintln(out, line)
		}
	}
	fmt.Fprintln(out, optionsHelp)
}

const optionsHelp = `全局选项：--non-interactive 禁止询问；--json 输出结果；--help 查看分组帮助。
  --dry-run 仅预检 inbound add/modify/transport/website/cert/hopping/bandwidth、client add、outbound add/modify。
  新增入站协议：vless、naive、anytls、hy2、ss2022、tsubasa、http、socks5。
  监听参数：--tag 标签 --address 本机IP --port 端口 --user 用户 --password-file 文件或-
  TLS：--cert 托管标识 或 --cert-file 证书 --key-file 私钥，可选 --sni 域名。
  VLESS：--security none|tls|reality --network raw|xhttp|ws [--path 路径] [--target 主机:端口]
  Naive：--website builtin|URL；HY2：--range 起止端口 --up Mbps --down Mbps
  SS2022：--obfs on|off [--obfs-host 域名]；Tsubasa：--mode none|quic
  密码使用单行文件，- 表示标准输入。仅明确支持的操作接受 --yes。`
