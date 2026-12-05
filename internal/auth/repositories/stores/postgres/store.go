package postgres

import (
	"context"

	"github.com/gsoultan/panmail/internal/auth/entities"
	"github.com/gsoultan/panmail/internal/auth/repositories"
	"github.com/gsoultan/panmail/pkg/db"
)

// store is the user repository on whichever engine the connection holds. The
// work is in user_store_pg.go and its generated SQLite twin.
type store struct {
	conn db.Connection
}

func NewStore(conn db.Connection) repositories.UserRepository {
	return &store{conn: conn}
}

func (s *store) impl() (repositories.UserRepository, error) {
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, err
	}
	if st.Engine == db.EngineSQLite {
		return liteUserStore{ex: st.DB}, nil
	}
	return pgUserStore{ex: st.DB}, nil
}

func (s *store) Create(ctx context.Context, u *entities.User) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Create(ctx, u)
}

func (s *store) GetByEmail(ctx context.Context, email string) (*entities.User, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.GetByEmail(ctx, email)
}

func (s *store) GetByID(ctx context.Context, id string) (*entities.User, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.GetByID(ctx, id)
}

func (s *store) ListByTenantID(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*entities.User, string, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, "", err
	}
	return impl.ListByTenantID(ctx, tenantID, pageSize, pageToken)
}

func (s *store) UpdateRole(ctx context.Context, id string, role string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.UpdateRole(ctx, id, role)
}

// UpdatePassword replaces the stored password hash. It reports sql.ErrNoRows
// when no user has that id, so a reset that changed nothing is not reported
// as done.
func (s *store) UpdatePassword(ctx context.Context, id string, passwordHash string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.UpdatePassword(ctx, id, passwordHash)
}

func (s *store) UpdateTwoFactor(ctx context.Context, id string, enabled bool, secret string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.UpdateTwoFactor(ctx, id, enabled, secret)
}

func (s *store) Delete(ctx context.Context, id string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Delete(ctx, id)
}

func (s *store) Count(ctx context.Context) (int, error) {
	impl, err := s.impl()
	if err != nil {
		return 0, err
	}
	return impl.Count(ctx)
}
