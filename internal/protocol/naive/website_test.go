package naive

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestWebsiteIsolation(t *testing.T) {
	var calls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("X-Forwarded-For") == "spoof" {
			t.Error("leaked proxy credentials or spoofed IP")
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
		tr := front.Client().Transport.(*http.Transport).Clone()
		tr.Protocols = new(http.Protocols)
		tr.Protocols.SetHTTP1(!h2)
		tr.Protocols.SetHTTP2(h2)
		tr.TLSClientConfig.NextProtos = nil
		client := &http.Client{Transport: tr}
		defer tr.CloseIdleConnections()
		for _, method := range []string{"GET", "CONNECT"} {
			req, _ := http.NewRequest(method, front.URL+"/style.css?v=1", nil)
			req.Header.Set("Proxy-Authorization", "Basic dTpw")
			req.Header.Set("X-Forwarded-For", "spoof")
			if method == "CONNECT" {
				req.Host = "example.org:443"
				req.URL.Path = ""
				req.URL.RawQuery = ""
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
			if method == "GET" && (res.StatusCode != 200 || string(b) != target.Host+"/style.css?v=1") {
				t.Fatal(res.Status, string(b))
			}
			if method == "CONNECT" && res.StatusCode != 404 {
				t.Fatal(res.Status)
			}
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("backend got %d requests", calls.Load())
	}
}

func TestWebsiteRejectInvalidOrigin(t *testing.T) {
	for _, v := range []any{"", 1, "file:///tmp", "https://u:p@example.org", "http://:80", "http://localhost:65536", "https://example.org/a", "http://host?x=1"} {
		if _, err := websiteTarget(object{"streamSettings": object{websiteKey: v}}); err == nil {
			t.Errorf("accepted %v", v)
		}
	}
}
