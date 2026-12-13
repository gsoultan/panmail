// Package postgres stores push providers, messages, the delivery queue, dead
// tokens and the daily counts, on PostgreSQL or SQLite.
package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/gsoultan/panmail/internal/push/entities"
	"github.com/gsoultan/panmail/internal/push/repositories"
	"github.com/gsoultan/panmail/internal/push/stats"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/panmail/pkg/secrets"
)

// ErrNoEncryptionKey is returned when a service account would have to be
// written in the clear. Every stored credential in this gateway is sealed
// with the data key, and a private key must not be the exception.
var ErrNoEncryptionKey = errors.New(
	"push: a service account cannot be stored because no data encryption key is configured")

const (
	// maxProviders bounds a provider list: a ceiling on a runaway, not a
	// page.
	maxProviders = 10_000
	// maxDeliveriesPerMessage bounds one message's delivery list; SendPush
	// takes at most 500 devices.
	maxDeliveriesPerMessage = 1_000
	// rotateBatch is how many rows one paged read holds at a time.
	rotateBatch = 500
	// insertBatch is how many deliveries one batch round trip inserts.
	insertBatch = 100
	// maxFilterLoad caps the dead-token hashes read into memory at start:
	// 16 bytes each, so 4 Mi hashes is 64 MiB at the very worst.
	maxFilterLoad = 4 << 20
	// maxStatRows bounds one report read. A year of one provider with every
	// outcome, code and platform split is far less.
	maxStatRows = 200_000
)

// pruneMessagesSQL deletes old messages with no delivery left. It is the
// same on both engines.
const pruneMessagesSQL = `DELETE FROM push_messages
WHERE created_at < $1
  AND NOT EXISTS (SELECT 1 FROM push_deliveries d WHERE d.message_id = push_messages.id)`

type store struct {
	conn    db.Connection
	keyring *secrets.Keyring
}

// NewStore builds the store. A nil keyring is accepted for reads of
// everything but providers; storing a provider then fails with
// ErrNoEncryptionKey.
func NewStore(conn db.Connection, keyring *secrets.Keyring) repositories.Repository {
	return &store{conn: conn, keyring: keyring}
}

// Rotator is the store's key-rotation pass, for the data key usecase.
type Rotator interface {
	RotateSecrets(ctx context.Context) (int, error)
}

// pushTables is what the store asks of the database. Secrets cross it
// sealed; sealing is the store's.
type pushTables interface {
	listProviders(ctx context.Context, tenantID string) ([]*entities.Provider, error)
	getProvider(ctx context.Context, tenantID, id string) (*entities.Provider, error)
	providerByID(ctx context.Context, id string) (*entities.Provider, error)
	createProvider(ctx context.Context, p *entities.Provider, sealed string) error
	updateProvider(ctx context.Context, p *entities.Provider, sealed string) error
	deleteProvider(ctx context.Context, tenantID, id string) (bool, error)
	setProviderHealth(ctx context.Context, id string, h entities.Health, since time.Time, note string) error
	unhealthyProviders(ctx context.Context) ([]*entities.Provider, error)
	rotateProviders(ctx context.Context, reseal resealFunc) (int, error)

	createMessage(ctx context.Context, m *entities.Message, ds []*entities.Delivery) error
	messageByKey(ctx context.Context, tenantID, key string) (*entities.Message, error)
	getMessage(ctx context.Context, tenantID, id string) (*entities.Message, error)
	messagesByID(ctx context.Context, ids []string) (map[string]*entities.Message, error)
	deliveriesOf(ctx context.Context, tenantID, messageID string) ([]*entities.Delivery, error)
	claimDue(ctx context.Context, token string, now, staleBefore int64, limit int) ([]*entities.Delivery, error)
	finish(ctx context.Context, d *entities.Delivery) (bool, error)
	renewClaim(ctx context.Context, token string, now int64) (int, error)
	requeue(ctx context.Context, tenantID string, ids []string, now int64) (int, error)
	listDeliveries(ctx context.Context, tenantID string, f entities.Filter) ([]*entities.Delivery, error)
	countPending(ctx context.Context, tenantID string, providerIDs []string) (int64, error)

	addInvalidToken(ctx context.Context, t *entities.InvalidToken) error
	isInvalidToken(ctx context.Context, tenantID string, hash [16]byte, now int64) (bool, error)
	invalidTokenHashes(ctx context.Context, now int64) ([][16]byte, error)
	listInvalidTokens(ctx context.Context, tenantID string, now int64, limit int, after *[16]byte) ([]*entities.InvalidToken, error)
	deleteInvalidToken(ctx context.Context, tenantID string, hash [16]byte) (bool, error)

	addDailyStats(ctx context.Context, rows []stats.Row) error
	dailyStats(ctx context.Context, tenantID string, providerIDs []string, fromDay, toDay string) ([]entities.DayCount, error)

	prune(ctx context.Context, acceptedBefore, otherBefore, now int64, statsBefore string) (int64, error)
}

// resealFunc re-seals one stored value under the primary key, reporting
// whether it needed to.
type resealFunc func(tenantID, stored string) (string, bool, error)

var errNotConnected = errors.New("database not connected")

func (s *store) tables() (pushTables, error) {
	if s.conn == nil {
		return nil, errNotConnected
	}
	st, err := db.StormOf(s.conn)
	if err != nil {
		return nil, errNotConnected
	}
	if st.Engine == db.EngineSQLite {
		return liteTables{ex: st.DB}, nil
	}
	return pgTables{ex: st.DB}, nil
}

func toMillis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromMillis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

// --- providers --------------------------------------------------------------

func (s *store) ListProviders(ctx context.Context, tenantID string) ([]*entities.Provider, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.listProviders(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("failed to list push providers: %w", err)
	}
	for _, p := range out {
		p.ServiceAccountJSON = ""
	}
	return out, nil
}

func (s *store) GetProvider(ctx context.Context, tenantID, id string, withSecret bool) (*entities.Provider, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	p, err := t.getProvider(ctx, tenantID, id)
	if err != nil {
		return nil, fmt.Errorf("failed to read a push provider: %w", err)
	}
	return s.open(p, withSecret)
}

func (s *store) ProviderByID(ctx context.Context, id string) (*entities.Provider, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	p, err := t.providerByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("failed to read a push provider: %w", err)
	}
	return s.open(p, true)
}

func (s *store) open(p *entities.Provider, withSecret bool) (*entities.Provider, error) {
	if p == nil {
		return nil, nil
	}
	if !withSecret {
		p.ServiceAccountJSON = ""
		return p, nil
	}
	plain, err := s.unseal(p.ServiceAccountJSON)
	if err != nil {
		return nil, err
	}
	p.ServiceAccountJSON = plain
	return p, nil
}

func (s *store) CreateProvider(ctx context.Context, p *entities.Provider) error {
	sealed, err := s.seal(p.ServiceAccountJSON)
	if err != nil {
		return err
	}
	t, err := s.tables()
	if err != nil {
		return err
	}
	if err := t.createProvider(ctx, p, sealed); err != nil {
		if errors.Is(err, repositories.ErrProviderNameTaken) {
			return err
		}
		return fmt.Errorf("failed to save a push provider: %w", err)
	}
	return nil
}

func (s *store) UpdateProvider(ctx context.Context, p *entities.Provider) error {
	sealed := ""
	if p.ServiceAccountJSON != "" {
		var err error
		if sealed, err = s.seal(p.ServiceAccountJSON); err != nil {
			return err
		}
	}
	t, err := s.tables()
	if err != nil {
		return err
	}
	if err := t.updateProvider(ctx, p, sealed); err != nil {
		if errors.Is(err, repositories.ErrProviderNameTaken) {
			return err
		}
		return fmt.Errorf("failed to update a push provider: %w", err)
	}
	return nil
}

func (s *store) DeleteProvider(ctx context.Context, tenantID, id string) (bool, error) {
	t, err := s.tables()
	if err != nil {
		return false, err
	}
	ok, err := t.deleteProvider(ctx, tenantID, id)
	if err != nil {
		return false, fmt.Errorf("failed to delete a push provider: %w", err)
	}
	return ok, nil
}

func (s *store) SetProviderHealth(ctx context.Context, id string, h entities.Health, since time.Time, note string) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	if err := t.setProviderHealth(ctx, id, h, since, note); err != nil {
		return fmt.Errorf("failed to record push provider health: %w", err)
	}
	return nil
}

func (s *store) UnhealthyProviders(ctx context.Context) ([]*entities.Provider, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.unhealthyProviders(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list unhealthy push providers: %w", err)
	}
	for i, p := range out {
		if out[i], err = s.open(p, true); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// --- messages and deliveries ------------------------------------------------

func (s *store) CreateMessage(ctx context.Context, m *entities.Message, ds []*entities.Delivery) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	if err := t.createMessage(ctx, m, ds); err != nil {
		if errors.Is(err, repositories.ErrIdempotencyKeyTaken) {
			return err
		}
		return fmt.Errorf("failed to store a push message: %w", err)
	}
	return nil
}

func (s *store) MessageByKey(ctx context.Context, tenantID, key string) (*entities.Message, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	m, err := t.messageByKey(ctx, tenantID, key)
	if err != nil {
		return nil, fmt.Errorf("failed to read a push message: %w", err)
	}
	return m, nil
}

func (s *store) GetMessage(ctx context.Context, tenantID, id string) (*entities.Message, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	m, err := t.getMessage(ctx, tenantID, id)
	if err != nil {
		return nil, fmt.Errorf("failed to read a push message: %w", err)
	}
	return m, nil
}

func (s *store) MessagesByID(ctx context.Context, ids []string) (map[string]*entities.Message, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.messagesByID(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("failed to read push messages: %w", err)
	}
	return out, nil
}

func (s *store) DeliveriesOf(ctx context.Context, tenantID, messageID string) ([]*entities.Delivery, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.deliveriesOf(ctx, tenantID, messageID)
	if err != nil {
		return nil, fmt.Errorf("failed to read push deliveries: %w", err)
	}
	return out, nil
}

// ClaimDue claims due deliveries under one fresh token; see the claim SQL
// for why two workers cannot claim the same row.
func (s *store) ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]*entities.Delivery, error) {
	if limit <= 0 {
		return nil, nil
	}
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	out, err := t.claimDue(ctx, token, now.UnixMilli(), now.Add(-lease).UnixMilli(), limit)
	if err != nil {
		return nil, fmt.Errorf("failed to claim push deliveries: %w", err)
	}
	return out, nil
}

func (s *store) Finish(ctx context.Context, d *entities.Delivery) (bool, error) {
	t, err := s.tables()
	if err != nil {
		return false, err
	}
	ok, err := t.finish(ctx, d)
	if err != nil {
		return false, fmt.Errorf("failed to record a push attempt: %w", err)
	}
	return ok, nil
}

func (s *store) RenewClaim(ctx context.Context, token string, now time.Time) (int, error) {
	if token == "" {
		return 0, nil
	}
	t, err := s.tables()
	if err != nil {
		return 0, err
	}
	n, err := t.renewClaim(ctx, token, now.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("failed to renew push claims: %w", err)
	}
	return n, nil
}

func (s *store) Requeue(ctx context.Context, tenantID string, ids []string, now time.Time) (int, error) {
	t, err := s.tables()
	if err != nil {
		return 0, err
	}
	n, err := t.requeue(ctx, tenantID, ids, now.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("failed to queue push deliveries again: %w", err)
	}
	return n, nil
}

func (s *store) ListDeliveries(ctx context.Context, tenantID string, f entities.Filter) ([]*entities.Delivery, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.listDeliveries(ctx, tenantID, f)
	if err != nil {
		return nil, fmt.Errorf("failed to list push deliveries: %w", err)
	}
	return out, nil
}

func (s *store) CountPending(ctx context.Context, tenantID string, providerIDs []string) (int64, error) {
	t, err := s.tables()
	if err != nil {
		return 0, err
	}
	n, err := t.countPending(ctx, tenantID, providerIDs)
	if err != nil {
		return 0, fmt.Errorf("failed to count queued pushes: %w", err)
	}
	return n, nil
}

// --- dead tokens ------------------------------------------------------------

func (s *store) AddInvalidToken(ctx context.Context, tok *entities.InvalidToken) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	if err := t.addInvalidToken(ctx, tok); err != nil {
		return fmt.Errorf("failed to record an invalid push token: %w", err)
	}
	return nil
}

func (s *store) IsInvalidToken(ctx context.Context, tenantID string, hash [16]byte, now time.Time) (bool, error) {
	t, err := s.tables()
	if err != nil {
		return false, err
	}
	ok, err := t.isInvalidToken(ctx, tenantID, hash, now.UnixMilli())
	if err != nil {
		return false, fmt.Errorf("failed to check a push token: %w", err)
	}
	return ok, nil
}

func (s *store) InvalidTokenHashes(ctx context.Context, now time.Time) ([][16]byte, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.invalidTokenHashes(ctx, now.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("failed to read invalid push tokens: %w", err)
	}
	return out, nil
}

func (s *store) ListInvalidTokens(ctx context.Context, tenantID string, now time.Time, limit int, after *[16]byte) ([]*entities.InvalidToken, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.listInvalidTokens(ctx, tenantID, now.UnixMilli(), limit, after)
	if err != nil {
		return nil, fmt.Errorf("failed to list invalid push tokens: %w", err)
	}
	return out, nil
}

func (s *store) DeleteInvalidToken(ctx context.Context, tenantID string, hash [16]byte) (bool, error) {
	t, err := s.tables()
	if err != nil {
		return false, err
	}
	ok, err := t.deleteInvalidToken(ctx, tenantID, hash)
	if err != nil {
		return false, fmt.Errorf("failed to clear an invalid push token: %w", err)
	}
	return ok, nil
}

// --- statistics and retention -----------------------------------------------

func (s *store) AddDailyStats(ctx context.Context, rows []stats.Row) error {
	if len(rows) == 0 {
		return nil
	}
	t, err := s.tables()
	if err != nil {
		return err
	}
	if err := t.addDailyStats(ctx, rows); err != nil {
		return fmt.Errorf("failed to save push counts: %w", err)
	}
	return nil
}

func (s *store) DailyStats(ctx context.Context, tenantID string, providerIDs []string, fromDay, toDay string) ([]entities.DayCount, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.dailyStats(ctx, tenantID, providerIDs, fromDay, toDay)
	if err != nil {
		return nil, fmt.Errorf("failed to read push counts: %w", err)
	}
	return out, nil
}

func (s *store) Prune(ctx context.Context, acceptedBefore, otherBefore, now time.Time, statsBefore string) (int64, error) {
	t, err := s.tables()
	if err != nil {
		return 0, err
	}
	n, err := t.prune(ctx, acceptedBefore.UnixMilli(), otherBefore.UnixMilli(), now.UnixMilli(), statsBefore)
	if err != nil {
		return n, fmt.Errorf("failed to prune push history: %w", err)
	}
	return n, nil
}

// --- secrets ----------------------------------------------------------------

func (s *store) seal(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	if s.keyring == nil {
		return "", ErrNoEncryptionKey
	}
	sealed, err := s.keyring.Encrypt(plain)
	if err != nil {
		return "", fmt.Errorf("failed to encrypt a push service account: %w", err)
	}
	return sealed, nil
}

func (s *store) unseal(stored string) (string, error) {
	if stored == "" {
		return "", nil
	}
	if s.keyring == nil {
		return "", ErrNoEncryptionKey
	}
	plain, err := s.keyring.Decrypt(stored)
	if err != nil {
		return "", fmt.Errorf("failed to decrypt a push service account: %w", err)
	}
	return plain, nil
}

func newToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("failed to make a claim token: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// RotateSecrets rewrites every stored service account under the keyring's
// primary key. Values already on it are skipped, so the pass is idempotent.
func (s *store) RotateSecrets(ctx context.Context) (int, error) {
	if s.keyring == nil {
		return 0, nil
	}
	t, err := s.tables()
	if err != nil {
		return 0, err
	}
	reseal := func(tenantID, stored string) (string, bool, error) {
		if stored == "" || !s.keyring.NeedsRotation(stored) {
			return "", false, nil
		}
		plain, err := s.keyring.Decrypt(stored)
		if err != nil {
			return "", false, fmt.Errorf("tenant %s: %w", tenantID, err)
		}
		sealed, err := s.keyring.Encrypt(plain)
		if err != nil {
			return "", false, fmt.Errorf("tenant %s: %w", tenantID, err)
		}
		return sealed, true, nil
	}
	n, err := t.rotateProviders(ctx, reseal)
	if err != nil {
		return n, fmt.Errorf("push provider: %w", err)
	}
	return n, nil
}
