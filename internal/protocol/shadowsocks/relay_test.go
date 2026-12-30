package shadowsocks

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestResponseHeader(t *testing.T) {
	httpHdr := []byte("GET / HTTP/1.1\r\nHost: example.com\r\n\r\n")
	resp, err := ResponseHeader(httpHdr)
	if err != nil || !strings.HasPrefix(string(resp), "HTTP/1.1 200 OK\r\n") {
		t.Fatalf("HTTP ResponseHeader = (%q, %v)", resp, err)
	}
	wsHdr := []byte("GET /ws HTTP/1.1\r\nHost: example.com\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
	resp, err = ResponseHeader(wsHdr)
	if err != nil || !strings.Contains(string(resp), "101 Switching Protocols") || !strings.Contains(string(resp), "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=") {
		t.Fatalf("WS ResponseHeader = (%q, %v)", resp, err)
	}
	if _, err := ResponseHeader([]byte("INVALID\r\n\r\n")); err == nil {
		t.Fatal("expected error for invalid HTTP request line")
	}
}

func TestRelayLoopbackFeatures(t *testing.T) {
	// Start echo backend that writes a greeting chunk immediately upon receiving data.
	backendLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = backendLn.Close() }()
	backendPort := backendLn.Addr().(*net.TCPAddr).Port

	go func() {
		for {
			c, err := backendLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				buf := make([]byte, 1024)
				n, err := conn.Read(buf)
				if err != nil {
					return
				}
				_, _ = conn.Write(append([]byte("ACK:"), buf[:n]...))
				// Keep waiting briefly for half-close EOF propagation.
				_, _ = io.Copy(io.Discard, conn)
			}(c)
		}
	}()

	relayLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := RelayConfig{
		HeaderTimeout:        2 * time.Second,
		DialTimeout:          2 * time.Second,
		HalfCloseIdleTimeout: 300 * time.Millisecond,
		WriteStallTimeout:    2 * time.Second,
	}
	go func() { _ = Serve(ctx, relayLn, backendPort, cfg) }()

	// Test fragmented HTTP header + coalesced payload + response header prepended to first backend chunk.
	conn, err := net.Dial("tcp", relayLn.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = conn.Write([]byte("GET / HTTP/1.1\r\nHost: "))
	time.Sleep(15 * time.Millisecond)
	_, _ = conn.Write([]byte("example.com\r\n\r\nHELLO"))
	_ = conn.(*net.TCPConn).CloseWrite()

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	raw, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.HasPrefix(raw, []byte("HTTP/1.1 200 OK\r\n")) {
		t.Fatalf("expected HTTP 200 prefix, got %q", raw)
	}
	if !bytes.Contains(raw, []byte("ACK:HELLO")) {
		t.Fatalf("expected coalesced payload ACK:HELLO, got %q", raw)
	}

	// Test invalid request closes cleanly without forwarding.
	badConn, err := net.Dial("tcp", relayLn.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = badConn.Close() }()
	_, _ = badConn.Write([]byte("NOTHTTP\r\n\r\n"))
	_ = badConn.SetReadDeadline(time.Now().Add(time.Second))
	br := bufio.NewReader(badConn)
	out, _ := io.ReadAll(br)
	if len(out) != 0 {
		t.Fatalf("expected empty response on invalid header, got %q", out)
	}
}

func TestUDPServiceOpenRCLogNamesMatchServiceLogs(t *testing.T) {
	data, err := os.ReadFile("obfs.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	if !strings.Contains(src, `ss2022-udp.log`) || !strings.Contains(src, `ss2022-udp-error.log`) {
		t.Fatal("expected OpenRC xrayctl-ss2022-udp unit to use ss2022-udp.log / ss2022-udp-error.log")
	}
}
