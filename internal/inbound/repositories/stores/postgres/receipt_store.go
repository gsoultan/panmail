// Package postgres keeps the inbound endpoint's receipts in the shared SQL
// database. The mail itself stays in Pebble; see the 0020 migration for why the
// receipts cannot.
package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/gsoultan/panmail/internal/inbound/repositories/stores"
	"github.com/gsoultan/panmail/pkg/db"
)

// Receipt states. PROCESSING is a claim held by a post still committing the
// message; DONE is a message committed.
const (
	stateProcessing = "PROCESSING"
	stateDone       = "DONE"
)

var errNotConnected = errors.New("database not connected")

// receiptStore is the receipts on whichever engine the connection holds. The
// work is in receipt_store_pg.go and its generated SQLite twin.
type receiptStore struct {
	conn db.Connection
	now  func() time.Time
}

func NewReceiptStore(conn db.Connection) stores.ReceiptRepository {
	return &receiptStore{conn: conn, now: time.Now}
}

// receiptTables is what the store asks of the database.
type receiptTables interface {
	insert(ctx context.Context, tenantID, providerID [16]byte, key string, token [16]byte, now int64) (bool, error)
	takeOver(ctx context.Context, tenantID, providerID [16]byte, key string, token [16]byte, now, staleBefore int64) (bool, error)
	state(ctx context.Context, tenantID, providerID [16]byte, key string) (string, bool, error)
	settle(ctx context.Context, tenantID, providerID, key, token string, done bool) error
	pruneBefore(ctx context.Context, before int64) (int64, error)
}

func (s *receiptStore) tables() (receiptTables, error) {
	if s.conn == nil {
		return nil, errNotConnected
	}
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, errNotConnected
	}
	if st.Engine == db.EngineSQLite {
		return liteReceipts{ex: st.DB}, nil
	}
	return pgReceipts{ex: st.DB}, nil
}

func (s *receiptStore) Claim(ctx context.Context, tenantID, providerID, key string, lease time.Duration) (stores.ClaimResult, string, error) {
	t, err := s.tables()
	if err != nil {
		return 0, "", err
	}
	tid, pid, err := parseReceiptOwner(tenantID, providerID)
	if err != nil {
		return 0, "", err
	}

	// Twice at most: the row can vanish between the attempts below, when the
	// post holding it gives up and releases it. The second pass then inserts
	// afresh. A third disappearance in a row is not worth chasing; the caller
	// is told to come back, which costs one provider retry.
	for range 2 {
		now := s.now().Unix()
		token := newClaimToken()

		// The claim itself. The primary key decides between concurrent posts
		// of one message: exactly one insert lands.
		won, err := t.insert(ctx, tid, pid, key, token, now)
		if err != nil {
			return 0, "", err
		}
		if won {
			return stores.ClaimAcquired, tokenString(token), nil
		}

		// Takes over a claim held by a post that died before settling it.
		// The conditions are in the UPDATE rather than read first, so two
		// posts racing to take over the same stale claim cannot both win.
		won, err = t.takeOver(ctx, tid, pid, key, token, now, now-int64(lease/time.Second))
		if err != nil {
			return 0, "", err
		}
		if won {
			return stores.ClaimAcquired, tokenString(token), nil
		}

		state, found, err := t.state(ctx, tid, pid, key)
		switch {
		case err != nil:
			return 0, "", err
		case !found:
			continue
		case state == stateDone:
			return stores.ClaimDuplicate, "", nil
		default:
			return stores.ClaimInFlight, "", nil
		}
	}
	return stores.ClaimInFlight, "", nil
}

// Complete marks the claim's message committed, if the claim is still this
// token's.
func (s *receiptStore) Complete(ctx context.Context, tenantID, providerID, key, token string) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return t.settle(ctx, tenantID, providerID, key, token, true)
}

// Release gives the claim up, if it is still this token's, so the provider's
// retry can take it.
func (s *receiptStore) Release(ctx context.Context, tenantID, providerID, key, token string) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return t.settle(ctx, tenantID, providerID, key, token, false)
}

func (s *receiptStore) PruneBefore(ctx context.Context, before time.Time) (int64, error) {
	t, err := s.tables()
	if err != nil {
		return 0, err
	}
	return t.pruneBefore(ctx, before.Unix())
}
