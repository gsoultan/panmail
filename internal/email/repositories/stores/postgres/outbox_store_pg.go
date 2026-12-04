package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/gsoultan/panmail/internal/email/repositories/entities"
	"github.com/gsoultan/panmail/internal/email/repositories/stores"
	"github.com/gsoultan/panmail/internal/storage/ids"
	"github.com/gsoultan/panmail/internal/storage/pg/outbox"
	"github.com/gsoultan/panmail/internal/storage/pg/sendidempotencykey"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgOutboxStore is the outbound queue on PostgreSQL.
// outbox_store_lite.gen.go is its SQLite twin; edit this file and run
// `make storm`.
type pgOutboxStore struct {
	db runtime.DB
}

// pgOutstandingStatuses are the statuses of a message not yet resolved.
var pgOutstandingStatuses = []string{
	string(entities.OutboxStatusPending),
	string(entities.OutboxStatusDeferred),
	string(entities.OutboxStatusSending),
}

func (s pgOutboxStore) Create(ctx context.Context, email *entities.OutboxEmail) error {
	ins, err := pgOutboxInsert(email)
	if err != nil {
		return err
	}
	_, err = ins.Insert(ctx, s.db)
	return err
}

// CreateWithIdempotencyKey writes the key first and the message second, in one
// transaction. The key first, because it is the write that can lose: a
// conflict there rolls back before anything is queued.
//
// Times are stored and compared in UTC, so every row orders by the instant
// rather than by a wall clock.
func (s pgOutboxStore) CreateWithIdempotencyKey(ctx context.Context, email *entities.OutboxEmail, key *entities.IdempotencyKey, liveSince time.Time) error {
	tid, err := ids.Parse(key.TenantID)
	if err != nil {
		return err
	}
	mid, err := ids.Parse(key.MessageID)
	if err != nil {
		return err
	}
	queued, err := pgOutboxInsert(email)
	if err != nil {
		return err
	}

	return runtime.InTx(ctx, s.db, func(ex runtime.Executor) error {
		// Clears an expired use of the key ahead of reusing it. Only an
		// expired one: a live row is exactly what the insert that follows
		// must conflict with.
		if _, err := sendidempotencykey.New().
			TenantIDEq(tid).
			IdempotencyKeyEq(key.Key).
			CreatedAtLt(liveSince.UTC()).
			DeleteAll(ctx, ex); err != nil {
			return err
		}

		// DO NOTHING rather than an error, so a lost race reads the same on
		// both engines. On PostgreSQL the insert waits for a concurrent
		// transaction holding the same key to finish, so by the time this
		// returns the winner's row is committed and readable.
		ins := sendidempotencykey.Create()
		ins.SetTenantID(tid)
		ins.SetIdempotencyKey(key.Key)
		ins.SetRequestHash(key.RequestHash)
		ins.SetMessageID(mid)
		ins.SetCreatedAt(key.CreatedAt.UTC())
		if _, err := ins.OnConflictTenantIDIdempotencyKey().DoNothing().Insert(ctx, ex); err != nil {
			if errors.Is(err, runtime.ErrConflict) {
				return stores.ErrIdempotencyKeyTaken
			}
			return err
		}

		_, err := queued.Insert(ctx, ex)
		return err
	})
}

// GetIdempotencyKey returns the key a tenant's earlier send was accepted
// under, if it is still live. An expired row may linger until the prune
// reaches it, and is not an answer.
func (s pgOutboxStore) GetIdempotencyKey(ctx context.Context, tenantID, key string, liveSince time.Time) (*entities.IdempotencyKey, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	r, ok, err := sendidempotencykey.New().
		TenantIDEq(tid).
		IdempotencyKeyEq(key).
		CreatedAtGte(liveSince.UTC()).
		One(ctx, s.db)
	if err != nil || !ok {
		return nil, err
	}
	return &entities.IdempotencyKey{
		TenantID:    ids.String(r.TenantID),
		Key:         r.IdempotencyKey,
		RequestHash: r.RequestHash,
		MessageID:   ids.String(r.MessageID),
		CreatedAt:   r.CreatedAt,
	}, nil
}

// PruneIdempotencyKeys removes keys older than the window: they answer
// nothing any more.
func (s pgOutboxStore) PruneIdempotencyKeys(ctx context.Context, olderThan time.Time) (int64, error) {
	return sendidempotencykey.New().CreatedAtLt(olderThan.UTC()).DeleteAll(ctx, s.db)
}

// GetByID returns (nil, nil) for a message that is not there, as the
// interface promises: a caller's "no longer here" branch depends on it.
func (s pgOutboxStore) GetByID(ctx context.Context, id string) (*entities.OutboxEmail, error) {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil, nil
	}
	r, ok, err := outbox.New().IDEq(key).One(ctx, s.db)
	if err != nil || !ok {
		return nil, err
	}
	return pgOutboxFromRow(r), nil
}

// ClaimPending claims with one statement and reads the claim back by its
// token. The claim is SQL of its own (pgClaimPendingOutboxSQL); the read is
// storm's.
func (s pgOutboxStore) ClaimPending(ctx context.Context, limit int, leaseFor time.Duration) ([]*entities.OutboxEmail, error) {
	now := time.Now().UTC()
	token := uuid.New()
	var tok [16]byte = token

	affected, err := s.db.Exec(ctx, pgClaimPendingOutboxSQL, []any{
		tok, now.Add(leaseFor), now, now, int64(limit),
	})
	if err != nil {
		return nil, err
	}
	if affected == 0 {
		return nil, nil
	}

	rows, err := outbox.New().
		ClaimTokenEq(tok).
		Order(outbox.CreatedAt.Asc()).
		Limit(max(affected, 1)).
		List(ctx, s.db)
	if err != nil {
		return nil, err
	}
	claimed := make([]*entities.OutboxEmail, 0, len(rows))
	for _, r := range rows {
		e := pgOutboxFromRow(r)
		e.ClaimToken = token.String()
		claimed = append(claimed, e)
	}
	return claimed, nil
}

// RenewClaim extends a claim's lease, only while the claim is still the
// caller's.
//
// The token in the predicate is the whole point. A lease that lapsed may
// already have been claimed by another worker under a new token, and that
// worker owns the message now: this must affect no row rather than take it
// back, so the caller learns it lost the claim and does not send.
func (s pgOutboxStore) RenewClaim(ctx context.Context, id, claimToken string, until time.Time) (bool, error) {
	key, err := ids.Lookup(id)
	if err != nil {
		return false, nil
	}
	tok, err := ids.Lookup(claimToken)
	if err != nil {
		return false, nil
	}
	m := outbox.MutateKey(key)
	m.SetClaimedUntil(until.UTC())
	updated, err := outbox.New().
		IDEq(key).
		ClaimTokenEq(tok).
		StatusEq(string(entities.OutboxStatusSending)).
		UpdateAll(ctx, s.db, m)
	if err != nil {
		return false, err
	}
	return updated == 1, nil
}

// Update writes the outcome of an attempt and releases the claim with it.
func (s pgOutboxStore) Update(ctx context.Context, email *entities.OutboxEmail) error {
	key, err := ids.Lookup(email.ID)
	if err != nil {
		return nil
	}
	m := outbox.MutateKey(key)
	m.SetStatus(string(email.Status))
	m.SetRetryCount(int32(email.RetryCount))
	m.SetNextRetryAt(email.NextRetryAt.UTC())
	m.SetLastError(email.LastError)
	m.SetUpdatedAt(email.UpdatedAt.UTC())
	m.SetClaimTokenNull()
	m.SetClaimedUntilNull()
	_, err = outbox.New().IDEq(key).UpdateAll(ctx, s.db, m)
	return err
}

func (s pgOutboxStore) Delete(ctx context.Context, id string) error {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	_, err = outbox.New().IDEq(key).DeleteAll(ctx, s.db)
	return err
}

func (s pgOutboxStore) CountPending(ctx context.Context, tenantID string) (int64, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return 0, nil
	}
	return outbox.New().TenantIDEq(tid).StatusIn(pgOutstandingStatuses...).Count(ctx, s.db)
}

// PruneTerminal removes failed messages last touched before olderThan.
//
// Only FAILED qualifies: a delivered message is deleted outright. HELD rows
// accumulate too, but how long they live is the review queue's business, not
// this retention's: see PruneHeld. A failed one is kept for a while because
// it is the record an operator consults when asking why something never
// arrived, but keeping it forever means the table grows for the life of the
// deployment, and each row carries the whole serialised request.
func (s pgOutboxStore) PruneTerminal(ctx context.Context, olderThan time.Time) (int64, error) {
	return outbox.New().
		StatusEq(string(entities.OutboxStatusFailed)).
		UpdatedAtLt(olderThan.UTC()).
		DeleteAll(ctx, s.db)
}

func (s pgOutboxStore) PruneHeld(ctx context.Context, olderThan time.Time) (int64, error) {
	return s.db.Exec(ctx, pruneHeldOutboxSQL, []any{olderThan.UTC()})
}

func (s pgOutboxStore) Stats(ctx context.Context) (int64, time.Time, error) {
	outstanding := outbox.New().StatusIn(pgOutstandingStatuses...)
	pending, err := outstanding.Count(ctx, s.db)
	if err != nil {
		return 0, time.Time{}, err
	}
	oldest, ok, err := outstanding.Order(outbox.CreatedAt.Asc()).One(ctx, s.db)
	if err != nil || !ok {
		return pending, time.Time{}, err
	}
	return pending, oldest.CreatedAt, nil
}

// pgOutboxInsert builds the insert for a new message.
func pgOutboxInsert(e *entities.OutboxEmail) (outbox.Ins, error) {
	id, err := ids.Parse(e.ID)
	if err != nil {
		return outbox.Ins{}, err
	}
	tid, err := ids.Parse(e.TenantID)
	if err != nil {
		return outbox.Ins{}, err
	}
	ins := outbox.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	ins.SetRequest(runtime.JSON(e.Request))
	ins.SetStatus(string(e.Status))
	ins.SetRetryCount(int32(e.RetryCount))
	ins.SetNextRetryAt(e.NextRetryAt.UTC())
	ins.SetLastError(e.LastError)
	ins.SetCreatedAt(e.CreatedAt.UTC())
	ins.SetUpdatedAt(e.UpdatedAt.UTC())
	return ins, nil
}

func pgOutboxFromRow(r outbox.Row) *entities.OutboxEmail {
	return &entities.OutboxEmail{
		ID:          ids.String(r.ID),
		TenantID:    ids.String(r.TenantID),
		Request:     []byte(r.Request),
		Status:      entities.OutboxStatus(r.Status),
		RetryCount:  int(r.RetryCount),
		NextRetryAt: r.NextRetryAt,
		LastError:   r.LastError.V,
		CreatedAt:   r.CreatedAt,
		UpdatedAt:   r.UpdatedAt,
	}
}
