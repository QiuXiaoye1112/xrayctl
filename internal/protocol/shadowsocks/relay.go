package shadowsocks

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	headerLimit          = 8192
	chunkSize            = 65536
	headerReadTimeout    = 10 * time.Second
	backendDialTimeout   = 5 * time.Second
	halfCloseIdleTimeout = 60 * time.Second
	writeStallTimeout    = 60 * time.Second
	wsGUID               = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
)

var (
	headerEnd     = []byte("\r\n\r\n")
	reHTTPReqLine = regexp.MustCompile(`^[!#$%&'*+\-.^_\x60|~0-9A-Za-z]+ /[!-~]* HTTP/1\.[01]$`)
	reHTTPHeader  = regexp.MustCompile(`^[!#$%&'*+\-.^_\x60|~0-9A-Za-z]+:[\t\x20-\x7e\x80-\xff]*$`)
)

// RelayConfig tunes relay timeouts (exposed for fast unit tests).
type RelayConfig struct {
	HeaderTimeout        time.Duration
	DialTimeout          time.Duration
	HalfCloseIdleTimeout time.Duration
	WriteStallTimeout    time.Duration
}

func (c RelayConfig) withDefaults() RelayConfig {
	if c.HeaderTimeout <= 0 {
		c.HeaderTimeout = headerReadTimeout
	}
	if c.DialTimeout <= 0 {
		c.DialTimeout = backendDialTimeout
	}
	if c.HalfCloseIdleTimeout <= 0 {
		c.HalfCloseIdleTimeout = halfCloseIdleTimeout
	}
	if c.WriteStallTimeout <= 0 {
		c.WriteStallTimeout = writeStallTimeout
	}
	return c
}

// ResponseHeader parses an obfuscated HTTP request header (without trailing CRLFCRLF
// or with trailing CRLFCRLF) and builds the matching HTTP 200 or WebSocket 101 reply.
func ResponseHeader(request []byte) ([]byte, error) {
	trimmed := bytes.TrimSuffix(request, headerEnd)
	lines := strings.Split(string(trimmed), "\r\n")
	if len(lines) == 0 || !reHTTPReqLine.MatchString(lines[0]) {
		return nil, errors.New("invalid HTTP request line")
	}
	var isWS bool
	var wsKey string
	for _, field := range lines[1:] {
		if !reHTTPHeader.MatchString(field) {
			return nil, errors.New("invalid HTTP header field")
		}
		idx := strings.IndexByte(field, ':')
		name := strings.ToLower(field[:idx])
		val := field[idx+1:]
		switch name {
		case "upgrade":
			for _, tok := range strings.Split(val, ",") {
				if strings.ToLower(strings.TrimSpace(tok)) == "websocket" {
					isWS = true
				}
			}
		case "sec-websocket-key":
			wsKey = strings.TrimSpace(val)
		}
	}
	if !isWS {
		return []byte("HTTP/1.1 200 OK\r\nContent-Type: application/octet-stream\r\n\r\n"), nil
	}
	var b strings.Builder
	b.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n")
	if wsKey != "" {
		sum := sha1.Sum([]byte(wsKey + wsGUID))
		b.WriteString("Sec-WebSocket-Accept: ")
		b.WriteString(base64.StdEncoding.EncodeToString(sum[:]))
		b.WriteString("\r\n")
	}
	b.WriteString("\r\n")
	return []byte(b.String()), nil
}

func readHTTPHeader(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for len(buf) <= headerLimit {
		chunk, err := r.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > headerLimit {
			return nil, errors.New("HTTP header exceeds limit")
		}
		if bytes.HasSuffix(buf, headerEnd) {
			return buf, nil
		}
		if err != nil {
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			return nil, err
		}
	}
	return nil, errors.New("HTTP header exceeds limit")
}

func closeWrite(conn net.Conn) {
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

func copyStream(src io.Reader, dst net.Conn, prefix []byte, writeTimeout time.Duration, onProgress func()) error {
	buf := make([]byte, chunkSize)
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			var payload []byte
			if len(prefix) > 0 {
				// Mihomo expects the HTTP response header in its first read,
				// sent together with the first encrypted bytes from the backend.
				payload = make([]byte, len(prefix)+n)
				copy(payload, prefix)
				copy(payload[len(prefix):], buf[:n])
				prefix = nil
			} else {
				payload = buf[:n]
			}
			if err := dst.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
				return err
			}
			if _, werr := dst.Write(payload); werr != nil {
				return werr
			}
			if onProgress != nil {
				onProgress()
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				closeWrite(dst)
				return nil
			}
			return rerr
		}
	}
}

// HandleClient handles one obfuscated client connection and relays it to 127.0.0.1:backendPort.
func HandleClient(client net.Conn, backendPort int, cfg RelayConfig) {
	cfg = cfg.withDefaults()
	defer func() { _ = client.Close() }()

	_ = client.SetReadDeadline(time.Now().Add(cfg.HeaderTimeout))
	br := bufio.NewReaderSize(client, headerLimit)
	req, err := readHTTPHeader(br)
	if err != nil {
		return
	}
	resp, err := ResponseHeader(req)
	if err != nil {
		return
	}
	_ = client.SetReadDeadline(time.Time{})

	dialer := net.Dialer{Timeout: cfg.DialTimeout}
	backend, err := dialer.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(backendPort)))
	if err != nil {
		return
	}
	defer func() { _ = backend.Close() }()

	var mu sync.Mutex
	halfClosed := false
	lastProgress := time.Now()
	progressCh := make(chan struct{}, 1)
	recordProgress := func() {
		mu.Lock()
		if halfClosed {
			lastProgress = time.Now()
			select {
			case progressCh <- struct{}{}:
			default:
			}
		}
		mu.Unlock()
	}

	done := make(chan error, 2)
	// bufio.Reader retains any coalesced payload bytes already read past \r\n\r\n.
	go func() {
		done <- copyStream(br, backend, nil, cfg.WriteStallTimeout, recordProgress)
	}()
	go func() {
		done <- copyStream(backend, client, resp, cfg.WriteStallTimeout, recordProgress)
	}()

	<-done
	mu.Lock()
	halfClosed = true
	lastProgress = time.Now()
	mu.Unlock()

	for {
		mu.Lock()
		remaining := cfg.HalfCloseIdleTimeout - time.Since(lastProgress)
		mu.Unlock()
		if remaining <= 0 {
			return
		}
		timer := time.NewTimer(remaining)
		select {
		case <-done:
			timer.Stop()
			return
		case <-progressCh:
			timer.Stop()
		case <-timer.C:
			return
		}
	}
}

// ListenAndServe starts the native Go HTTP obfuscation TCP relay.
// When listen is empty, it binds dual-stack "::" with IPV6_V6ONLY=0.
// When listen is an explicit IPv6 address, IPV6_V6ONLY=1 is enforced.
func ListenAndServe(ctx context.Context, listen string, port, backendPort int, cfg RelayConfig) error {
	if port < 1 || port > 65535 || backendPort < 1 || backendPort > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	bindStr := listen
	v6Only := listen != ""
	if bindStr == "" {
		bindStr = "::"
		v6Only = false
	}
	addr, err := netip.ParseAddr(bindStr)
	if err != nil {
		return fmt.Errorf("invalid listen IP %q: %w", listen, err)
	}
	network := "tcp4"
	if addr.Is6() {
		network = "tcp6"
	}
	lc := net.ListenConfig{
		Control: func(_, _ string, rc syscall.RawConn) error {
			var ctlErr error
			err := rc.Control(func(fd uintptr) {
				_ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
				if addr.Is6() {
					flag := 0
					if v6Only {
						flag = 1
					}
					ctlErr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IPV6, syscall.IPV6_V6ONLY, flag)
				}
			})
			if err != nil {
				return err
			}
			return ctlErr
		},
	}
	ln, err := lc.Listen(ctx, network, net.JoinHostPort(addr.String(), strconv.Itoa(port)))
	if err != nil {
		return err
	}
	return Serve(ctx, ln, backendPort, cfg)
}

// Serve accepts connections on ln until ctx is cancelled.
func Serve(ctx context.Context, ln net.Listener, backendPort int, cfg RelayConfig) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go HandleClient(conn, backendPort, cfg)
	}
}
