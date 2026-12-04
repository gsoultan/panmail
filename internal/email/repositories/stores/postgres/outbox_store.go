package postgres

import (
	"context"
	_ "embed"
	"errors"
	"time"

	"github.com/gsoultan/panmail/internal/email/repositories/entities"
	"github.com/gsoultan/panmail/internal/email/repositories/stores"
	"github.com/gsoultan/panmail/pkg/db"
)

// pruneHeldOutboxSQL removes held messages no review can release any more.
// It is SQL of its own because the NOT EXISTS against filtered_messages
// follows a column that is not a foreign key, which storm's builder does not
// join on. The statement is the same on both engines. See the file for why
// the NOT EXISTS is there.
//
//go:embed sql/prune_held_outbox.sql
var pruneHeldOutboxSQL string

var errOutboxNotConnected = errors.New("database not connected")

// outboxStore is the outbound queue on whichever engine the connection holds.
// The work is in outbox_store_pg.go and its generated SQLite twin; the claim,
// which needs SQL storm's builder does not express, is in
// claim_pending_outbox.sql and claim_pending_outbox_pg.sql.
type outboxStore struct {
	conn db.Connection
}

func NewOutboxStore(conn db.Connection) stores.OutboxRepository {
	return &outboxStore{conn: conn}
}

func (s *outboxStore) impl() (stores.OutboxRepository, error) {
	if s.conn == nil {
		return nil, errOutboxNotConnected
	}
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, errOutboxNotConnected
	}
	if st.Engine == db.EngineSQLite {
		return liteOutboxStore{db: st.DB}, nil
	}
	return pgOutboxStore{db: st.DB}, nil
}

func (s *outboxStore) Create(ctx context.Context, email *entities.OutboxEmail) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Create(ctx, email)
}

// CreateWithIdempotencyKey writes the key first and the message second, in one
// transaction. The key first, because it is the write that can lose: a
// conflict there rolls back before anything is queued.
func (s *outboxStore) CreateWithIdempotencyKey(ctx context.Context, email *entities.OutboxEmail, key *entities.IdempotencyKey, liveSince time.Time) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.CreateWithIdempotencyKey(ctx, email, key, liveSince)
}

func (s *outboxStore) GetIdempotencyKey(ctx context.Context, tenantID, key string, liveSince time.Time) (*entities.IdempotencyKey, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.GetIdempotencyKey(ctx, tenantID, key, liveSince)
}

func (s *outboxStore) PruneIdempotencyKeys(ctx context.Context, olderThan time.Time) (int64, error) {
	impl, err := s.impl()
	if err != nil {
		return 0, err
	}
	return impl.PruneIdempotencyKeys(ctx, olderThan)
}

func (s *outboxStore) GetByID(ctx context.Context, id string) (*entities.OutboxEmail, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.GetByID(ctx, id)
}

// ClaimPending marks a batch of due messages as this worker's, then reads back
// exactly the rows it won.
//
// The claim is a single UPDATE, so concurrent workers cannot both take a row:
// whichever UPDATE commits first moves those rows to SENDING, and the other's
// predicate no longer matches them. Rows whose lease has lapsed are eligible
// again, which is how work is recovered from a worker that died mid-send.
func (s *outboxStore) ClaimPending(ctx context.Context, limit int, leaseFor time.Duration) ([]*entities.OutboxEmail, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.ClaimPending(ctx, limit, leaseFor)
}

// RenewClaim extends the lease on a claimed message, if the claim is still
// this token's.
func (s *outboxStore) RenewClaim(ctx context.Context, id, claimToken string, until time.Time) (bool, error) {
	impl, err := s.impl()
	if err != nil {
		return false, err
	}
	return impl.RenewClaim(ctx, id, claimToken, until)
}

func (s *outboxStore) Update(ctx context.Context, email *entities.OutboxEmail) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Update(ctx, email)
}

func (s *outboxStore) Delete(ctx context.Context, id string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Delete(ctx, id)
}

func (s *outboxStore) CountPending(ctx context.Context, tenantID string) (int64, error) {
	impl, err := s.impl()
	if err != nil {
		return 0, err
	}
	return impl.CountPending(ctx, tenantID)
}

func (s *outboxStore) PruneTerminal(ctx context.Context, olderThan time.Time) (int64, error) {
	impl, err := s.impl()
	if err != nil {
		return 0, err
	}
	return impl.PruneTerminal(ctx, olderThan)
}

func (s *outboxStore) PruneHeld(ctx context.Context, olderThan time.Time) (int64, error) {
	impl, err := s.impl()
	if err != nil {
		return 0, err
	}
	return impl.PruneHeld(ctx, olderThan)
}

// Stats reports the depth of the queue and when its oldest undelivered
// message was created. The age is the signal that matters: a pending count
// of five hundred is a busy minute or a dead worker, and the oldest one being
// forty minutes old can only mean one thing. An empty queue has no oldest
// row, so the time is zero.
func (s *outboxStore) Stats(ctx context.Context) (int64, time.Time, error) {
	impl, err := s.impl()
	if err != nil {
		return 0, time.Time{}, err
	}
	return impl.Stats(ctx)
}
