package naive

import (
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestClient(front *httptest.Server, h2 bool) *http.Client {
	tr := front.Client().Transport.(*http.Transport).Clone()
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetHTTP1(!h2)
	tr.Protocols.SetHTTP2(h2)
	tr.TLSClientConfig.NextProtos = nil
	return &http.Client{Transport: tr, Timeout: 3 * time.Second}
}

func TestWebsiteIsolation(t *testing.T) {
	const customServer = "custom-origin/1.0"
	const connectBody = "method not allowed by origin"
	var calls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("X-Forwarded-For") == "spoof" {
			t.Error("leaked proxy credentials or spoofed IP")
		}
		if via := r.Header.Get("Via"); strings.Contains(via, "xrayctl") || via == "" {
			t.Errorf("unexpected Via header: %q", via)
		}
		w.Header().Set("Server", customServer)
		if r.Method == http.MethodConnect {
			if r.Header.Get("Padding") != "" || r.Header.Get("Padding-Type-Request") != "" {
				t.Errorf("leaked padding headers: Padding=%q Padding-Type-Request=%q", r.Header.Get("Padding"), r.Header.Get("Padding-Type-Request"))
			}
			if r.Host == "example.org:443" {
				t.Errorf("forwarded probed Host %q instead of target", r.Host)
			}
			if r.URL.Path != "" {
				t.Errorf("expected empty CONNECT path, got %q", r.URL.Path)
			}
			w.WriteHeader(http.StatusMethodNotAllowed)
			fmt.Fprint(w, connectBody)
			return
		}
		fmt.Fprint(w, r.Host+r.RequestURI)
	}))
	defer backend.Close()
	target, _ := url.Parse(backend.URL)
	front := httptest.NewUnstartedServer(&Server{website: websiteHandler(target)})
	front.EnableHTTP2 = true
	front.StartTLS()
	defer front.Close()
	for _, h2 := range []bool{false, true} {
		client := newTestClient(front, h2)
		defer client.Transport.(*http.Transport).CloseIdleConnections()
		for _, method := range []string{http.MethodGet, http.MethodConnect} {
			req, _ := http.NewRequest(method, front.URL+"/style.css?v=1", nil)
			req.Header.Set("Proxy-Authorization", "Basic dTpw")
			req.Header.Set("X-Forwarded-For", "spoof")
			if method == http.MethodConnect {
				req.Host = "example.org:443"
				req.URL.Path = ""
				req.URL.RawQuery = ""
				req.Header.Set("Padding", "probe-padding")
				req.Header.Set("Padding-Type-Request", "1, 0")
			}
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil || (res.ProtoMajor == 2) != h2 {
				t.Fatal(res.Proto, err)
			}
			if method == http.MethodGet && (res.StatusCode != http.StatusOK || string(b) != target.Host+"/style.css?v=1") {
				t.Fatal(res.Status, string(b))
			}
			if method == http.MethodConnect && (res.StatusCode != http.StatusMethodNotAllowed || res.Header.Get("Server") != customServer || string(b) != connectBody) {
				t.Fatalf("h2=%v CONNECT got %d server=%q body=%q", h2, res.StatusCode, res.Header.Get("Server"), string(b))
			}
		}
	}
	if calls.Load() != 4 {
		t.Fatalf("backend got %d requests, want 4", calls.Load())
	}
}

func TestWebsiteConnectStreamingBodyDoesNotBlock(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			t.Errorf("unexpected method %s", r.Method)
		}
		if r.ContentLength != 0 {
			t.Errorf("expected ContentLength 0, got %d", r.ContentLength)
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	defer backend.Close()
	target, _ := url.Parse(backend.URL)
	front := httptest.NewUnstartedServer(&Server{website: websiteHandler(target)})
	front.EnableHTTP2 = true
	front.StartTLS()
	defer front.Close()

	client := newTestClient(front, true)
	defer client.Transport.(*http.Transport).CloseIdleConnections()

	pr, pw := io.Pipe()
	defer pw.Close()
	req, _ := http.NewRequest(http.MethodConnect, front.URL, pr)
	req.Host = "example.org:443"
	req.URL.Path = ""
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("got status %d, want 405", res.StatusCode)
	}
}

func TestWebsiteRejectsUpstreamConnect2xx(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()
	target, _ := url.Parse(backend.URL)
	front := httptest.NewUnstartedServer(&Server{website: websiteHandler(target)})
	front.EnableHTTP2 = true
	front.StartTLS()
	defer front.Close()

	for _, h2 := range []bool{false, true} {
		client := newTestClient(front, h2)
		defer client.Transport.(*http.Transport).CloseIdleConnections()
		req, _ := http.NewRequest(http.MethodConnect, front.URL, nil)
		req.Host = "example.org:443"
		req.URL.Path = ""
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusBadGateway {
			t.Fatalf("h2=%v got status %d, want 502", h2, res.StatusCode)
		}
	}
}

func TestWebsiteDefaultHomepageMethods(t *testing.T) {
	front := httptest.NewUnstartedServer(&Server{website: websiteHandler(nil)})
	front.EnableHTTP2 = true
	front.StartTLS()
	defer front.Close()

	for _, h2 := range []bool{false, true} {
		client := newTestClient(front, h2)
		defer client.Transport.(*http.Transport).CloseIdleConnections()
		for _, tc := range []struct {
			method string
			path   string
			want   int
			allow  string
		}{
			{http.MethodGet, "/", http.StatusOK, ""},
			{http.MethodHead, "/", http.StatusOK, ""},
			{http.MethodPost, "/", http.StatusMethodNotAllowed, "GET, HEAD"},
			{http.MethodPost, "/journal/", http.StatusMethodNotAllowed, "GET, HEAD"},
			{http.MethodConnect, "", http.StatusMethodNotAllowed, "GET, HEAD"},
			{http.MethodGet, "/missing", http.StatusNotFound, ""},
		} {
			req, _ := http.NewRequest(tc.method, front.URL+tc.path, nil)
			if tc.method == http.MethodConnect {
				req.Host = "example.org:443"
				req.URL.Path = ""
			}
			res, err := client.Do(req)
			if err != nil {
				t.Fatalf("h2=%v %s %s: %v", h2, tc.method, tc.path, err)
			}
			body, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != tc.want || (tc.allow != "" && res.Header.Get("Allow") != tc.allow) {
				t.Fatalf("h2=%v %s %s: got %d Allow=%q, want %d Allow=%q", h2, tc.method, tc.path, res.StatusCode, res.Header.Get("Allow"), tc.want, tc.allow)
			}
			if tc.method == http.MethodGet && tc.path == "/missing" {
				if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") || !strings.Contains(string(body), "404") || strings.Contains(string(body), "404 page not found") {
					t.Fatalf("h2=%v /missing: expected styled HTML 404, got ct=%q body=%q", h2, ct, string(body))
				}
			}
		}
	}
}

func TestWebsiteDefaultSiteAssetsAndLinks(t *testing.T) {
	front := httptest.NewUnstartedServer(&Server{website: websiteHandler(nil)})
	front.EnableHTTP2 = true
	front.StartTLS()
	defer front.Close()

	client := newTestClient(front, true)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	defer client.Transport.(*http.Transport).CloseIdleConnections()

	// Home page headers & If-Modified-Since -> 304.
	res, err := client.Get(front.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	homeBody, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") || !strings.Contains(string(homeBody), "<title>山间一日") {
		t.Fatalf("home unexpected: %d %q", res.StatusCode, res.Header.Get("Content-Type"))
	}
	lastMod := res.Header.Get("Last-Modified")
	if lastMod == "" {
		t.Fatal("missing Last-Modified header on /")
	}
	imsReq, _ := http.NewRequest(http.MethodGet, front.URL+"/", nil)
	imsReq.Header.Set("If-Modified-Since", lastMod)
	imsRes, err := client.Do(imsReq)
	if err != nil {
		t.Fatal(err)
	}
	imsRes.Body.Close()
	if imsRes.StatusCode != http.StatusNotModified {
		t.Fatalf("If-Modified-Since got %d, want 304", imsRes.StatusCode)
	}

	// Trailing slash redirect on directory route.
	redirRes, err := client.Get(front.URL + "/journal")
	if err != nil {
		t.Fatal(err)
	}
	redirRes.Body.Close()
	if redirRes.StatusCode != http.StatusMovedPermanently || redirRes.Header.Get("Location") != "/journal/" {
		t.Fatalf("/journal redirect: got %d Location=%q", redirRes.StatusCode, redirRes.Header.Get("Location"))
	}

	// Pages & assets.
	checks := []struct {
		path string
		ct   string
	}{
		{"/index.html", "text/html"},
		{"/journal/", "text/html"},
		{"/gallery/", "text/html"},
		{"/about/", "text/html"},
		{"/posts/alpine-lake/", "text/html"},
		{"/posts/cedar-ridge/", "text/html"},
		{"/posts/night-ridge/", "text/html"},
		{"/assets/style.css", "text/css"},
		{"/assets/app.js", "application/javascript"},
		{"/assets/plate-lake.svg", "image/svg+xml"},
		{"/assets/plate-contour.svg", "image/svg+xml"},
		{"/assets/plate-botany.svg", "image/svg+xml"},
		{"/assets/plate-constellation.svg", "image/svg+xml"},
		{"/favicon.svg", "image/svg+xml"},
		{"/robots.txt", "text/plain"},
		{"/sitemap.xml", "application/xml"},
		{"/feed.xml", "application/xml"},
	}
	for _, tc := range checks {
		r, err := client.Get(front.URL + tc.path)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK || !strings.HasPrefix(r.Header.Get("Content-Type"), tc.ct) || len(b) == 0 {
			t.Fatalf("GET %s: status=%d ct=%q len=%d", tc.path, r.StatusCode, r.Header.Get("Content-Type"), len(b))
		}
		if tc.path == "/sitemap.xml" || tc.path == "/feed.xml" || tc.path == "/robots.txt" {
			if strings.Contains(string(b), "{{ORIGIN}}") {
				t.Fatalf("%s contains unreplaced {{ORIGIN}}", tc.path)
			}
		}
	}

	// Verify every local href/src across all embedded HTML files resolves to HTTP 200.
	linkRe := regexp.MustCompile(`(?:href|src)="(/[^"]*)"`)
	seen := make(map[string]bool)
	err = fs.WalkDir(siteSubFS, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(name, ".html") {
			return err
		}
		raw, err := fs.ReadFile(siteSubFS, name)
		if err != nil {
			return err
		}
		for _, m := range linkRe.FindAllStringSubmatch(string(raw), -1) {
			u := m[1]
			if seen[u] {
				continue
			}
			seen[u] = true
			r, err := client.Get(front.URL + u)
			if err != nil {
				return fmt.Errorf("%s -> %s: %w", name, u, err)
			}
			r.Body.Close()
			if r.StatusCode != http.StatusOK {
				return fmt.Errorf("%s -> %s: status %d", name, u, r.StatusCode)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWebsiteRejectInvalidOrigin(t *testing.T) {
	for _, v := range []any{"", 1, "file:///tmp", "https://u:p@example.org", "http://:80", "http://localhost:65536", "https://example.org/a", "http://host?x=1"} {
		if _, err := websiteTarget(object{"streamSettings": object{websiteKey: v}}); err == nil {
			t.Errorf("accepted %v", v)
		}
	}
}
