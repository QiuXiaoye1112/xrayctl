package tsubasa

import (
	"context"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/frontend"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
	wire "github.com/QiuXiaoye1112/xrayctl/third_party/tsubasa"
	"github.com/sagernet/sing-vmess/vless"
	"github.com/sagernet/sing/common/bufio"
	"github.com/sagernet/sing/common/logger"
	M "github.com/sagernet/sing/common/metadata"
)

func NewManager(store *state.Store) *frontend.Manager {
	return &frontend.Manager{Store: store, ID: "tsubasa", Title: "Tsubasa", Check: NewProtocol().ValidateInbound}
}

func Run(ctx context.Context, store *state.Store, tag string) error {
	return NewManager(store).Run(ctx, tag, func(in object) (frontend.Server, error) { return listen(ctx, in) })
}

type server struct {
	socket net.PacketConn
	wire   *wire.Server
	once   sync.Once
}

func listen(ctx context.Context, in object) (*server, error) {
	if err := NewProtocol().ValidateInbound(in); err != nil {
		return nil, err
	}
	port, _ := jsonx.Int(in, "port")
	backend, _ := jsonx.Int(in, "backendPort")
	r := relay{ctx: ctx, backend: net.JoinHostPort("127.0.0.1", strconv.Itoa(backend)), clients: make(map[string]*vless.Client), dnsSlots: make(chan struct{}, 128)}
	// The server assigns the identity after password verification. Neither
	// display names nor client-supplied destinations select the VLESS user.
	users := make(map[string]string)
	for _, raw := range frontend.Clients(in) {
		c := raw.(object)
		id := jsonx.String(c, "id")
		client, err := vless.NewClient(id, "", logger.NOP())
		if err != nil {
			return nil, err
		}
		users[id] = jsonx.String(c, "auth")
		r.clients[id] = client
	}
	w, err := wire.NewServer(wire.Config{Users: users, FEC: true, OnIPv4: r.handleDNS}, r.handle)
	if err != nil {
		return nil, err
	}
	socket, err := net.ListenPacket("udp", net.JoinHostPort(jsonx.String(in, "listen"), strconv.Itoa(port)))
	if err != nil {
		w.Shutdown()
		return nil, err
	}
	return &server{wire: w, socket: socket}, nil
}

func (s *server) Close() error {
	var err error
	s.once.Do(func() { s.wire.Shutdown(); err = s.socket.Close() })
	return err
}

func (s *server) Serve(ctx context.Context) error {
	stop := context.AfterFunc(ctx, func() { s.Close() })
	defer stop()
	err := s.wire.Serve(s.socket)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

type relay struct {
	ctx      context.Context
	backend  string
	clients  map[string]*vless.Client
	dnsSlots chan struct{}
}

func (r relay) handle(network, address string, c *wire.Conn) {
	defer c.Close()
	client := r.clients[c.User()]
	dst := M.ParseSocksaddr(address)
	if client == nil || !dst.IsValid() || dst.Port == 0 {
		return
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	raw, err := d.DialContext(r.ctx, "tcp4", r.backend)
	if err != nil {
		return
	}
	defer raw.Close()
	stop := context.AfterFunc(r.ctx, func() { raw.Close() })
	defer stop()
	switch network {
	case "tcp":
		conn, err := client.DialConn(raw, dst)
		if err == nil {
			_ = bufio.CopyConn(r.ctx, c, conn)
		}
	case "udp":
		packets, err := client.DialEarlyXUDPPacketConn(raw, dst)
		if err == nil {
			relayPackets(c, packets, dst)
		}
	}
}

// Each UDP OPEN has exactly one target. Preserve datagram boundaries in
// both directions and release the other reader when either side closes.
func relayPackets(c *wire.Conn, pc net.PacketConn, dst M.Socksaddr) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer pc.Close()
		for {
			b, err := c.ReadDatagram()
			if err != nil {
				return
			}
			if _, err = pc.WriteTo(b, dst); err != nil {
				return
			}
		}
	}()
	buf := make([]byte, 65535)
	for {
		n, _, err := pc.ReadFrom(buf)
		if err != nil {
			break
		}
		if _, err = c.Write(buf[:n]); err != nil {
			break
		}
	}
	c.Close()
	pc.Close()
	<-done
}
