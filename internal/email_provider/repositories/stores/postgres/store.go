package postgres

import (
	"context"
	"fmt"

	"github.com/gsoultan/panmail/internal/email_provider/repositories/entities"
	"github.com/gsoultan/panmail/internal/email_provider/repositories/stores"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/panmail/pkg/secrets"
)

// store is the provider repository on whichever engine the connection holds.
// The work is in store_pg.go and its generated SQLite twin, store_lite.gen.go.
type store struct {
	conn    db.Connection
	keyring *secrets.Keyring
}

// providerStore is what each engine's implementation provides.
type providerStore interface {
	stores.Repository
	RotateSecrets(ctx context.Context) (int, error)
}

func NewStore(conn db.Connection, keyring *secrets.Keyring) stores.Repository {
	return &store{conn: conn, keyring: keyring}
}

func (s *store) impl() (providerStore, error) {
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, err
	}
	if st.Engine == db.EngineSQLite {
		return liteStore{ex: st.DB, keyring: s.keyring}, nil
	}
	return pgStore{ex: st.DB, keyring: s.keyring}, nil
}

func (s *store) Create(ctx context.Context, p *entities.EmailProvider) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Create(ctx, p)
}

func (s *store) GetByID(ctx context.Context, tenantID, id string) (*entities.EmailProvider, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.GetByID(ctx, tenantID, id)
}

func (s *store) List(ctx context.Context, tenantID string, name string, providerType string, pageSize int, pageToken string) ([]*entities.EmailProvider, string, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, "", err
	}
	return impl.List(ctx, tenantID, name, providerType, pageSize, pageToken)
}

func (s *store) Update(ctx context.Context, p *entities.EmailProvider) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Update(ctx, p)
}

func (s *store) Delete(ctx context.Context, tenantID, id string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Delete(ctx, tenantID, id)
}

// RotateSecrets rewrites every stored secret under the keyring's primary key.
//
// This is the step that makes a key replaceable. Adding a new key and keeping
// the old one lets both be read, but until every value has actually been
// rewritten the old key can never be dropped — and a key that can never be
// dropped is not a rotation, it is an accumulation.
//
// Values already on the primary key are skipped, so the pass is idempotent and
// safe to re-run: an interrupted rotation is resumed simply by running it
// again.
//
// Not tenant-scoped, deliberately. A rotation is an operator action over the
// whole deployment, and a key left holding one tenant's rows is a key that
// still cannot be retired.
func (s *store) RotateSecrets(ctx context.Context) (int, error) {
	impl, err := s.impl()
	if err != nil {
		return 0, err
	}
	return impl.RotateSecrets(ctx)
}

func seal(keyring *secrets.Keyring, p *entities.EmailProvider) (config string, secret string, err error) {
	config, err = keyring.Encrypt(string(p.Config))
	if err != nil {
		return "", "", fmt.Errorf("failed to encrypt provider configuration: %w", err)
	}

	secret, err = keyring.Encrypt(p.WebhookSecret)
	if err != nil {
		return "", "", fmt.Errorf("failed to encrypt provider webhook secret: %w", err)
	}

	return config, secret, nil
}
