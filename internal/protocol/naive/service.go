package naive

import (
	"context"

	"github.com/nulleaf/xrayctl/internal/protocol/frontend"
	"github.com/nulleaf/xrayctl/internal/state"
)

func NewManager(store *state.Store) *frontend.Manager {
	return frontend.NewTLSManager(store, "naive", "NaiveProxy")
}

func (s *Server) Close() error { return s.listener.Close() }

func Run(ctx context.Context, store *state.Store, tag string) error {
	return NewManager(store).Run(ctx, tag, func(in object) (frontend.Server, error) { return Listen(in) })
}
