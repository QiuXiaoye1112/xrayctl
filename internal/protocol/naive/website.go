package naive

import (
	"bytes"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

//go:embed all:site
var siteFiles embed.FS

var (
	siteSubFS, _ = fs.Sub(siteFiles, "site")
	siteModTime  = time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
)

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
		return http.HandlerFunc(serveDefaultSite)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.ResponseHeaderTimeout = 20 * time.Second
	var token [4]byte
	_, _ = rand.Read(token[:])
	via := "1.1 p" + hex.EncodeToString(token[:])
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
		if r.Method == http.MethodConnect {
			forwardConnect(w, r, transport, target, via)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

func serveDefaultSite(w http.ResponseWriter, r *http.Request) {
	clean := path.Clean("/" + r.URL.Path)
	var resolved string
	if clean == "/" {
		resolved = "index.html"
	} else {
		rel := strings.TrimPrefix(clean, "/")
		info, err := fs.Stat(siteSubFS, rel)
		if err != nil {
			serveNotFoundPage(w, r)
			return
		}
		if info.IsDir() {
			indexPath := path.Join(rel, "index.html")
			if _, err := fs.Stat(siteSubFS, indexPath); err != nil {
				serveNotFoundPage(w, r)
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			if !strings.HasSuffix(r.URL.Path, "/") {
				http.Redirect(w, r, clean+"/", http.StatusMovedPermanently)
				return
			}
			resolved = indexPath
		} else {
			resolved = rel
		}
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	data, err := fs.ReadFile(siteSubFS, resolved)
	if err != nil {
		serveNotFoundPage(w, r)
		return
	}

	switch resolved {
	case "sitemap.xml", "feed.xml", "robots.txt":
		data = bytes.ReplaceAll(data, []byte("{{ORIGIN}}"), []byte(requestOrigin(r)))
	}

	if ct := staticContentType(resolved); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if strings.HasPrefix(resolved, "assets/") || resolved == "favicon.svg" {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=300")
	}
	http.ServeContent(w, r, path.Base(resolved), siteModTime, bytes.NewReader(data))
}

func serveNotFoundPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	data, err := fs.ReadFile(siteSubFS, "404.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusNotFound)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func staticContentType(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".js":
		return "application/javascript; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".xml":
		return "application/xml; charset=utf-8"
	case ".txt":
		return "text/plain; charset=utf-8"
	default:
		return ""
	}
}

func requestOrigin(r *http.Request) string {
	host := strings.TrimSpace(r.Host)
	if host == "" || strings.ContainsAny(host, " /\\@?#<>\"'\r\n") {
		return ""
	}
	if h, p, err := net.SplitHostPort(host); err == nil {
		if h == "" || p == "" {
			return ""
		}
		if port, err := strconv.Atoi(p); err != nil || port <= 0 || port > 65535 {
			return ""
		}
	}
	return "https://" + host
}

var hopByHopHeaders = map[string]struct{}{
	"Connection":          {},
	"Keep-Alive":          {},
	"Proxy-Authenticate":  {},
	"Proxy-Authorization": {},
	"Proxy-Connection":    {},
	"Te":                  {},
	"Trailer":             {},
	"Transfer-Encoding":   {},
	"Upgrade":             {},
}

func connectionTokens(h http.Header) map[string]struct{} {
	var tokens map[string]struct{}
	for _, v := range h.Values("Connection") {
		for _, name := range strings.Split(v, ",") {
			if name = strings.TrimSpace(name); name != "" {
				if tokens == nil {
					tokens = make(map[string]struct{})
				}
				tokens[http.CanonicalHeaderKey(name)] = struct{}{}
			}
		}
	}
	return tokens
}

func isHopByHop(key string, connTokens map[string]struct{}) bool {
	if _, ok := hopByHopHeaders[key]; ok {
		return true
	}
	_, ok := connTokens[key]
	return ok
}

func forwardConnect(w http.ResponseWriter, r *http.Request, transport http.RoundTripper, target *url.URL, via string) {
	outURL := &url.URL{Scheme: target.Scheme, Host: target.Host}
	out, err := http.NewRequestWithContext(r.Context(), http.MethodConnect, outURL.String(), http.NoBody)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	out.URL.Path = ""
	out.URL.RawPath = ""
	out.Host = target.Host
	out.ContentLength = 0

	connTokens := connectionTokens(r.Header)
	for k, vv := range r.Header {
		ck := http.CanonicalHeaderKey(k)
		if isHopByHop(ck, connTokens) {
			continue
		}
		switch ck {
		case "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "Padding", "Padding-Type-Request":
			continue
		}
		for _, v := range vv {
			out.Header.Add(ck, v)
		}
	}
	if _, ok := out.Header["User-Agent"]; !ok {
		out.Header["User-Agent"] = nil
	}
	out.Header.Add("Via", via)
	if clientIP, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		out.Header.Set("X-Forwarded-For", clientIP)
	}
	out.Header.Set("X-Forwarded-Host", r.Host)
	if r.TLS != nil {
		out.Header.Set("X-Forwarded-Proto", "https")
	} else {
		out.Header.Set("X-Forwarded-Proto", "http")
	}

	resp, err := transport.RoundTrip(out)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		w.WriteHeader(http.StatusBadGateway)
		return
	}

	respConnTokens := connectionTokens(resp.Header)
	for k, vv := range resp.Header {
		ck := http.CanonicalHeaderKey(k)
		if isHopByHop(ck, respConnTokens) {
			continue
		}
		for _, v := range vv {
			w.Header().Add(ck, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 1<<20))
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
	if t.Batch != nil {
		addr, err := t.Answer("website", "builtin")
		if err != nil {
			return false, err
		}
		return (inbound{}).SetWebsite(in, addr)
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

func (inbound) Website(in object) string {
	return jsonx.StringOr(jsonx.Map(in, "streamSettings"), websiteKey, "builtin")
}
func (inbound) SetWebsite(in object, addr string) (bool, error) {
	settings := jsonx.Map(in, "streamSettings")
	if settings == nil {
		return false, errors.New("缺少入站传输配置")
	}
	current := jsonx.String(settings, websiteKey)
	if addr == "builtin" {
		delete(settings, websiteKey)
		return current != "", nil
	}
	if _, err := websiteTarget(object{"streamSettings": object{websiteKey: addr}}); err != nil {
		return false, err
	}
	settings[websiteKey] = addr
	return current != addr, nil
}
