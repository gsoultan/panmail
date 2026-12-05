package postgres

import (
	"context"

	"github.com/gsoultan/panmail/internal/tenant/entities"
	"github.com/gsoultan/panmail/internal/tenant/repositories"
	"github.com/gsoultan/panmail/pkg/db"
)

// store is the tenant repository on whichever engine the connection holds.
//
// The work is in store_pg.go, written against storm's PostgreSQL packages,
// and in its generated SQLite twin, store_lite.gen.go. The engine is read per
// call because first-run setup installs the database after the stores exist.
type store struct {
	conn db.Connection
}

// tenantStore is what each engine's implementation provides.
type tenantStore interface {
	repositories.TenantRepository
	repositories.DependentCounter
}

// Compile-time proof that the store answers the deletion precheck; the usecase
// discovers it by type assertion, and losing it would silently skip the check.
var _ repositories.DependentCounter = (*store)(nil)

func NewStore(conn db.Connection) repositories.TenantRepository {
	return &store{conn: conn}
}

func (s *store) impl() (tenantStore, error) {
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, err
	}
	if st.Engine == db.EngineSQLite {
		return liteStore{ex: st.DB}, nil
	}
	return pgStore{ex: st.DB}, nil
}

func (s *store) Create(ctx context.Context, t *entities.Tenant) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Create(ctx, t)
}

func (s *store) GetByID(ctx context.Context, id string) (*entities.Tenant, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.GetByID(ctx, id)
}

func (s *store) List(ctx context.Context, pageSize int, pageToken string) ([]*entities.Tenant, string, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, "", err
	}
	return impl.List(ctx, pageSize, pageToken)
}

func (s *store) Update(ctx context.Context, t *entities.Tenant) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Update(ctx, t)
}

func (s *store) Delete(ctx context.Context, id string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Delete(ctx, id)
}

func (s *store) CountDependents(ctx context.Context, id string) (repositories.Dependents, error) {
	impl, err := s.impl()
	if err != nil {
		return repositories.Dependents{}, err
	}
	return impl.CountDependents(ctx, id)
}
