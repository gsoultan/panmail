package postgres

import (
	"context"
	"time"

	"github.com/gsoultan/panmail/internal/webhook/repositories/entities"
	"github.com/gsoultan/panmail/internal/webhook/repositories/stores"
	"github.com/gsoultan/panmail/pkg/db"
)

// deliveryStore is the webhook delivery queue on whichever engine the
// connection holds. The work is in delivery_store_pg.go and its generated
// SQLite twin; the claim, which needs SQL storm's builder does not express,
// is in claim_due_deliveries.sql and claim_due_deliveries_pg.sql.
type deliveryStore struct {
	conn db.Connection
}

func NewDeliveryStore(conn db.Connection) stores.DeliveryRepository {
	return &deliveryStore{conn: conn}
}

func (s *deliveryStore) impl() (stores.DeliveryRepository, error) {
	if s.conn == nil {
		return nil, errDeliveryNotConnected
	}
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, errDeliveryNotConnected
	}
	if st.Engine == db.EngineSQLite {
		return liteDeliveryStore{ex: st.DB}, nil
	}
	return pgDeliveryStore{ex: st.DB}, nil
}

func (s *deliveryStore) Create(ctx context.Context, d *entities.WebhookDelivery) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Create(ctx, d)
}

func (s *deliveryStore) ClaimDue(ctx context.Context, limit, perSubscription int, leaseFor time.Duration) ([]*entities.WebhookDelivery, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.ClaimDue(ctx, limit, perSubscription, leaseFor)
}

func (s *deliveryStore) Update(ctx context.Context, d *entities.WebhookDelivery) error {
	// Checked here rather than left to the query: an empty token can never
	// match, and on PostgreSQL the column is a UUID that would reject it with
	// a syntax error rather than a clean miss.
	if d.ClaimToken == "" {
		return stores.ErrClaimLost
	}
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Update(ctx, d)
}

func (s *deliveryStore) DeferSubscription(ctx context.Context, webhookID string, until time.Time) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.DeferSubscription(ctx, webhookID, until)
}

func (s *deliveryStore) Delete(ctx context.Context, id string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Delete(ctx, id)
}

func (s *deliveryStore) PruneTerminal(ctx context.Context, olderThan time.Time) (int64, error) {
	impl, err := s.impl()
	if err != nil {
		return 0, err
	}
	return impl.PruneTerminal(ctx, olderThan)
}

func (s *deliveryStore) Stats(ctx context.Context) (int64, time.Time, error) {
	impl, err := s.impl()
	if err != nil {
		return 0, time.Time{}, err
	}
	return impl.Stats(ctx)
}
