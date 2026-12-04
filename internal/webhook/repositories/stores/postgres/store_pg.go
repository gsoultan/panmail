package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/gsoultan/panmail/internal/storage/ids"
	webhooktbl "github.com/gsoultan/panmail/internal/storage/pg/webhook"
	"github.com/gsoultan/panmail/internal/webhook/repositories/entities"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/panmail/pkg/secrets"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgStore is the webhook repository on PostgreSQL. store_lite.gen.go is its
// SQLite twin; edit this file and run `make storm`.
type pgStore struct {
	ex      runtime.DB
	keyring *secrets.Keyring
}

// pgWebhookRotateBatch is how many subscriptions a rotation reads at a time.
const pgWebhookRotateBatch = 500

func (s pgStore) Create(ctx context.Context, webhook *entities.Webhook) error {
	id, err := ids.Parse(webhook.ID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(webhook.TenantID)
	if err != nil {
		return err
	}
	eventsJSON, err := json.Marshal(webhook.Events)
	if err != nil {
		return err
	}
	sealed, err := s.keyring.Encrypt(webhook.Secret)
	if err != nil {
		return fmt.Errorf("failed to encrypt the webhook signing secret: %w", err)
	}

	ins := webhooktbl.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	ins.SetName(webhook.Name)
	ins.SetURL(webhook.URL)
	ins.SetEvents(runtime.JSON(eventsJSON))
	ins.SetActive(webhook.Active)
	ins.SetSecret(sealed)
	ins.SetCreatedAt(webhook.CreatedAt)
	ins.SetUpdatedAt(webhook.UpdatedAt)
	_, err = ins.Insert(ctx, s.ex)
	return err
}

func (s pgStore) List(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*entities.Webhook, string, error) {
	offset := db.DecodeOffset(pageToken)
	if pageSize <= 0 {
		pageSize = 20
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, "", nil
	}

	rows, err := webhooktbl.New().
		TenantIDEq(tid).
		Order(webhooktbl.CreatedAt.Desc()).
		Limit(int64(pageSize)).
		Offset(int64(offset)).
		List(ctx, s.ex)
	if err != nil {
		return nil, "", err
	}

	var webhooks []*entities.Webhook
	for _, r := range rows {
		w, err := pgWebhookFromRow(r)
		if err != nil {
			return nil, "", err
		}
		if w.Secret, err = s.keyring.Decrypt(w.Secret); err != nil {
			return nil, "", fmt.Errorf("failed to decrypt the webhook signing secret: %w", err)
		}
		webhooks = append(webhooks, w)
	}

	nextPageToken := ""
	if len(webhooks) == pageSize {
		nextPageToken = db.EncodeOffset(offset + pageSize)
	}
	return webhooks, nextPageToken, nil
}

// GetByID reports sql.ErrNoRows when the tenant has no webhook with that id.
func (s pgStore) GetByID(ctx context.Context, tenantID, id string) (*entities.Webhook, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, err
	}
	key, err := ids.Lookup(id)
	if err != nil {
		return nil, err
	}
	r, ok, err := webhooktbl.New().TenantIDEq(tid).IDEq(key).One(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, sql.ErrNoRows
	}
	w, err := pgWebhookFromRow(r)
	if err != nil {
		return nil, err
	}
	if w.Secret, err = s.keyring.Decrypt(w.Secret); err != nil {
		return nil, fmt.Errorf("failed to decrypt the webhook signing secret: %w", err)
	}
	return w, nil
}

func (s pgStore) Update(ctx context.Context, webhook *entities.Webhook) error {
	tid, err := ids.Lookup(webhook.TenantID)
	if err != nil {
		return nil
	}
	key, err := ids.Lookup(webhook.ID)
	if err != nil {
		return nil
	}
	eventsJSON, err := json.Marshal(webhook.Events)
	if err != nil {
		return err
	}
	m := webhooktbl.MutateKey(key)
	m.SetName(webhook.Name)
	m.SetURL(webhook.URL)
	m.SetEvents(runtime.JSON(eventsJSON))
	m.SetActive(webhook.Active)
	m.SetUpdatedAt(webhook.UpdatedAt)
	_, err = webhooktbl.New().TenantIDEq(tid).IDEq(key).UpdateAll(ctx, s.ex, m)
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
	_, err = webhooktbl.New().TenantIDEq(tid).IDEq(key).DeleteAll(ctx, s.ex)
	return err
}

// ListActiveByEvent returns the tenant's active subscriptions to event, newest
// first. Their secrets are returned sealed, as they always were here; the
// dispatcher opens them when it signs.
func (s pgStore) ListActiveByEvent(ctx context.Context, tenantID string, event int32) ([]*entities.Webhook, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	rows, err := webhooktbl.New().
		TenantIDEq(tid).
		Order(webhooktbl.CreatedAt.Desc()).
		Limit(maxWebhooksPerTenant).
		List(ctx, s.ex)
	if err != nil {
		return nil, err
	}

	var active []*entities.Webhook
	for _, r := range rows {
		if !r.Active {
			continue
		}
		w, err := pgWebhookFromRow(r)
		if err != nil {
			return nil, err
		}
		if slices.Contains(w.Events, event) {
			active = append(active, w)
		}
	}
	return active, nil
}

// RotateSecrets re-seals every signing secret that is not on the keyring's
// primary key, reading the table a batch at a time in id order.
func (s pgStore) RotateSecrets(ctx context.Context) (rotated int, err error) {
	q := webhooktbl.New().Order(webhooktbl.ID.Asc()).Limit(pgWebhookRotateBatch)
	for {
		rows, err := q.List(ctx, s.ex)
		if err != nil {
			return rotated, err
		}
		for _, r := range rows {
			if !s.keyring.NeedsRotation(r.Secret) {
				continue
			}
			id := ids.String(r.ID)
			plain, err := s.keyring.Decrypt(r.Secret)
			if err != nil {
				return rotated, fmt.Errorf("webhook %s: %w", id, err)
			}
			sealed, err := s.keyring.Encrypt(plain)
			if err != nil {
				return rotated, fmt.Errorf("webhook %s: %w", id, err)
			}
			m := webhooktbl.MutateKey(r.ID)
			m.SetSecret(sealed)
			if _, err := webhooktbl.New().IDEq(r.ID).UpdateAll(ctx, s.ex, m); err != nil {
				return rotated, fmt.Errorf("webhook %s: %w", id, err)
			}
			rotated++
		}
		if len(rows) < pgWebhookRotateBatch {
			return rotated, nil
		}
		q = q.After(rows[len(rows)-1])
	}
}

// pgWebhookFromRow maps a row, leaving the secret as stored.
func pgWebhookFromRow(r webhooktbl.Row) (*entities.Webhook, error) {
	w := &entities.Webhook{
		ID:        ids.String(r.ID),
		TenantID:  ids.String(r.TenantID),
		Name:      r.Name,
		URL:       r.URL,
		Active:    r.Active,
		Secret:    r.Secret,
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
	}
	if err := r.Events.Unmarshal(&w.Events); err != nil {
		return nil, err
	}
	return w, nil
}
