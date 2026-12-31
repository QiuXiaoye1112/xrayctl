package anytls

import (
	"context"
	"crypto/tls"
	"fmt"

	"github.com/QiuXiaoye1112/xrayctl/internal/protocol/frontend"
	"github.com/QiuXiaoye1112/xrayctl/internal/state"
)

func NewManager(store *state.Store) *frontend.Manager {
	return &frontend.Manager{Store: store, ID: "anytls", Title: "AnyTLS", Check: func(in object) error {
		cert, key := certFiles(in)
		if _, err := tls.LoadX509KeyPair(cert, key); err != nil {
			return fmt.Errorf("AnyTLS 证书无效：%w", err)
		}
		return nil
	}}
}

func (s *Server) Close() error { return s.listener.Close() }

func Run(ctx context.Context, store *state.Store, tag string) error {
	return NewManager(store).Run(ctx, tag, func(in object) (frontend.Server, error) { return Listen(in) })
}
