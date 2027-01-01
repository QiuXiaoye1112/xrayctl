package protocol

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

// RandomHex generates n random bytes formatted as lowercase hex (2*n chars).
func RandomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// GenerateUUID generates a lowercase UUID v4 string (via xray binary if present, else crypto/rand).
func GenerateUUID(xrayBin string) string {
	if xrayBin != "" {
		if fi, err := os.Stat(xrayBin); err == nil && (fi.Mode()&0o111) != 0 {
			if out, err := exec.Command(xrayBin, "uuid").Output(); err == nil {
				lines := strings.Split(strings.TrimSpace(string(out)), "\n")
				if len(lines) > 0 && validate.UUID(strings.TrimSpace(lines[len(lines)-1])) {
					return strings.TrimSpace(lines[len(lines)-1])
				}
			}
		}
	}
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// GenerateRealityKeys invokes `xray x25519` to generate a REALITY keypair.
func GenerateRealityKeys(xrayBin string) (privateKey, publicKey string, err error) {
	if xrayBin == "" {
		return "", "", errors.New("生成 REALITY 密钥前请先安装 Xray。")
	}
	fi, err := os.Stat(xrayBin)
	if err != nil || (fi.Mode()&0o111) == 0 {
		return "", "", errors.New("生成 REALITY 密钥前请先安装 Xray。")
	}
	out, err := exec.Command(xrayBin, "x25519").CombinedOutput()
	if err != nil {
		return "", "", fmt.Errorf("无法生成 REALITY 密钥: %s", string(out))
	}
	priv, pub := parseX25519Output(string(out))
	if priv == "" || pub == "" {
		return "", "", fmt.Errorf("无法解析 Xray 生成的 REALITY 密钥：%s", string(out))
	}
	return priv, pub, nil
}

// DeriveRealityPublicKey derives the REALITY public key from privateKey via `xray x25519 -i`.
func DeriveRealityPublicKey(xrayBin, privateKey string) (string, error) {
	if privateKey == "" || xrayBin == "" {
		return "", errors.New("缺少 REALITY 私钥或 Xray 二进制。")
	}
	out, err := exec.Command(xrayBin, "x25519", "-i", privateKey).Output()
	if err != nil {
		return "", err
	}
	_, pub := parseX25519Output(string(out))
	if pub == "" {
		return "", errors.New("无法解析 REALITY 公钥")
	}
	return pub, nil
}

func parseX25519Output(output string) (priv, pub string) {
	for _, line := range strings.Split(output, "\n") {
		idx := strings.Index(line, ":")
		if idx < 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:idx]))
		val := strings.TrimSpace(line[idx+1:])
		if priv == "" && strings.Contains(key, "private") {
			priv = val
		}
		if pub == "" && (strings.Contains(key, "public") || strings.Contains(key, "password")) {
			pub = val
		}
	}
	return priv, pub
}

// BuildStreamSettings interactively configures transport and security settings.
func BuildStreamSettings(term *ui.Terminal, allowReality bool, xrayBin string, promptTLS func() (string, string, string, error), rndHex func(int) string) (stream map[string]any, publicKey string, err error) {
	term.WizardStep(2, 4, "传输与安全配置")
	if rndHex == nil {
		rndHex = RandomHex
	}
	var security string
	if allowReality {
		choice, err := term.Select("security", "选择加密方式", []string{"reality", "tls", "none"}, "REALITY", "TLS", "无")
		if err != nil {
			return nil, "", err
		}
		switch choice {
		case 1:
			security = "reality"
		case 2:
			security = "tls"
		default:
			security = "none"
		}
	} else {
		choice, err := term.Select("security", "选择加密方式", []string{"tls", "none"}, "TLS", "无")
		if err != nil {
			return nil, "", err
		}
		if choice == 1 {
			security = "tls"
		} else {
			security = "none"
		}
	}

	var method string
	if security == "reality" {
		tc, err := term.Select("network", "选择传输方式", []string{"raw", "xhttp"}, "RAW", "XHTTP")
		if err != nil {
			return nil, "", err
		}
		if tc == 2 {
			method = "xhttp"
		} else {
			method = "raw"
		}
	} else {
		tc, err := term.Select("network", "选择传输方式", []string{"raw", "xhttp", "ws"}, "RAW", "XHTTP", "WebSocket")
		if err != nil {
			return nil, "", err
		}
		switch tc {
		case 2:
			method = "xhttp"
		case 3:
			method = "websocket"
		default:
			method = "raw"
		}
	}

	stream = map[string]any{
		"network":  method,
		"security": security,
	}
	switch method {
	case "raw":
		stream["rawSettings"] = map[string]any{
			"acceptProxyProtocol": false,
			"header":              map[string]any{"type": "none"},
		}
	case "xhttp":
		var path string
		for {
			path, err = term.Field("path").PromptValue("XHTTP 路径", "/"+rndHex(6))
			if err != nil {
				return nil, "", err
			}
			if validate.Path(path) {
				break
			}
			term.Warn("路径必须以 / 开头且不含空格。")
		}
		stream["xhttpSettings"] = map[string]any{"path": path, "mode": "auto"}
	case "websocket":
		var path string
		for {
			path, err = term.Field("path").PromptValue("WebSocket 路径", "/"+rndHex(6))
			if err != nil {
				return nil, "", err
			}
			if validate.Path(path) {
				break
			}
			term.Warn("路径必须以 / 开头且不含空格。")
		}
		stream["wsSettings"] = map[string]any{"path": path, "acceptProxyProtocol": false}
	}

	switch security {
	case "reality":
		target, err := term.Field("target").PromptValidated("REALITY 目标", "www.microsoft.com:443", validate.RealityTarget, "目标格式应为 域名:端口，请重新输入。")
		if err != nil {
			return nil, "", err
		}
		defaultSNI := target
		if idx := strings.LastIndex(target, ":"); idx > 0 {
			defaultSNI = target[:idx]
		}
		sni, err := term.Field("sni").PromptValidated("REALITY serverName/SNI", defaultSNI, validate.Domain, "SNI 必须是有效域名，请重新输入。")
		if err != nil {
			return nil, "", err
		}
		priv, pub, err := GenerateRealityKeys(xrayBin)
		if err != nil {
			return nil, "", err
		}
		stream["realitySettings"] = map[string]any{
			"show":        false,
			"target":      target,
			"xver":        0,
			"serverNames": []any{sni},
			"privateKey":  priv,
			"shortIds":    []any{rndHex(8)},
			"maxTimeDiff": 0,
		}
		publicKey = pub
	case "tls":
		cert, key, sni, err := promptTLS()
		if err != nil {
			return nil, "", err
		}
		alpn := []any{"h2", "http/1.1"}
		if method == "websocket" {
			alpn = []any{"http/1.1"}
		}
		stream["tlsSettings"] = map[string]any{
			"serverName":   sni,
			"alpn":         alpn,
			"minVersion":   "1.2",
			"certificates": []any{map[string]any{"certificateFile": cert, "keyFile": key}},
		}
	}
	return stream, publicKey, nil
}

// UsesTLS identifies certificate-backed inbounds independently of transport.
func UsesTLS(inbound map[string]any) bool {
	return jsonx.String(jsonx.Map(inbound, "streamSettings"), "security") == "tls"
}

// StreamNetwork reads network (falling back to legacy method, then "raw").
func StreamNetwork(inbound map[string]any) string {
	ss := jsonx.Map(inbound, "streamSettings")
	if n := jsonx.String(ss, "network"); n != "" {
		return n
	}
	if m := jsonx.String(ss, "method"); m != "" {
		return m
	}
	return "raw"
}
