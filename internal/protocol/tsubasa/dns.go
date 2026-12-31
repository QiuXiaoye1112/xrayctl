package tsubasa

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"time"

	M "github.com/sagernet/sing/common/metadata"
)

// Yamabiko Android's rules engine sends a complete IPv4 UDP packet in
// DATA, without opening a stream. Only accept unfragmented DNS questions.
func dnsTarget(p []byte) (netip.Addr, bool) {
	be := binary.BigEndian
	if len(p) < 40 || len(p) > 65535 || p[0] != 0x45 || p[9] != 17 ||
		int(be.Uint16(p[2:])) != len(p) || be.Uint16(p[6:]) & ^uint16(0x4000) != 0 ||
		be.Uint16(p[20:]) == 0 || be.Uint16(p[22:]) != 53 || int(be.Uint16(p[24:])) != len(p)-20 ||
		p[30]&0xf8 != 0 || be.Uint16(p[32:]) != 1 {
		return netip.Addr{}, false
	}
	ip := netip.AddrFrom4([4]byte(p[16:20]))
	return ip, ip.IsGlobalUnicast() && !ip.IsPrivate()
}

// Called under the transport session lock. Bound outstanding lookups and
// copy the packet before the receive buffer is recycled.
func (r relay) handleDNS(user string, p []byte, reply func([]byte) bool) {
	dst, ok := dnsTarget(p)
	client := r.clients[user]
	if !ok || client == nil {
		return
	}
	select {
	case r.dnsSlots <- struct{}{}:
	default:
		return
	}
	query := bytes.Clone(p)
	go func() {
		defer func() { <-r.dnsSlots }()
		ctx, cancel := context.WithTimeout(r.ctx, 4*time.Second)
		defer cancel()
		var d net.Dialer
		raw, err := d.DialContext(ctx, "tcp4", r.backend)
		if err != nil {
			return
		}
		defer raw.Close()
		stop := context.AfterFunc(ctx, func() { raw.Close() })
		defer stop()
		target := M.SocksaddrFrom(dst, 53)
		pc, err := client.DialEarlyXUDPPacketConn(raw, target)
		if err != nil {
			return
		}
		if _, err = pc.WriteTo(query[28:], target); err != nil {
			return
		}
		buf := make([]byte, 65535)
		n, _, err := pc.ReadFrom(buf)
		if err != nil || n < 12 || n > 65507 || buf[2]&0x80 == 0 || !bytes.Equal(buf[:2], query[28:30]) {
			return
		}
		reply(dnsReply(query, buf[:n]))
	}()
}

func dnsReply(query, answer []byte) []byte {
	p := make([]byte, 28+len(answer))
	be := binary.BigEndian
	p[0], p[8], p[9] = 0x45, 64, 17
	be.PutUint16(p[2:], uint16(len(p)))
	copy(p[4:6], query[4:6])
	copy(p[12:16], query[16:20])
	copy(p[16:20], query[12:16])
	copy(p[20:22], query[22:24])
	copy(p[22:24], query[20:22])
	be.PutUint16(p[24:], uint16(len(p)-20))
	copy(p[28:], answer)
	be.PutUint16(p[10:], checksum(p[:20], 0))
	udp := checksum(p[12:], uint32(len(p)-20)+17)
	if udp == 0 {
		udp = 0xffff
	}
	be.PutUint16(p[26:], udp)
	return p
}

func checksum(b []byte, sum uint32) uint16 {
	for len(b) >= 2 {
		sum += uint32(binary.BigEndian.Uint16(b))
		b = b[2:]
	}
	if len(b) > 0 {
		sum += uint32(b[0]) << 8
	}
	for sum > 65535 {
		sum = (sum & 65535) + (sum >> 16)
	}
	return ^uint16(sum)
}
