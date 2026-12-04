package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/email_provider/repositories/entities"
	"github.com/gsoultan/panmail/internal/email_provider/senders"
	"github.com/gsoultan/panmail/internal/storage/ids"
	"github.com/gsoultan/panmail/internal/storage/pg/emailprovider"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/panmail/pkg/secrets"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgStore is the provider repository on PostgreSQL. store_lite.gen.go is its
// SQLite twin; edit this file and run `make storm`.
type pgStore struct {
	ex      runtime.DB
	keyring *secrets.Keyring
}

// pgRotateBatch is how many providers a rotation reads at a time.
const pgRotateBatch = 500

func (s pgStore) Create(ctx context.Context, p *entities.EmailProvider) error {
	id, err := ids.Parse(p.ID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(p.TenantID)
	if err != nil {
		return err
	}
	config, secret, err := seal(s.keyring, p)
	if err != nil {
		return err
	}
	allowedSendersJSON, _ := json.Marshal(p.AllowedSenders)

	ins := emailprovider.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	ins.SetName(p.Name)
	ins.SetType(int32(p.Type))
	ins.SetConfig(config)
	ins.SetAllowedSenders(runtime.JSON(allowedSendersJSON))
	ins.SetWebhookSecret(secret)
	ins.SetSendRatePerMinute(p.SendRatePerMinute)
	ins.SetSendBurst(p.SendBurst)
	ins.SetCreatedAt(p.CreatedAt)
	ins.SetUpdatedAt(p.UpdatedAt)
	_, err = ins.Insert(ctx, s.ex)
	return err
}

// GetByID reports sql.ErrNoRows when the tenant has no provider with that id.
func (s pgStore) GetByID(ctx context.Context, tenantID, id string) (*entities.EmailProvider, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, err
	}
	key, err := ids.Lookup(id)
	if err != nil {
		return nil, err
	}
	r, ok, err := emailprovider.New().TenantIDEq(tid).IDEq(key).One(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, sql.ErrNoRows
	}
	return s.fromRow(r)
}

// List filters by a case-insensitive substring of the name and by the
// provider type's number, both optional.
func (s pgStore) List(ctx context.Context, tenantID string, name string, providerType string, pageSize int, pageToken string) ([]*entities.EmailProvider, string, error) {
	offset := db.DecodeOffset(pageToken)
	if pageSize <= 0 {
		pageSize = 20
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, "", nil
	}

	q := emailprovider.New().TenantIDEq(tid)
	if name != "" {
		q = q.NameILike("%" + name + "%")
	}
	if providerType != "" {
		n, err := strconv.ParseInt(providerType, 10, 32)
		if err != nil {
			// Not a type number, so no provider has it.
			return nil, "", nil
		}
		q = q.TypeEq(int32(n))
	}

	rows, err := q.
		Order(emailprovider.CreatedAt.Desc()).
		Limit(int64(pageSize)).
		Offset(int64(offset)).
		List(ctx, s.ex)
	if err != nil {
		return nil, "", err
	}

	var providers []*entities.EmailProvider
	for _, r := range rows {
		p, err := s.fromRow(r)
		if err != nil {
			return nil, "", err
		}
		providers = append(providers, p)
	}

	nextPageToken := ""
	if len(providers) == pageSize {
		nextPageToken = db.EncodeOffset(offset + pageSize)
	}
	return providers, nextPageToken, nil
}

func (s pgStore) Update(ctx context.Context, p *entities.EmailProvider) error {
	tid, err := ids.Lookup(p.TenantID)
	if err != nil {
		return nil
	}
	key, err := ids.Lookup(p.ID)
	if err != nil {
		return nil
	}
	config, secret, err := seal(s.keyring, p)
	if err != nil {
		return err
	}
	allowedSendersJSON, _ := json.Marshal(p.AllowedSenders)

	m := emailprovider.MutateKey(key)
	m.SetName(p.Name)
	m.SetConfig(config)
	m.SetAllowedSenders(runtime.JSON(allowedSendersJSON))
	m.SetWebhookSecret(secret)
	m.SetSendRatePerMinute(p.SendRatePerMinute)
	m.SetSendBurst(p.SendBurst)
	m.SetUpdatedAt(p.UpdatedAt)
	_, err = emailprovider.New().TenantIDEq(tid).IDEq(key).UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgStore) Delete(ctx context.Context, tenantID, id string) error {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil
	}
	key, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	_, err = emailprovider.New().TenantIDEq(tid).IDEq(key).DeleteAll(ctx, s.ex)
	return err
}

// RotateSecrets re-seals every provider's credentials that are not on the
// keyring's primary key, reading the table a batch at a time in id order.
func (s pgStore) RotateSecrets(ctx context.Context) (rotated int, err error) {
	q := emailprovider.New().Order(emailprovider.ID.Asc()).Limit(pgRotateBatch)
	for {
		rows, err := q.List(ctx, s.ex)
		if err != nil {
			return rotated, err
		}
		for _, r := range rows {
			done, err := s.rotate(ctx, r)
			if err != nil {
				return rotated, err
			}
			if done {
				rotated++
			}
		}
		if len(rows) < pgRotateBatch {
			return rotated, nil
		}
		q = q.After(rows[len(rows)-1])
	}
}

func (s pgStore) rotate(ctx context.Context, r emailprovider.Row) (bool, error) {
	id := ids.String(r.ID)
	needsConfig := s.keyring.NeedsRotation(r.Config)
	needsSecret := r.WebhookSecret.Valid && s.keyring.NeedsRotation(r.WebhookSecret.V)
	if !needsConfig && !needsSecret {
		return false, nil
	}

	plainConfig, err := s.keyring.Decrypt(r.Config)
	if err != nil {
		return false, fmt.Errorf("provider %s: %w", id, err)
	}
	newConfig, err := s.keyring.Encrypt(plainConfig)
	if err != nil {
		return false, fmt.Errorf("provider %s: %w", id, err)
	}

	m := emailprovider.MutateKey(r.ID)
	m.SetConfig(newConfig)
	if r.WebhookSecret.Valid && r.WebhookSecret.V != "" {
		plainSecret, err := s.keyring.Decrypt(r.WebhookSecret.V)
		if err != nil {
			return false, fmt.Errorf("provider %s webhook secret: %w", id, err)
		}
		sealed, err := s.keyring.Encrypt(plainSecret)
		if err != nil {
			return false, fmt.Errorf("provider %s webhook secret: %w", id, err)
		}
		m.SetWebhookSecret(sealed)
	}
	if _, err := emailprovider.New().IDEq(r.ID).UpdateAll(ctx, s.ex, m); err != nil {
		return false, fmt.Errorf("provider %s: %w", id, err)
	}
	return true, nil
}

// fromRow decrypts the sealed columns of one row.
func (s pgStore) fromRow(r emailprovider.Row) (*entities.EmailProvider, error) {
	p := &entities.EmailProvider{
		ID:                ids.String(r.ID),
		TenantID:          ids.String(r.TenantID),
		Name:              r.Name,
		Type:              panmailv1.ProviderType(r.Type),
		SendRatePerMinute: r.SendRatePerMinute,
		SendBurst:         r.SendBurst,
		CreatedAt:         r.CreatedAt,
		UpdatedAt:         r.UpdatedAt,
	}

	plainConfig, err := s.keyring.Decrypt(r.Config)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt configuration for provider %s: %w", p.ID, err)
	}
	p.Config = []byte(plainConfig)

	if r.WebhookSecret.Valid {
		plainSecret, err := s.keyring.Decrypt(r.WebhookSecret.V)
		if err != nil {
			return nil, fmt.Errorf("failed to decrypt webhook secret for provider %s: %w", p.ID, err)
		}
		p.WebhookSecret = plainSecret
	}

	if r.AllowedSenders.Valid && len(r.AllowedSenders.V) > 0 {
		var stored []string
		_ = r.AllowedSenders.V.Unmarshal(&stored)
		p.AllowedSenders = senders.Canonical(stored)
	}
	return p, nil
}
