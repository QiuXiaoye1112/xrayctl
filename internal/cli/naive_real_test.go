package cli

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/naive"
)

func naiveProbes(t *testing.T, a *App, in map[string]any, cert string, srv *httptest.Server, payload []byte, check func(error)) trafficProbes {
	start := frontendStarter(t, a, naive.Run, check)
	port, _ := jsonx.Int(in, "port")
	roots := x509.NewCertPool()
	pem, err := os.ReadFile(cert)
	check(err)
	if !roots.AppendCertsFromPEM(pem) {
		t.Fatal("certificate")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "any.test"}, ForceAttemptHTTP2: true}
	t.Cleanup(transport.CloseIdleConnections)
	client := http.Client{Transport: transport, Timeout: 4 * time.Second}
	probe := func(name, password string) bool {
		req, e := http.NewRequest("CONNECT", fmt.Sprintf("https://127.0.0.1:%d", port), strings.NewReader("GET / HTTP/1.0\r\nHost: any.test\r\n\r\n"))
		check(e)
		req.Host = srv.Listener.Addr().String()
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(name+":"+password)))
		req.Header.Set("Padding-Type-Request", "0")
		res, e := client.Do(req)
		if e != nil {
			t.Log(e)
			return false
		}
		defer res.Body.Close()
		data, e := io.ReadAll(res.Body)
		return e == nil && res.StatusCode == 200 && res.ProtoMajor == 2 && res.Header.Get("Padding-Type-Reply") == "0" && bytes.HasSuffix(data, payload)
	}
	first := true
	return trafficProbes{restart: func(tag string) {
		transport.CloseIdleConnections()
		start(tag)
		if probe("bob", "secret-alice") {
			t.Fatal("wrong password accepted")
		}
		if first {
			testNaiveHTTP1(t, roots, port, srv.Listener.Addr().String())
		}
		if bin := os.Getenv("XRAYCTL_NAIVE_BIN"); first && bin != "" {
			testNaiveClient(t, bin, cert, port, srv.URL, payload)
		}
		first = false
	}, tcp: func(name string) bool {
		original := name
		if name == "carol" {
			original = "alice"
		}
		return probe(name, "secret-"+original)
	}}
}

func testNaiveHTTP1(t *testing.T, roots *x509.CertPool, port int, target string) {
	t.Helper()
	transport := &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs: roots, ServerName: "any.test", NextProtos: []string{"http/1.1"},
	}}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: 4 * time.Second}
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodConnect} {
		req, err := http.NewRequest(method, fmt.Sprintf("https://127.0.0.1:%d/", port), nil)
		if err != nil {
			t.Fatal(err)
		}
		want := http.StatusOK
		if method == http.MethodConnect {
			req.Host, req.URL.Path = target, ""
			req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("alice:secret-alice")))
			want = http.StatusMethodNotAllowed
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.TLS.NegotiatedProtocol != "http/1.1" || res.StatusCode != want ||
			(method == http.MethodGet && !bytes.Contains(body, []byte("<title>山间一日"))) ||
			(method == http.MethodHead && len(body) != 0) ||
			(method == http.MethodConnect && res.Header.Get("Allow") != "GET, HEAD") {
			t.Fatalf("%s: ALPN %q, status %d, allow %q, body %q, error %v", method, res.TLS.NegotiatedProtocol, res.StatusCode, res.Header.Get("Allow"), body, err)
		}
		t.Logf("%s %s: %d", res.Proto, method, res.StatusCode)
	}
}

func testNaiveClient(t *testing.T, bin, cert string, port int, target string, want []byte) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	cmd := exec.CommandContext(t.Context(), bin, "--listen=socks://"+addr, fmt.Sprintf("--proxy=https://alice:secret-alice@any.test:%d", port), "--host-resolver-rules=MAP any.test 127.0.0.1", "--log")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+cert)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	for range 100 {
		c, e := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if e == nil {
			c.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	proxy := &http.Transport{DisableKeepAlives: true, Proxy: http.ProxyURL(&url.URL{Scheme: "socks5", Host: addr})}
	defer proxy.CloseIdleConnections()
	client := http.Client{Transport: proxy, Timeout: 6 * time.Second}
	res, err := client.Get(target)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	got, err := io.ReadAll(res.Body)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("official client: %d bytes, %v", len(got), err)
	}
	// Force separate SOCKS connections through one official client. Every
	// payload exceeds eight maximum-size padding frames in both directions.
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Write(body)
	}))
	defer echo.Close()
	t.Run("official-roundtrip", func(t *testing.T) {
		for i := range 4 {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				data := bytes.Repeat([]byte{byte(i), 0, 0xff, 0x5a}, 1<<18)
				res, err := client.Post(echo.URL, "application/octet-stream", bytes.NewReader(data))
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				got, err := io.ReadAll(res.Body)
				if err != nil || res.StatusCode != http.StatusOK || !bytes.Equal(got, data) {
					t.Fatalf("official client: HTTP %d, %d bytes, %v", res.StatusCode, len(got), err)
				}
			})
		}
	})
	t.Log("official NaiveProxy client OK")
}
