package postgres

import (
	"context"

	"github.com/gsoultan/panmail/internal/suppression/repositories/entities"
	"github.com/gsoultan/panmail/internal/suppression/repositories/stores"
	"github.com/gsoultan/panmail/pkg/db"
)

// maxEmailsPerLookup bounds one round trip. Recipient lists are caller-supplied
// and nothing upstream caps their length, so an unbounded lookup would let a
// single message build a statement as large as it liked. Chunking keeps the
// win intact: a thousand recipients cost two round trips rather than a
// thousand.
const maxEmailsPerLookup = 500

// maxRowsPerInsert bounds one batch of the bulk insert, so a large import is
// written, and counted, a chunk at a time.
const maxRowsPerInsert = 500

// store is the suppression repository on whichever engine the connection
// holds. The work is in store_pg.go and its generated SQLite twin,
// store_lite.gen.go.
type store struct {
	conn db.Connection
}

func NewStore(conn db.Connection) stores.SuppressionRepository {
	return &store{conn: conn}
}

func (s *store) impl() (stores.SuppressionRepository, error) {
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, err
	}
	if st.Engine == db.EngineSQLite {
		return liteStore{ex: st.DB}, nil
	}
	return pgStore{ex: st.DB}, nil
}

func (s *store) Create(ctx context.Context, sup *entities.Suppression) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Create(ctx, sup)
}

// CreateMany writes a batch of suppressions and reports how many rows were
// new.
//
// Conflicts are skipped rather than failing the batch: an imported list
// overlapping what is already stored is the normal case, not an error, and one
// address already present must not abandon the thousand behind it.
func (s *store) CreateMany(ctx context.Context, sups []*entities.Suppression) (int, error) {
	if len(sups) == 0 {
		return 0, nil
	}
	impl, err := s.impl()
	if err != nil {
		return 0, err
	}
	return impl.CreateMany(ctx, sups)
}

func (s *store) Delete(ctx context.Context, tenantID, email string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Delete(ctx, tenantID, email)
}

func (s *store) GetByEmail(ctx context.Context, tenantID, email string) (*entities.Suppression, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.GetByEmail(ctx, tenantID, email)
}

func (s *store) List(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*entities.Suppression, string, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, "", err
	}
	return impl.List(ctx, tenantID, pageSize, pageToken)
}

// GetByEmails looks up many addresses in one round trip.
//
// It exists because admission checks every recipient of a message, and doing
// that one query at a time made a hundred-recipient send cost a hundred
// sequential round trips to a database that is usually on another host. The
// check itself is unchanged: every address is still looked up, still scoped to
// the tenant, and an address missing from the result is not suppressed.
//
// The returned map is keyed by the normalised address the caller passed, so a
// caller can look up what it asked for rather than what the database stored.
func (s *store) GetByEmails(ctx context.Context, tenantID string, emails []string) (map[string]*entities.Suppression, error) {
	if len(emails) == 0 {
		return make(map[string]*entities.Suppression), nil
	}
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.GetByEmails(ctx, tenantID, emails)
}
