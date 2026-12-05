package postgres

import (
	"context"
	"errors"

	"github.com/gsoultan/panmail/internal/system_settings/entities"
	"github.com/gsoultan/panmail/internal/system_settings/repositories"
	"github.com/gsoultan/panmail/pkg/db"
)

// store is the settings repository on whichever engine the connection holds.
// The work is in store_pg.go and its generated SQLite twin, store_lite.gen.go.
type store struct {
	conn db.Connection
}

func NewStore(conn db.Connection) repositories.SettingsRepository {
	return &store{conn: conn}
}

func (s *store) impl() (repositories.SettingsRepository, error) {
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, err
	}
	if st.Engine == db.EngineSQLite {
		return liteStore{ex: st.DB}, nil
	}
	return pgStore{ex: st.DB}, nil
}

func (s *store) Get(ctx context.Context) (*entities.Settings, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.Get(ctx)
}

func (s *store) Save(ctx context.Context, in *entities.Settings) error {
	if in == nil {
		return errors.New("settings are required")
	}
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Save(ctx, in)
}

func (s *store) Seed(ctx context.Context, in *entities.Settings) (bool, error) {
	if in == nil {
		return false, errors.New("settings are required")
	}
	impl, err := s.impl()
	if err != nil {
		return false, err
	}
	return impl.Seed(ctx, in)
}
