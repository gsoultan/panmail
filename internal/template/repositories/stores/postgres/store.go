package postgres

import (
	"context"

	"github.com/gsoultan/panmail/internal/template/repositories/entities"
	"github.com/gsoultan/panmail/internal/template/repositories/stores"
	"github.com/gsoultan/panmail/pkg/db"
)

// store is the template repository on whichever engine the connection holds.
// The work is in store_pg.go and its generated SQLite twin, store_lite.gen.go.
type store struct {
	conn db.Connection
}

func NewStore(conn db.Connection) stores.TemplateRepository {
	return &store{conn: conn}
}

func (s *store) impl() (stores.TemplateRepository, error) {
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, err
	}
	if st.Engine == db.EngineSQLite {
		return liteStore{ex: st.DB}, nil
	}
	return pgStore{ex: st.DB}, nil
}

func (s *store) Create(ctx context.Context, t *entities.Template) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Create(ctx, t)
}

func (s *store) GetByID(ctx context.Context, tenantID, id string) (*entities.Template, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.GetByID(ctx, tenantID, id)
}

func (s *store) List(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*entities.Template, string, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, "", err
	}
	return impl.List(ctx, tenantID, pageSize, pageToken)
}

func (s *store) Update(ctx context.Context, t *entities.Template) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Update(ctx, t)
}

func (s *store) Delete(ctx context.Context, tenantID, id string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Delete(ctx, tenantID, id)
}
