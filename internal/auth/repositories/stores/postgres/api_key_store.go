package postgres

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/gsoultan/panmail/internal/auth/entities"
	"github.com/gsoultan/panmail/internal/auth/repositories"
	"github.com/gsoultan/panmail/pkg/db"
)

// apiKeyStore is the API key repository on whichever engine the connection
// holds. The work is in api_key_store_pg.go and its generated SQLite twin.
type apiKeyStore struct {
	conn db.Connection
}

func NewApiKeyStore(conn db.Connection) repositories.ApiKeyRepository {
	return &apiKeyStore{conn: conn}
}

func (s *apiKeyStore) impl() (repositories.ApiKeyRepository, error) {
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, err
	}
	if st.Engine == db.EngineSQLite {
		return liteApiKeyStore{ex: st.DB}, nil
	}
	return pgApiKeyStore{ex: st.DB}, nil
}

func (s *apiKeyStore) Create(ctx context.Context, key *entities.ApiKey) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Create(ctx, key)
}

func (s *apiKeyStore) ListByTenantID(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*entities.ApiKey, string, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, "", err
	}
	return impl.ListByTenantID(ctx, tenantID, pageSize, pageToken)
}

func (s *apiKeyStore) Delete(ctx context.Context, id string, tenantID string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Delete(ctx, id, tenantID)
}

func (s *apiKeyStore) GetByHash(ctx context.Context, hash string) (*entities.ApiKey, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.GetByHash(ctx, hash)
}

func (s *apiKeyStore) GetByID(ctx context.Context, id string, tenantID string) (*entities.ApiKey, error) {
	impl, err := s.impl()
	if err != nil {
		return nil, err
	}
	return impl.GetByID(ctx, id, tenantID)
}

func (s *apiKeyStore) Update(ctx context.Context, id string, tenantID string, name string, scopes []entities.Scope) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.Update(ctx, id, tenantID, name, scopes)
}

func (s *apiKeyStore) UpdateStatus(ctx context.Context, id string, tenantID string, isEnabled bool) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.UpdateStatus(ctx, id, tenantID, isEnabled)
}

func (s *apiKeyStore) UpdateLastUsed(ctx context.Context, id string) error {
	impl, err := s.impl()
	if err != nil {
		return err
	}
	return impl.UpdateLastUsed(ctx, id)
}

func encodeScopes(scopes []entities.Scope) (string, error) {
	normalized := entities.NormalizeScopes(scopes)
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// decodeScopes reads the stored scope list. Keys created before scopes existed
// have no value; they fall back to the default set rather than to the broad
// authority they previously enjoyed.
func decodeScopes(stored string, valid bool) []entities.Scope {
	if !valid || strings.TrimSpace(stored) == "" {
		return entities.NormalizeScopes(nil)
	}

	var scopes []entities.Scope
	if err := json.Unmarshal([]byte(stored), &scopes); err != nil {
		return entities.NormalizeScopes(nil)
	}
	return entities.NormalizeScopes(scopes)
}
