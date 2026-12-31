package anytls

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/frontend"
	wire "github.com/sagernet/sing-anytls"
	"github.com/sagernet/sing-vmess/vless"
	"github.com/sagernet/sing/common/auth"
	"github.com/sagernet/sing/common/bufio"
	"github.com/sagernet/sing/common/logger"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/common/uot"
)

// The password authenticates a session. Only its bound VLESS UUID ever
// reaches Xray, including for every multiplexed stream and UDP association.
type relay struct{ backend string }

// Apply a deadline through authentication, then let the library manage
// deadlines on individual multiplexed streams.
type sessionConn struct {
	net.Conn
	ready sync.Once
}
type sessionKey struct{}

func (r relay) NewConnectionEx(ctx context.Context, stream net.Conn, src, dst M.Socksaddr, closeFn N.CloseHandlerFunc) {
	defer stream.Close()
	if closeFn != nil {
		defer closeFn(nil)
	}
	if conn, ok := ctx.Value(sessionKey{}).(*sessionConn); ok {
		conn.ready.Do(func() { _ = conn.SetDeadline(time.Time{}) })
	}
	client, ok := auth.UserFromContext[*vless.Client](ctx)
	if !ok {
		return
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	raw, err := d.DialContext(ctx, "tcp4", r.backend)
	if err != nil {
		_ = N.ReportHandshakeFailure(stream, errors.New("backend unavailable"))
		return
	}
	defer raw.Close()
	if dst.Fqdn == uot.MagicAddress || dst.Fqdn == uot.LegacyMagicAddress {
		if N.ReportHandshakeSuccess(stream) != nil {
			return
		}
		req := new(uot.Request)
		if dst.Fqdn == uot.MagicAddress {
			_ = stream.SetReadDeadline(time.Now().Add(15 * time.Second))
			req, err = uot.ReadRequest(stream)
			if err != nil {
				return
			}
			_ = stream.SetReadDeadline(time.Time{})
		}
		packets, err := client.DialEarlyXUDPPacketConn(raw, req.Destination)
		if err != nil {
			return
		}
		_ = bufio.CopyPacketConn(ctx, uot.NewConn(stream, *req), packets)
		return
	}
	conn, err := client.DialConn(raw, dst)
	if err != nil {
		_ = N.ReportHandshakeFailure(stream, err)
		return
	}
	if N.ReportHandshakeSuccess(stream) != nil {
		return
	}
	_ = bufio.CopyConn(ctx, stream, conn)
}

type Server struct {
	listener  net.Listener
	wire      *wire.MultiService[*vless.Client]
	config    *tls.Config
	cert, key string
	pair      atomic.Pointer[tls.Certificate]
}

func Listen(in object) (*Server, error) {
	if err := NewProtocol().ValidateInbound(in); err != nil {
		return nil, err
	}
	port, _ := jsonx.Int(in, "port")
	backend, _ := jsonx.Int(in, "backendPort")
	bridge := relay{net.JoinHostPort("127.0.0.1", strconv.Itoa(backend))}
	service, err := wire.NewMultiService[*vless.Client](wire.ServiceOptions{Handler: bridge})
	if err != nil {
		return nil, err
	}
	var users []*vless.Client
	var passwords []string
	for _, raw := range frontend.Clients(in) {
		c := raw.(object)
		user, err := vless.NewClient(jsonx.String(c, "id"), "", logger.NOP())
		if err != nil {
			return nil, err
		}
		users = append(users, user)
		passwords = append(passwords, jsonx.String(c, "auth"))
	}
	if err := service.UpdateUsers(users, passwords); err != nil {
		return nil, err
	}
	s := &Server{wire: service}
	s.cert, s.key = certFiles(in)
	if err := s.reload(); err != nil {
		return nil, err
	}
	s.config = &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: jsonx.StringSlice(jsonx.MapAt(in, "streamSettings", "tlsSettings"), "alpn"),
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return s.pair.Load(), nil }}
	s.listener, err = net.Listen("tcp", net.JoinHostPort(jsonx.String(in, "listen"), strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) reload() error {
	pair, err := tls.LoadX509KeyPair(s.cert, s.key)
	if err != nil {
		return err
	}
	s.pair.Store(&pair)
	return nil
}

func (s *Server) Serve(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	defer s.listener.Close()
	stop := context.AfterFunc(ctx, func() { s.listener.Close() })
	defer stop()
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.reload(); err != nil {
					log.Printf("AnyTLS 证书重载失败，保留上次可用证书：%v", err)
				}
			}
		}
	}()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer conn.Close()
			stop := context.AfterFunc(ctx, func() { conn.Close() })
			defer stop()
			secure := tls.Server(conn, s.config)
			_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
			if secure.HandshakeContext(ctx) != nil {
				return
			}
			session := &sessionConn{Conn: secure}
			_ = s.wire.NewConnection(context.WithValue(ctx, sessionKey{}, session), secure, M.SocksaddrFromNet(conn.RemoteAddr()), nil)
		}()
	}
}
