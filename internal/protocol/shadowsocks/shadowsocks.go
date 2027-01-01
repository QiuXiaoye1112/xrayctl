package shadowsocks

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/validate"
)

// SS2022Method is the only supported Shadowsocks cipher.
const SS2022Method = "2022-blake3-aes-256-gcm"

type shadowsocksProtocol struct{ protocol.BaseProtocol }

func NewProtocol() protocol.Protocol { return shadowsocksProtocol{} }

// GenerateSS2022Key returns a random 32-byte base64 key.
func GenerateSS2022Key() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

func (shadowsocksProtocol) Capabilities() protocol.Capabilities {
	return protocol.Capabilities{
		ID:                    "shadowsocks",
		DisplayName:           "SS2022",
		ShortName:             "SS2022",
		UserModel:             protocol.UserModelClients,
		CredentialField:       "password",
		CredentialLabel:       "密钥",
		DefaultNetwork:        "tcp,udp",
		SupportsTransportEdit: true,
		ClientLabelPrompt:     "用户名称/邮箱",
		ClientConfigLabel:     "分享信息",
	}
}

func (shadowsocksProtocol) ValidateInbound(inbound map[string]any) error {
	settings := jsonx.Map(inbound, "settings")
	if jsonx.String(settings, "method") != SS2022Method {
		return fmt.Errorf("Shadowsocks 仅支持 %s", SS2022Method)
	}
	listen := jsonx.String(inbound, "listen")
	network := jsonx.String(settings, "network")
	if network != "tcp,udp" && !(network == "tcp" && listen == "127.0.0.1") {
		return fmt.Errorf("无效的 SS2022 network：%s", network)
	}
	serverKey := jsonx.String(settings, "password")
	if !validate.SS2022Key(serverKey) {
		return errors.New("SS2022 服务端密钥格式无效")
	}
	clients := jsonx.Slice(settings, "clients")
	if len(clients) == 0 {
		return errors.New("SS2022 入站至少需要一个用户")
	}
	seen := map[string]bool{serverKey: true}
	for _, raw := range clients {
		c, ok := raw.(map[string]any)
		if !ok {
			return errors.New("SS2022 用户配置无效")
		}
		if c["address"] != nil || jsonx.String(c, "method") != "" {
			return errors.New("SS2022 用户不应包含 address 或 method 字段")
		}
		pw := jsonx.String(c, "password")
		if !validate.SS2022Key(pw) {
			return errors.New("SS2022 用户密钥格式无效")
		}
		if seen[pw] {
			return errors.New("SS2022 服务端与用户密钥必须互不相同")
		}
		seen[pw] = true
	}
	return nil
}

func (shadowsocksProtocol) IsUserEligible(inbound map[string]any) bool {
	settings := jsonx.Map(inbound, "settings")
	return jsonx.String(settings, "method") == SS2022Method && jsonx.Slice(settings, "clients") != nil
}

func (shadowsocksProtocol) SocketNetwork(inbound map[string]any) string {
	return jsonx.StringOr(jsonx.Map(inbound, "settings"), "network", "tcp,udp")
}

func (shadowsocksProtocol) ShortName(inbound map[string]any) string {
	if jsonx.String(jsonx.Map(inbound, "settings"), "method") == SS2022Method {
		return "SS2022"
	}
	return "SS"
}

func (shadowsocksProtocol) DisplayName(inbound map[string]any) string {
	if jsonx.String(jsonx.Map(inbound, "settings"), "method") == SS2022Method {
		return "SS2022"
	}
	return "SHADOWSOCKS"
}

func obfsMeta(meta map[string]any, tag string) map[string]any {
	obfs := jsonx.Map(jsonx.InboundMeta(meta, tag), "obfs")
	if obfs != nil && jsonx.Bool(obfs, "enabled") {
		return obfs
	}
	return nil
}

func (shadowsocksProtocol) TransportLabel(inbound, meta map[string]any) string {
	if obfsMeta(meta, jsonx.String(inbound, "tag")) != nil {
		return "http"
	}
	return jsonx.StringOr(jsonx.Map(inbound, "settings"), "network", "tcp")
}

func (shadowsocksProtocol) SummaryTransport(inbound, meta map[string]any) string {
	netw := jsonx.StringOr(jsonx.Map(inbound, "settings"), "network", "tcp")
	if obfsMeta(meta, jsonx.String(inbound, "tag")) != nil {
		if netw == "tcp,udp" {
			return "tcp/udp+http"
		}
		return "tcp+http"
	}
	return netw
}

func (shadowsocksProtocol) SecurityLabel(map[string]any) string { return "AEAD" }

func (shadowsocksProtocol) SummarySecurity(inbound map[string]any) string {
	return jsonx.StringOr(jsonx.Map(inbound, "settings"), "method", "AEAD")
}

// BuildShadowsocks constructs an SS2022 inbound object.
func BuildShadowsocks(tag, listen string, port int, email, network, serverKey, userKey string) (map[string]any, error) {
	var err error
	if serverKey == "" {
		serverKey, err = GenerateSS2022Key()
		if err != nil {
			return nil, err
		}
	}
	if userKey == "" {
		userKey, err = GenerateSS2022Key()
		if err != nil {
			return nil, err
		}
	}
	if network == "" {
		network = "tcp,udp"
	}
	return map[string]any{
		"tag":      tag,
		"listen":   listen,
		"port":     port,
		"protocol": "shadowsocks",
		"settings": map[string]any{
			"method":   SS2022Method,
			"password": serverKey,
			"network":  network,
			"clients": []any{
				map[string]any{"email": email, "password": userKey, "level": 0},
			},
		},
		"sniffing": map[string]any{
			"enabled":      true,
			"destOverride": []any{"http", "tls", "quic"},
			"routeOnly":    true,
		},
	}, nil
}

// BuildObfsMeta constructs the metadata object stored under meta.inbounds[tag].obfs.
func BuildObfsMeta(tag, obfsHost, listen string, port, localPort int, dualStack bool) map[string]any {
	m := map[string]any{
		"enabled":   true,
		"type":      "http",
		"host":      obfsHost,
		"listen":    listen,
		"port":      port,
		"localPort": localPort,
		"service":   "xrayctl-obfs-" + tag,
	}
	if dualStack {
		m["dualStack"] = true
	}
	return m
}

func (shadowsocksProtocol) Wizard(ctx *protocol.WizardContext) (*protocol.InboundBuildResult, error) {
	ctx.Term.WizardStep(2, 4, "HTTP 混淆设置")
	obfsChoice, err := ctx.Term.Select("obfs", "HTTP 混淆 (simple-obfs)", []string{"off", "on"}, "关闭", "开启")
	if err != nil {
		return nil, err
	}
	obfsHost := ""
	if obfsChoice == 2 {
		obfsHost, err = ctx.Term.Field("obfs-host").PromptValidated("混淆域名 (obfs-host)", "", validate.Domain, "混淆域名格式无效，请重新输入。")
		if err != nil {
			return nil, err
		}
	}
	ctx.Term.WizardStep(3, 4, "监听参数与连接地址")
	rnd := ctx.RandomHex
	if rnd == nil {
		rnd = protocol.RandomHex
	}
	tag, listen, port, err := protocol.PromptStandardListener(ctx, "shadowsocks-"+rnd(2), "tcp,udp")
	if err != nil {
		return nil, err
	}
	xrayListen, xrayPort := listen, port
	var metaPatch map[string]any
	if obfsChoice == 2 {
		localPort, err := ctx.SuggestPortExcluding(port)
		if err != nil {
			return nil, errors.New("无法分配内部转发端口。")
		}
		xrayListen = "127.0.0.1"
		xrayPort = localPort
		metaPatch = map[string]any{"obfs": BuildObfsMeta(tag, obfsHost, listen, port, localPort, false)}
	}
	ctx.Term.WizardStep(4, 4, "创建初始访问用户")
	email, err := ctx.PromptClientLabel(tag, "首个用户名称/邮箱", "user-"+rnd(2), "", "shadowsocks")
	if err != nil {
		return nil, err
	}
	inb, err := BuildShadowsocks(tag, xrayListen, xrayPort, email, "tcp,udp", "", "")
	if err != nil {
		return nil, err
	}
	return &protocol.InboundBuildResult{
		Inbound:   inb,
		Host:      listen,
		MetaPatch: metaPatch,
	}, nil
}

func (shadowsocksProtocol) ModifyTransport(ctx *protocol.EditContext) error {
	existingObfs := obfsMeta(ctx.Meta, ctx.Tag)
	wasObfs := existingObfs != nil
	choice, err := ctx.Term.Select("obfs", "HTTP 混淆 (simple-obfs)", []string{"off", "on"}, "关闭", "开启")
	if err != nil {
		return err
	}
	if choice == 2 {
		obfsHost, err := ctx.Term.Field("obfs-host").PromptValidated("混淆域名 (obfs-host)", "", validate.Domain, "混淆域名格式无效，请重新输入。")
		if err != nil {
			return err
		}
		if err := ctx.Term.CheckAnswers(); err != nil {
			return err
		}
		if ctx.EnsureObfsInstalled != nil {
			if err := ctx.EnsureObfsInstalled(); err != nil {
				return err
			}
		}
		localPort, ok := jsonx.Int(existingObfs, "localPort")
		if !ok || localPort <= 0 || localPort == ctx.EffectivePort {
			localPort, err = ctx.SuggestPortExcluding(ctx.EffectivePort)
			if err != nil {
				return errors.New("无法分配内部转发端口。")
			}
		}
		dualStack := ctx.EffectiveListen == "::" && (!wasObfs || jsonx.Bool(existingObfs, "dualStack"))
		patch := map[string]any{
			"obfs": BuildObfsMeta(ctx.Tag, obfsHost, ctx.EffectiveListen, ctx.EffectivePort, localPort, dualStack),
		}
		err = ctx.CommitInboundSet(func(cfg map[string]any) error {
			_, inb := jsonx.FindInbound(cfg, ctx.Tag)
			if inb == nil {
				return fmt.Errorf("找不到入站：%s", ctx.Tag)
			}
			inb["listen"] = "127.0.0.1"
			inb["port"] = localPort
			jsonx.EnsureMap(inb, "settings")["network"] = "tcp,udp"
			return nil
		}, ctx.PublicHost, patch)
		if err != nil {
			return err
		}
		if ctx.SetupObfsService != nil {
			if err := ctx.SetupObfsService(ctx.Tag); err != nil {
				ctx.Term.Warn("混淆参数已更新，但 obfs-server 服务启动失败，请检查 HTTP 混淆状态。")
			}
		}
		if ctx.AfterConfigChange != nil {
			ctx.AfterConfigChange()
		}
		ctx.Term.Info("HTTP 混淆已启用/更新，请重新导出客户端分享链接。")
		return nil
	}

	if err := ctx.Term.CheckAnswers(); err != nil {
		return err
	}
	if !wasObfs {
		ctx.Term.Info("该入站当前未开启 HTTP 混淆，配置未变更。")
		return nil
	}
	ok, err := ctx.Term.Confirm(fmt.Sprintf("关闭 %s 的 HTTP 混淆并恢复直连 TCP/UDP？", ctx.Tag), true)
	if err != nil {
		return err
	}
	if !ok {
		ctx.Term.Info("已取消。")
		return nil
	}
	hadActive := ctx.IsObfsActive != nil && ctx.IsObfsActive(ctx.Tag)
	if ctx.StopObfsService != nil {
		ctx.StopObfsService(ctx.Tag)
	}
	err = ctx.CommitInboundSet(func(cfg map[string]any) error {
		_, inb := jsonx.FindInbound(cfg, ctx.Tag)
		if inb == nil {
			return fmt.Errorf("找不到入站：%s", ctx.Tag)
		}
		inb["listen"] = ctx.EffectiveListen
		inb["port"] = ctx.EffectivePort
		jsonx.EnsureMap(inb, "settings")["network"] = "tcp,udp"
		return nil
	}, ctx.PublicHost, map[string]any{"obfs": nil})
	if err != nil {
		if hadActive && ctx.SetupObfsService != nil {
			_ = ctx.SetupObfsService(ctx.Tag)
		}
		return err
	}
	if ctx.RemoveObfsService != nil {
		ctx.RemoveObfsService(ctx.Tag)
	}
	if ctx.AfterConfigChange != nil {
		ctx.AfterConfigChange()
	}
	ctx.Term.Info("HTTP 混淆已关闭，请重新导出客户端分享链接。")
	return nil
}

func (shadowsocksProtocol) BuildClient(ctx *protocol.ClientContext) (map[string]any, error) {
	pw, err := GenerateSS2022Key()
	if err != nil {
		return nil, errors.New("无法生成 SS2022 用户密钥。")
	}
	return map[string]any{"email": ctx.Label, "password": pw, "level": 0}, nil
}

func (shadowsocksProtocol) RotateCredential(ctx *protocol.ClientContext) (string, func(map[string]any), error) {
	val, err := GenerateSS2022Key()
	if err != nil {
		return "", nil, errors.New("无法生成 SS2022 用户密钥。")
	}
	label := ctx.Label
	return val, func(inbound map[string]any) {
		for _, raw := range jsonx.Slice(jsonx.Map(inbound, "settings"), "clients") {
			c, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			cur := jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email"))
			if cur == label {
				c["password"] = val
			}
		}
	}, nil
}

func (shadowsocksProtocol) CanDeleteClient(inbound map[string]any, label string) error {
	for _, raw := range jsonx.Slice(jsonx.Map(inbound, "settings"), "clients") {
		c, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email")) != label {
			return nil
		}
	}
	return errors.New("SS2022 入站至少需要一个用户。要停用全部访问，请删除该入站。")
}

func (shadowsocksProtocol) ShareCard(ctx *protocol.ShareContext) []protocol.CardRow {
	obfs := obfsMeta(ctx.Meta, ctx.Tag)
	if obfs != nil {
		obfsHost := jsonx.String(obfs, "host")
		netw := jsonx.StringOr(jsonx.Map(ctx.Inbound, "settings"), "network", "tcp")
		protoText := "SS2022 · TCP · HTTP 混淆"
		if netw == "tcp,udp" {
			protoText = "SS2022 · TCP/UDP · HTTP 混淆"
		}
		return []protocol.CardRow{
			{Key: "协议与传输", Value: protoText},
			{Key: "加密方式", Value: SS2022Method},
			{Key: "混淆域名", Value: obfsHost},
			{Key: "SIP003 插件", Value: "obfs-local;obfs=http;obfs-host=" + obfsHost},
			{Key: "Clash/Mihomo", Value: "plugin: obfs, mode: http, host: " + obfsHost},
			{Key: "连接地址", Value: fmt.Sprintf("%s:%d", ctx.URIHost, ctx.SharePort)},
		}
	}
	return []protocol.CardRow{
		{Key: "协议与传输", Value: "SS2022 · TCP/UDP"},
		{Key: "加密方式", Value: SS2022Method},
		{Key: "连接地址", Value: fmt.Sprintf("%s:%d", ctx.URIHost, ctx.SharePort)},
	}
}

func (shadowsocksProtocol) ShareLinks(ctx *protocol.ShareContext) (bool, string, []protocol.ShareEntry, error) {
	settings := jsonx.Map(ctx.Inbound, "settings")
	serverKey := jsonx.String(settings, "password")
	endpoint := fmt.Sprintf("%s:%d", ctx.URIHost, ctx.SharePort)
	pluginQuery := ""
	if obfs := obfsMeta(ctx.Meta, ctx.Tag); obfs != nil {
		obfsHost := jsonx.String(obfs, "host")
		pluginQuery = "/?plugin=" + url.QueryEscape("obfs-local;obfs=http;obfs-host="+obfsHost)
	}
	var entries []protocol.ShareEntry
	for _, raw := range jsonx.Slice(settings, "clients") {
		c, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		label := jsonx.StringOr(c, "xrayctlLabel", jsonx.String(c, "email"))
		if ctx.Filter != "" && label != ctx.Filter {
			continue
		}
		userInfo := url.QueryEscape(serverKey + ":" + jsonx.String(c, "password"))
		uri := fmt.Sprintf("ss://%s:%s@%s%s#%s",
			SS2022Method, userInfo, endpoint, pluginQuery, url.PathEscape(ctx.Tag+"-"+label))
		entries = append(entries, protocol.ShareEntry{Label: label, URI: uri})
	}
	return true, "ss", entries, nil
}

func (shadowsocksProtocol) ModifyMenuItems(string) []protocol.ExtraMenuItem {
	return []protocol.ExtraMenuItem{
		{Group: "混淆插件", Num: 3, Label: "修改 HTTP 混淆"},
	}
}
