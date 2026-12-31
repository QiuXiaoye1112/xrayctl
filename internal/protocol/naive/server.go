package naive

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/frontend"
	"github.com/sagernet/sing-vmess/vless"
	"github.com/sagernet/sing/common/logger"
	M "github.com/sagernet/sing/common/metadata"
)

type account struct {
	password string
	client   *vless.Client
}

type Server struct {
	listener net.Listener
	server   *http.Server
	website  http.Handler
	watch    func(context.Context)
	backend  string
	users    map[string]account
}

func Listen(in object) (*Server, error) {
	if err := NewProtocol().ValidateInbound(in); err != nil {
		return nil, err
	}
	config, watch, err := frontend.TLSConfig(in)
	if err != nil {
		return nil, err
	}
	target, err := websiteTarget(in)
	if err != nil {
		return nil, err
	}
	backend, _ := jsonx.Int(in, "backendPort")
	s := &Server{website: websiteHandler(target), watch: watch, backend: net.JoinHostPort("127.0.0.1", strconv.Itoa(backend)), users: make(map[string]account)}
	for _, raw := range frontend.Clients(in) {
		c := raw.(object)
		client, err := vless.NewClient(jsonx.String(c, "id"), "", logger.NOP())
		if err != nil {
			return nil, err
		}
		s.users[frontend.Label(c)] = account{jsonx.String(c, "auth"), client}
	}
	// Also serve the landing page to HTTP/1.1 clients on older h2-only configs.
	config.NextProtos = []string{"h2", "http/1.1"}
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)
	s.server = &http.Server{Protocols: protocols, Handler: s, TLSConfig: config, ReadHeaderTimeout: 15 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}
	port, _ := jsonx.Int(in, "port")
	s.listener, err = net.Listen("tcp", net.JoinHostPort(jsonx.String(in, "listen"), strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) Serve(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go s.watch(ctx)
	stop := context.AfterFunc(ctx, func() { s.server.Close() })
	defer stop()
	err := s.server.ServeTLS(s.listener, "", "")
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) authenticate(value string) *vless.Client {
	scheme, encoded, ok := strings.Cut(value, " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil
	}
	name, password, ok := strings.Cut(string(data), ":")
	user, found := s.users[name]
	if !ok || !found || subtle.ConstantTimeCompare([]byte(user.password), []byte(password)) != 1 {
		return nil
	}
	return user.client
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		s.website.ServeHTTP(w, r)
		return
	}
	if r.ProtoMajor != 2 || r.TLS == nil {
		http.NotFound(w, r)
		return
	}
	client := s.authenticate(r.Header.Get("Proxy-Authorization"))
	if client == nil {
		http.NotFound(w, r)
		return
	}
	host, port, err := net.SplitHostPort(r.Host)
	number, e := strconv.ParseUint(port, 10, 16)
	if err != nil || e != nil || number == 0 || host == "" || len(host) > 255 || strings.ContainsAny(host, " /@%") || (strings.Contains(host, ":") && net.ParseIP(host) == nil) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	padded, ok := negotiate(r.Header, w.Header())
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	raw, err := d.DialContext(r.Context(), "tcp4", s.backend)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer raw.Close()
	stop := context.AfterFunc(r.Context(), func() { raw.Close() })
	defer stop()
	conn, err := client.DialConn(raw, M.ParseSocksaddr(r.Host))
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusOK)
	if http.NewResponseController(w).Flush() != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if upload(conn, r.Body, padded) != nil {
			raw.Close()
			return
		}
		raw.(*net.TCPConn).CloseWrite()
	}()
	download(w, conn, padded)
	r.Body.Close()
	raw.Close()
	<-done
}
