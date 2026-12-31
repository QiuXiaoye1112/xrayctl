package naive

import (
	_ "embed"
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

//go:embed index.html
var homepage string

const websiteKey = "websiteUpstream"

func websiteTarget(in object) (*url.URL, error) {
	raw, exists := jsonx.Map(in, "streamSettings")[websiteKey]
	if !exists {
		return nil, nil
	}
	address, ok := raw.(string)
	u, err := url.Parse(address)
	if !ok || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || strings.ContainsAny(address, "?#") || strings.HasSuffix(u.Host, ":") ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return nil, errors.New("请输入 HTTP 或 HTTPS 网站地址，仅包含主机名和可选端口")
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return nil, errors.New("网站端口应为 1–65535")
		}
	}
	return u, nil
}

func websiteHandler(target *url.URL) http.Handler {
	if target == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if (r.Method == http.MethodGet || r.Method == http.MethodHead) && (r.URL.Path == "/" || r.URL.Path == "/index.html") {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				http.ServeContent(w, r, "index.html", time.Time{}, strings.NewReader(homepage))
				return
			}
			http.NotFound(w, r)
		})
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.ResponseHeaderTimeout = 20 * time.Second
	const via = "1.1 xrayctl"
	proxy := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(target)
			p.Out.Header.Del("Proxy-Authorization")
			p.Out.Header.Add("Via", via)
			p.SetXForwarded()
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.IsAbs() || r.Method == http.MethodTrace {
			http.Error(w, "Bad Request", http.StatusBadRequest)
			return
		}
		for _, v := range r.Header.Values("Via") {
			if strings.Contains(v, via) {
				http.Error(w, "Loop Detected", http.StatusLoopDetected)
				return
			}
		}
		proxy.ServeHTTP(w, r)
	})
}

func (p inbound) ModifyMenuItems(tag string) []protocol.ExtraMenuItem {
	return append(p.TLSProfile.ModifyMenuItems(tag), protocol.ExtraMenuItem{
		Group: "NaiveProxy", Num: 5, Label: "网站设置", Edit: editWebsite,
	})
}

func (p inbound) Wizard(w *protocol.WizardContext) (*protocol.InboundBuildResult, error) {
	return p.WizardWithSettings(w, func(in object) error {
		w.Term.WizardStep(4, 5, "网站设置")
		_, err := chooseWebsite(w.Term, in, false)
		return err
	})
}

func editWebsite(t *ui.Terminal, in object) (bool, error) {
	return chooseWebsite(t, in, true)
}

func chooseWebsite(t *ui.Terminal, in object, editing bool) (bool, error) {
	settings := jsonx.Map(in, "streamSettings")
	current := jsonx.String(settings, websiteKey)
	options := []string{"内置默认网页", "反向代理已有网站"}
	title := ""
	if editing {
		label := options[0]
		if current != "" {
			label = "反向代理 · " + current
		}
		t.KV("当前网站", label, 12)
		title = "网站设置"
		options = append(options, "返回")
	}
	choice, err := t.Choose(title, options...)
	if err != nil || choice == 3 {
		return false, err
	}
	if choice == 1 {
		delete(settings, websiteKey)
		return current != "", nil
	}
	t.Info("填写可公开访问的自有或已获授权的网站地址，例如 http://127.0.0.1:8080 或 https://www.example.com")
	for {
		addr, err := t.PromptValue("网站后端地址", current)
		if err != nil {
			return false, err
		}
		addr = strings.TrimSpace(addr)
		if _, err := websiteTarget(object{"streamSettings": object{websiteKey: addr}}); err != nil {
			if !editing {
				t.Warn(err.Error())
				continue
			}
			return false, err
		}
		settings[websiteKey] = addr
		return current != addr, nil
	}
}
