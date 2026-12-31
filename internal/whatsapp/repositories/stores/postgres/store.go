// Package postgres stores WhatsApp providers, templates, sends, the delivery
// queue and the inbox, on PostgreSQL or SQLite.
package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gsoultan/panmail/internal/whatsapp/entities"
	"github.com/gsoultan/panmail/internal/whatsapp/repositories"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/panmail/pkg/secrets"
)

// ErrNoEncryptionKey is returned when a client secret would have to be
// written in the clear.
var ErrNoEncryptionKey = errors.New(
	"whatsapp: a client secret cannot be stored because no data encryption key is configured")

const (
	// maxProviders bounds a provider list: a ceiling on a runaway, not a page.
	maxProviders = 10_000
	// maxTemplates bounds one provider's templates.
	maxTemplates = 10_000
	// maxPage bounds every list a caller pages through.
	maxPage = 500
	// maxBulkRecipients is Qontak's contact list limit.
	maxBulkRecipients = 20_000
	// rotateBatch is how many rows one paged read holds at a time.
	rotateBatch = 500
	// insertBatch is how many rows one batch round trip inserts.
	insertBatch = 100
)

// pruneMessagesSQL deletes old sends with no delivery left. It is the same
// on both engines.
const pruneMessagesSQL = `DELETE FROM whatsapp_messages
WHERE created_at < $1
  AND NOT EXISTS (SELECT 1 FROM whatsapp_deliveries d WHERE d.message_id = whatsapp_messages.id)`

type store struct {
	conn    db.Connection
	keyring *secrets.Keyring
}

// NewStore builds the store. A nil keyring is accepted for reads of
// everything but secrets; storing a provider then fails with
// ErrNoEncryptionKey.
func NewStore(conn db.Connection, keyring *secrets.Keyring) repositories.Repository {
	return &store{conn: conn, keyring: keyring}
}

// waTables is what the store asks of the database. Secrets cross it sealed.
type waTables interface {
	listProviders(ctx context.Context, tenantID string) ([]*entities.Provider, error)
	getProvider(ctx context.Context, tenantID, id string) (*entities.Provider, error)
	providerByID(ctx context.Context, id string) (*entities.Provider, error)
	createProvider(ctx context.Context, p *entities.Provider, sealed string) error
	updateProvider(ctx context.Context, p *entities.Provider, sealed string) error
	deleteProvider(ctx context.Context, tenantID, id string) (bool, error)
	setProviderHealth(ctx context.Context, id string, h entities.Health, since time.Time, note string) error
	setWebhook(ctx context.Context, tenantID, id, hash, baseURL string, at time.Time) error
	rotateProviders(ctx context.Context, reseal resealFunc) (int, error)

	replaceTemplates(ctx context.Context, tenantID, providerID string, ts []*entities.Template) error
	upsertTemplate(ctx context.Context, t *entities.Template) error
	listTemplates(ctx context.Context, tenantID, providerID string) ([]*entities.Template, error)
	getTemplate(ctx context.Context, tenantID, providerID, id string) (*entities.Template, error)

	createMessage(ctx context.Context, m *entities.Message, ds []*entities.Delivery) error
	messageByKey(ctx context.Context, tenantID, key string) (*entities.Message, error)
	getMessage(ctx context.Context, tenantID, id string) (*entities.Message, error)
	listMessages(ctx context.Context, tenantID, providerID string, limit int, before time.Time) ([]*entities.Message, error)
	deliveriesOf(ctx context.Context, tenantID, messageID string, limit int) ([]*entities.Delivery, error)

	claimDue(ctx context.Context, token string, now, staleBefore int64, limit int) ([]*entities.Delivery, error)
	finish(ctx context.Context, d *entities.Delivery) (bool, error)
	begin(ctx context.Context, d *entities.Delivery, now int64) (bool, error)
	requeue(ctx context.Context, tenantID string, ids []string, now int64) (int, error)
	claimBulk(ctx context.Context, token string, now, staleBefore int64, limit int) ([]*entities.Message, error)
	finishBulk(ctx context.Context, m *entities.Message) (bool, error)
	noteBulk(ctx context.Context, m *entities.Message, now int64) (bool, error)
	bulkRecipients(ctx context.Context, messageID string, limit int) ([]*entities.Delivery, error)
	settleBulk(ctx context.Context, messageID string, outcome entities.Outcome, broadcastID, errorText string, at time.Time) error
	applyStatus(ctx context.Context, u repositories.StatusUpdate) (*entities.Delivery, bool, error)
	awaitingStatus(ctx context.Context, from, to, afterCreatedAt time.Time, afterID string, limit int) ([]*entities.Delivery, error)

	listDeliveries(ctx context.Context, tenantID string, f entities.Filter) ([]*entities.Delivery, error)
	countDeliveries(ctx context.Context, tenantID, providerID string, from, to time.Time) (entities.Counts, error)

	recordMessage(ctx context.Context, in repositories.InboundMessage) (*entities.Conversation, bool, error)
	applyChatStatus(ctx context.Context, tenantID, qontakID string, s entities.Status, errorText string, at time.Time) (*entities.ChatMessage, error)
	listConversations(ctx context.Context, tenantID, providerID, query string, limit int, before time.Time) ([]*entities.Conversation, error)
	searchChatMessages(ctx context.Context, tenantID, providerID, query string, limit int) ([]*entities.ChatMessage, error)
	getConversation(ctx context.Context, tenantID, id string) (*entities.Conversation, error)
	listChatMessages(ctx context.Context, tenantID, conversationID string, limit int, before time.Time) ([]*entities.ChatMessage, error)
	markConversationRead(ctx context.Context, tenantID, id string) error

	prune(ctx context.Context, before int64) (int64, error)
}

// resealFunc re-seals one stored value under the primary key, reporting
// whether it needed to.
type resealFunc func(tenantID, stored string) (string, bool, error)

var errNotConnected = errors.New("database not connected")

func (s *store) tables() (waTables, error) {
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

func clampLimit(n int) int {
	if n <= 0 || n > maxPage {
		return maxPage
	}
	return n
}

func wrap(err error, what string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, repositories.ErrIdempotencyKeyTaken) || errors.Is(err, repositories.ErrProviderNameTaken) {
		return err
	}
	return fmt.Errorf("failed to %s: %w", what, err)
}

// --- providers --------------------------------------------------------------

func (s *store) ListProviders(ctx context.Context, tenantID string) ([]*entities.Provider, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.listProviders(ctx, tenantID)
	if err != nil {
		return nil, wrap(err, "list WhatsApp providers")
	}
	for _, p := range out {
		p.ClientSecret = ""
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
		return nil, wrap(err, "read a WhatsApp provider")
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
		return nil, wrap(err, "read a WhatsApp provider")
	}
	return s.open(p, true)
}

func (s *store) open(p *entities.Provider, withSecret bool) (*entities.Provider, error) {
	if p == nil {
		return nil, nil
	}
	if !withSecret {
		p.ClientSecret = ""
		return p, nil
	}
	plain, err := s.unseal(p.ClientSecret)
	if err != nil {
		return nil, err
	}
	p.ClientSecret, p.SigningSecret = unpackSecrets(plain)
	return p, nil
}

// packedPrefix marks a credentials value holding more than one secret. A
// value without it is a single client secret, which is every provider
// stored before Meta's app secret needed a place.
const packedPrefix = "panmail.secrets.v1:"

type packedSecrets struct {
	Client  string `json:"client"`
	Signing string `json:"signing,omitempty"`
}

// packSecrets is what is sealed into the credentials column: the client
// secret alone, or both secrets as JSON behind packedPrefix.
func packSecrets(client, signing string) string {
	if signing == "" {
		return client
	}
	b, _ := json.Marshal(packedSecrets{Client: client, Signing: signing})
	return packedPrefix + string(b)
}

func unpackSecrets(plain string) (client, signing string) {
	rest, ok := strings.CutPrefix(plain, packedPrefix)
	if !ok {
		return plain, ""
	}
	var ps packedSecrets
	if json.Unmarshal([]byte(rest), &ps) != nil {
		return plain, ""
	}
	return ps.Client, ps.Signing
}

func (s *store) CreateProvider(ctx context.Context, p *entities.Provider) error {
	sealed, err := s.seal(packSecrets(p.ClientSecret, p.SigningSecret))
	if err != nil {
		return err
	}
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.createProvider(ctx, p, sealed), "save a WhatsApp provider")
}

func (s *store) UpdateProvider(ctx context.Context, p *entities.Provider) error {
	sealed := ""
	if p.ClientSecret != "" {
		// The caller merges a partial change of secrets, so both are whole.
		var err error
		if sealed, err = s.seal(packSecrets(p.ClientSecret, p.SigningSecret)); err != nil {
			return err
		}
	}
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.updateProvider(ctx, p, sealed), "update a WhatsApp provider")
}

func (s *store) DeleteProvider(ctx context.Context, tenantID, id string) (bool, error) {
	t, err := s.tables()
	if err != nil {
		return false, err
	}
	ok, err := t.deleteProvider(ctx, tenantID, id)
	return ok, wrap(err, "delete a WhatsApp provider")
}

func (s *store) SetProviderHealth(ctx context.Context, id string, h entities.Health, since time.Time, note string) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.setProviderHealth(ctx, id, h, since, note), "record WhatsApp provider health")
}

func (s *store) SetWebhook(ctx context.Context, tenantID, id, secretHash, baseURL string, at time.Time) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.setWebhook(ctx, tenantID, id, secretHash, baseURL, at), "record a WhatsApp webhook")
}

// --- templates --------------------------------------------------------------

func (s *store) ReplaceTemplates(ctx context.Context, tenantID, providerID string, ts []*entities.Template) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.replaceTemplates(ctx, tenantID, providerID, ts), "save WhatsApp templates")
}

func (s *store) UpsertTemplate(ctx context.Context, tp *entities.Template) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.upsertTemplate(ctx, tp), "save a WhatsApp template")
}

func (s *store) ListTemplates(ctx context.Context, tenantID, providerID string) ([]*entities.Template, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.listTemplates(ctx, tenantID, providerID)
	return out, wrap(err, "list WhatsApp templates")
}

func (s *store) GetTemplate(ctx context.Context, tenantID, providerID, id string) (*entities.Template, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.getTemplate(ctx, tenantID, providerID, id)
	return out, wrap(err, "read a WhatsApp template")
}

// --- sends and deliveries ---------------------------------------------------

func (s *store) CreateMessage(ctx context.Context, m *entities.Message, ds []*entities.Delivery) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.createMessage(ctx, m, ds), "store a WhatsApp send")
}

func (s *store) MessageByKey(ctx context.Context, tenantID, key string) (*entities.Message, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	m, err := t.messageByKey(ctx, tenantID, key)
	return m, wrap(err, "read a WhatsApp send")
}

func (s *store) GetMessage(ctx context.Context, tenantID, id string) (*entities.Message, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	m, err := t.getMessage(ctx, tenantID, id)
	return m, wrap(err, "read a WhatsApp send")
}

func (s *store) ListMessages(ctx context.Context, tenantID, providerID string, limit int, before time.Time) ([]*entities.Message, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.listMessages(ctx, tenantID, providerID, clampLimit(limit), before)
	return out, wrap(err, "list WhatsApp sends")
}

func (s *store) DeliveriesOf(ctx context.Context, tenantID, messageID string, limit int) ([]*entities.Delivery, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.deliveriesOf(ctx, tenantID, messageID, clampLimit(limit))
	return out, wrap(err, "list a WhatsApp send's deliveries")
}

func (s *store) ClaimDue(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]*entities.Delivery, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	out, err := t.claimDue(ctx, token, now.UnixMilli(), now.Add(-lease).UnixMilli(), limit)
	return out, wrap(err, "claim WhatsApp deliveries")
}

func (s *store) Finish(ctx context.Context, d *entities.Delivery) (bool, error) {
	t, err := s.tables()
	if err != nil {
		return false, err
	}
	ok, err := t.finish(ctx, d)
	return ok, wrap(err, "record a WhatsApp delivery")
}

func (s *store) Begin(ctx context.Context, d *entities.Delivery, now time.Time) (bool, error) {
	t, err := s.tables()
	if err != nil {
		return false, err
	}
	ok, err := t.begin(ctx, d, now.UnixMilli())
	return ok, wrap(err, "mark a WhatsApp delivery in flight")
}

func (s *store) NoteBulk(ctx context.Context, m *entities.Message, now time.Time) (bool, error) {
	t, err := s.tables()
	if err != nil {
		return false, err
	}
	ok, err := t.noteBulk(ctx, m, now.UnixMilli())
	return ok, wrap(err, "record a WhatsApp bulk send's progress")
}

func (s *store) Requeue(ctx context.Context, tenantID string, ids []string, now time.Time) (int, error) {
	t, err := s.tables()
	if err != nil {
		return 0, err
	}
	n, err := t.requeue(ctx, tenantID, ids, now.UnixMilli())
	return n, wrap(err, "queue WhatsApp deliveries again")
}

func (s *store) ClaimBulk(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]*entities.Message, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	out, err := t.claimBulk(ctx, token, now.UnixMilli(), now.Add(-lease).UnixMilli(), limit)
	return out, wrap(err, "claim WhatsApp bulk sends")
}

func (s *store) FinishBulk(ctx context.Context, m *entities.Message) (bool, error) {
	t, err := s.tables()
	if err != nil {
		return false, err
	}
	ok, err := t.finishBulk(ctx, m)
	return ok, wrap(err, "record a WhatsApp bulk send")
}

func (s *store) BulkRecipients(ctx context.Context, messageID string, limit int) ([]*entities.Delivery, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > maxBulkRecipients {
		limit = maxBulkRecipients
	}
	out, err := t.bulkRecipients(ctx, messageID, limit)
	return out, wrap(err, "read a WhatsApp bulk send's recipients")
}

func (s *store) SettleBulk(ctx context.Context, messageID string, outcome entities.Outcome, broadcastID, errorText string, at time.Time) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.settleBulk(ctx, messageID, outcome, broadcastID, errorText, at), "settle a WhatsApp bulk send")
}

func (s *store) ApplyStatus(ctx context.Context, u repositories.StatusUpdate) (*entities.Delivery, bool, error) {
	t, err := s.tables()
	if err != nil {
		return nil, false, err
	}
	d, changed, err := t.applyStatus(ctx, u)
	return d, changed, wrap(err, "record a WhatsApp status")
}

func (s *store) AwaitingStatus(ctx context.Context, from, to, afterCreatedAt time.Time, afterID string, limit int) ([]*entities.Delivery, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.awaitingStatus(ctx, from, to, afterCreatedAt, afterID, clampLimit(limit))
	return out, wrap(err, "list WhatsApp deliveries awaiting a status")
}

func (s *store) ListDeliveries(ctx context.Context, tenantID string, f entities.Filter) ([]*entities.Delivery, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	f.Limit = clampLimit(f.Limit)
	out, err := t.listDeliveries(ctx, tenantID, f)
	return out, wrap(err, "list WhatsApp deliveries")
}

func (s *store) CountDeliveries(ctx context.Context, tenantID, providerID string, from, to time.Time) (entities.Counts, error) {
	t, err := s.tables()
	if err != nil {
		return entities.Counts{}, err
	}
	c, err := t.countDeliveries(ctx, tenantID, providerID, from, to)
	return c, wrap(err, "count WhatsApp deliveries")
}

// --- inbox ------------------------------------------------------------------

func (s *store) RecordMessage(ctx context.Context, in repositories.InboundMessage) (*entities.Conversation, bool, error) {
	t, err := s.tables()
	if err != nil {
		return nil, false, err
	}
	c, added, err := t.recordMessage(ctx, in)
	return c, added, wrap(err, "record a WhatsApp chat message")
}

func (s *store) ApplyChatStatus(ctx context.Context, tenantID, qontakID string, st entities.Status, errorText string, at time.Time) (*entities.ChatMessage, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	m, err := t.applyChatStatus(ctx, tenantID, qontakID, st, errorText, at)
	return m, wrap(err, "record a WhatsApp chat status")
}

func (s *store) ListConversations(ctx context.Context, tenantID, providerID, query string, limit int, before time.Time) ([]*entities.Conversation, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.listConversations(ctx, tenantID, providerID, query, clampLimit(limit), before)
	return out, wrap(err, "list WhatsApp conversations")
}

func (s *store) SearchChatMessages(ctx context.Context, tenantID, providerID, query string, limit int) ([]*entities.ChatMessage, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.searchChatMessages(ctx, tenantID, providerID, query, clampLimit(limit))
	return out, wrap(err, "search WhatsApp chat messages")
}

func (s *store) GetConversation(ctx context.Context, tenantID, id string) (*entities.Conversation, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	c, err := t.getConversation(ctx, tenantID, id)
	return c, wrap(err, "read a WhatsApp conversation")
}

func (s *store) ListChatMessages(ctx context.Context, tenantID, conversationID string, limit int, before time.Time) ([]*entities.ChatMessage, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.listChatMessages(ctx, tenantID, conversationID, clampLimit(limit), before)
	return out, wrap(err, "list WhatsApp chat messages")
}

func (s *store) MarkConversationRead(ctx context.Context, tenantID, id string) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.markConversationRead(ctx, tenantID, id), "mark a WhatsApp conversation read")
}

func (s *store) Prune(ctx context.Context, before time.Time) (int64, error) {
	t, err := s.tables()
	if err != nil {
		return 0, err
	}
	n, err := t.prune(ctx, before.UnixMilli())
	return n, wrap(err, "prune WhatsApp history")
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
		return "", fmt.Errorf("failed to encrypt a WhatsApp client secret: %w", err)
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
		return "", fmt.Errorf("failed to decrypt a WhatsApp client secret: %w", err)
	}
	return plain, nil
}

// encodeMap stores a string map as JSON, and an empty one as "".
func encodeMap(m map[string]string) (string, error) {
	if len(m) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func newToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("failed to make a claim token: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// RotateSecrets rewrites every stored client secret under the keyring's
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
		return n, fmt.Errorf("WhatsApp provider: %w", err)
	}
	return n, nil
}
