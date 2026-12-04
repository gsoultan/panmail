package postgres

import (
	"context"

	"github.com/gsoultan/panmail/internal/webhook/repositories/entities"
	"github.com/gsoultan/panmail/internal/webhook/repositories/stores"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/panmail/pkg/secrets"
)

// maxWebhooksPerTenant is far above any tenant's real subscription count: it lifts
// storm's default page of a thousand without removing the cap.
const maxWebhooksPerTenant = 100_000

// store is the webhook repository on whichever engine the connection holds.
// The work is in store_pg.go and its generated SQLite twin, store_lite.gen.go.
type store struct {
	conn    db.Connection
	keyring *secrets.Keyring
}

// webhookStore is what each engine's implementation provides.
type webhookStore interface {
	stores.WebhookRepository
	RotateSecrets(ctx context.Context) (int, error)
}

func NewStore(conn db.Connection, keyring *secrets.Keyring) stores.WebhookRepository {
	return &store{conn: conn, keyring: keyring}
}

func (s *store) impl() (webhookStore, error) {
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, err
	}
	if st.Engine == db.EngineSQLite {
		return liteStore{ex: st.DB, keyring: s.keyring}, nil
	}
	return pgStore{ex: st.DB, keyring: s.keyring}, nil
}

func (s *store) Create(ctx context.Context, webhook *entities.Webhook) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Create(ctx, webhook)
}

func (s *store) List(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*entities.Webhook, string, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, "", err
	}
	return impl.List(ctx, tenantID, pageSize, pageToken)
}

func (s *store) GetByID(ctx context.Context, tenantID, id string) (*entities.Webhook, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.GetByID(ctx, tenantID, id)
}

func (s *store) Update(ctx context.Context, webhook *entities.Webhook) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Update(ctx, webhook)
}

func (s *store) Delete(ctx context.Context, tenantID, id string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Delete(ctx, tenantID, id)
}

func (s *store) ListActiveByEvent(ctx context.Context, tenantID string, event int32) ([]*entities.Webhook, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.ListActiveByEvent(ctx, tenantID, event)
}

// RotateSecrets rewrites every stored signing secret under the keyring's
// primary key.
//
// Without this a rotation is incomplete in a way that only shows up after the
// old key is dropped: the provider credentials move, the webhook secrets do
// not, and every later read fails to decrypt. The documented rotation would
// then silently stop webhook delivery.
//
// Values already on the primary key are skipped, so the pass is idempotent and
// an interrupted run resumes by running it again. Not tenant-scoped: a key
// still holding one tenant's rows is a key that cannot be retired.
func (s *store) RotateSecrets(ctx context.Context) (int, error) {
	impl, err := s.impl()
	if err != nil {
		return 0, err
	}
	return impl.RotateSecrets(ctx)
}
