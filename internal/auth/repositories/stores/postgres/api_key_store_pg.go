package postgres

import (
	"context"
	"database/sql"
	"time"

	"github.com/gsoultan/panmail/internal/auth/entities"
	"github.com/gsoultan/panmail/internal/auth/repositories"
	"github.com/gsoultan/panmail/internal/storage/ids"
	"github.com/gsoultan/panmail/internal/storage/pg/apikey"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgApiKeyStore is the API key repository on PostgreSQL.
// api_key_store_lite.gen.go is its SQLite twin; edit this file and run
// `make storm`.
type pgApiKeyStore struct {
	ex runtime.DB
}

func (s pgApiKeyStore) Create(ctx context.Context, key *entities.ApiKey) error {
	id, err := ids.Parse(key.ID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(key.TenantID)
	if err != nil {
		return err
	}
	scopes, err := encodeScopes(key.Scopes)
	if err != nil {
		return err
	}
	ins := apikey.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	ins.SetName(key.Name)
	ins.SetKeyHash(key.KeyHash)
	ins.SetPrefix(key.Prefix)
	ins.SetScopes(scopes)
	if key.ExpiresAt != nil {
		ins.SetExpiresAt(*key.ExpiresAt)
	} else {
		ins.SetExpiresAtNull()
	}
	ins.SetIsEnabled(key.IsEnabled)
	ins.SetCreatedAt(key.CreatedAt)
	ins.SetUpdatedAt(key.UpdatedAt)
	_, err = ins.Insert(ctx, s.ex)
	return err
}

func (s pgApiKeyStore) ListByTenantID(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*entities.ApiKey, string, error) {
	offset := db.DecodeOffset(pageToken)
	if pageSize <= 0 {
		pageSize = 20
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, "", nil
	}

	rows, err := apikey.New().
		TenantIDEq(tid).
		Order(apikey.CreatedAt.Desc()).
		Limit(int64(pageSize)).
		Offset(int64(offset)).
		List(ctx, s.ex)
	if err != nil {
		return nil, "", err
	}

	var keys []*entities.ApiKey
	for _, r := range rows {
		keys = append(keys, pgApiKeyFromRow(r))
	}

	nextPageToken := ""
	if len(keys) == pageSize {
		nextPageToken = db.EncodeOffset(offset + pageSize)
	}
	return keys, nextPageToken, nil
}

func (s pgApiKeyStore) Delete(ctx context.Context, id string, tenantID string) error {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil
	}
	_, err = apikey.New().IDEq(key).TenantIDEq(tid).DeleteAll(ctx, s.ex)
	return err
}

// GetByHash reports sql.ErrNoRows when no key has that hash.
func (s pgApiKeyStore) GetByHash(ctx context.Context, hash string) (*entities.ApiKey, error) {
	r, ok, err := apikey.New().KeyHashEq(hash).One(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, sql.ErrNoRows
	}
	return pgApiKeyFromRow(r), nil
}

// GetByID reports sql.ErrNoRows when the tenant has no key with that id.
func (s pgApiKeyStore) GetByID(ctx context.Context, id string, tenantID string) (*entities.ApiKey, error) {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil, err
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, err
	}
	r, ok, err := apikey.New().IDEq(key).TenantIDEq(tid).One(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, sql.ErrNoRows
	}
	return pgApiKeyFromRow(r), nil
}

// Update reports repositories.ErrApiKeyNotFound when the tenant has no key
// with that id.
func (s pgApiKeyStore) Update(ctx context.Context, id string, tenantID string, name string, scopes []entities.Scope) error {
	key, err := ids.Lookup(id)
	if err != nil {
		return repositories.ErrApiKeyNotFound
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return repositories.ErrApiKeyNotFound
	}
	encoded, err := encodeScopes(scopes)
	if err != nil {
		return err
	}
	m := apikey.MutateKey(key)
	m.SetName(name)
	m.SetScopes(encoded)
	m.SetUpdatedAt(time.Now())
	n, err := apikey.New().IDEq(key).TenantIDEq(tid).UpdateAll(ctx, s.ex, m)
	if err != nil {
		return err
	}
	if n == 0 {
		return repositories.ErrApiKeyNotFound
	}
	return nil
}

func (s pgApiKeyStore) UpdateStatus(ctx context.Context, id string, tenantID string, isEnabled bool) error {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil
	}
	m := apikey.MutateKey(key)
	m.SetIsEnabled(isEnabled)
	m.SetUpdatedAt(time.Now())
	_, err = apikey.New().IDEq(key).TenantIDEq(tid).UpdateAll(ctx, s.ex, m)
	return err
}

func (s pgApiKeyStore) UpdateLastUsed(ctx context.Context, id string) error {
	key, err := ids.Lookup(id)
	if err != nil {
		return nil
	}
	now := time.Now()
	m := apikey.MutateKey(key)
	m.SetLastUsedAt(now)
	m.SetUpdatedAt(now)
	_, err = apikey.New().IDEq(key).UpdateAll(ctx, s.ex, m)
	return err
}

func pgApiKeyFromRow(r apikey.Row) *entities.ApiKey {
	k := &entities.ApiKey{
		ID:        ids.String(r.ID),
		TenantID:  ids.String(r.TenantID),
		Name:      r.Name,
		KeyHash:   r.KeyHash,
		Prefix:    r.Prefix,
		IsEnabled: r.IsEnabled,
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
		Scopes:    decodeScopes(r.Scopes.V, r.Scopes.Valid),
	}
	if r.LastUsedAt.Valid {
		t := r.LastUsedAt.V
		k.LastUsedAt = &t
	}
	if r.ExpiresAt.Valid {
		t := r.ExpiresAt.V
		k.ExpiresAt = &t
	}
	return k
}
