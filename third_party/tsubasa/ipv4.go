package tsubasa

import "context"

func (s *session) replyIPv4(packet []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sendIPv4(packet)
}

func (s *session) sendIPv4(packet []byte) bool {
	if s.closed != nil || s.ending || s.wire.caps&capDatagramPacket == 0 || len(packet) < 20 || len(packet) > 65535 || packet[0]>>4 != 4 {
		return false
	}
	sent, _ := s.sendNative(nil, packet)
	return sent
}

// SendIPv4 sends one TUN packet instead of a stream DATAGRAM.
func (c *Client) SendIPv4(ctx context.Context, packet []byte) error {
	m, err := c.lockMux(ctx)
	if err != nil {
		return err
	}
	defer m.mu.Unlock()
	if !m.session.sendIPv4(packet) {
		return ErrNoDatagrams
	}
	return nil
}
