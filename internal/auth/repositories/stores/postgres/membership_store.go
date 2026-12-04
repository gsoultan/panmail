package postgres

import (
	"context"

	"github.com/gsoultan/panmail/internal/auth/entities"
	"github.com/gsoultan/panmail/internal/auth/repositories"
	"github.com/gsoultan/panmail/pkg/db"
)

// membershipStore is the membership repository on whichever engine the
// connection holds. The work is in membership_store_pg.go and its generated
// SQLite twin.
type membershipStore struct {
	conn db.Connection
}

func NewMembershipStore(conn db.Connection) repositories.MembershipRepository {
	return &membershipStore{conn: conn}
}

func (s *membershipStore) impl() (repositories.MembershipRepository, error) {
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, err
	}
	if st.Engine == db.EngineSQLite {
		return liteMembershipStore{ex: st.DB}, nil
	}
	return pgMembershipStore{ex: st.DB}, nil
}

func (s *membershipStore) Assign(ctx context.Context, m *entities.UserTenant) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Assign(ctx, m)
}

func (s *membershipStore) Remove(ctx context.Context, userID, tenantID string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Remove(ctx, userID, tenantID)
}

func (s *membershipStore) Get(ctx context.Context, userID, tenantID string) (*entities.UserTenant, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.Get(ctx, userID, tenantID)
}

func (s *membershipStore) ListByUser(ctx context.Context, userID string) ([]*entities.UserTenant, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.ListByUser(ctx, userID)
}

func (s *membershipStore) UpdateRole(ctx context.Context, userID, tenantID, role string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.UpdateRole(ctx, userID, tenantID, role)
}

func (s *membershipStore) RemoveAllForUser(ctx context.Context, userID string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.RemoveAllForUser(ctx, userID)
}
