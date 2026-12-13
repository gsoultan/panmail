// Package postgres stores Telegram bots, uploaded media, sends, the delivery
// queue and the inbox, on PostgreSQL or SQLite.
package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/gsoultan/panmail/internal/telegram/entities"
	"github.com/gsoultan/panmail/internal/telegram/repositories"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/panmail/pkg/secrets"
)

// ErrNoEncryptionKey is returned when a bot token would have to be written
// in the clear.
var ErrNoEncryptionKey = errors.New(
	"telegram: a bot token cannot be stored because no data encryption key is configured")

const (
	// maxBots bounds a bot list: a ceiling on a runaway, not a page.
	maxBots = 10_000
	// maxPage bounds every list a caller pages through.
	maxPage = 500
	// rotateBatch is how many rows one paged read holds at a time.
	rotateBatch = 500
	// insertBatch is how many rows one batch round trip inserts.
	insertBatch = 100
)

// pruneMessagesSQL deletes old sends with no delivery left. It is the same
// on both engines.
const pruneMessagesSQL = `DELETE FROM telegram_messages
WHERE created_at < $1
  AND NOT EXISTS (SELECT 1 FROM telegram_deliveries d WHERE d.message_id = telegram_messages.id)`

type store struct {
	conn    db.Connection
	keyring *secrets.Keyring
}

// NewStore builds the store. A nil keyring is accepted for reads of
// everything but tokens; storing a bot then fails with ErrNoEncryptionKey.
func NewStore(conn db.Connection, keyring *secrets.Keyring) repositories.Repository {
	return &store{conn: conn, keyring: keyring}
}

// tgTables is what the store asks of the database. Tokens cross it sealed.
type tgTables interface {
	listBots(ctx context.Context, tenantID string) ([]*entities.Bot, error)
	getBot(ctx context.Context, tenantID, id string) (*entities.Bot, error)
	botByID(ctx context.Context, id string) (*entities.Bot, error)
	createBot(ctx context.Context, b *entities.Bot, sealed string) error
	updateBot(ctx context.Context, b *entities.Bot, sealed string) error
	deleteBot(ctx context.Context, tenantID, id string) (bool, error)
	setBotHealth(ctx context.Context, id string, h entities.Health, since time.Time, note string) error
	setWebhook(ctx context.Context, tenantID, id, hash, baseURL string, at time.Time) error
	rotateBots(ctx context.Context, reseal resealFunc) (int, error)

	createMedia(ctx context.Context, m *entities.Media) error
	getMedia(ctx context.Context, tenantID, id string, withContent bool) (*entities.Media, error)
	setMediaFileID(ctx context.Context, id, fileID string) error

	createMessage(ctx context.Context, m *entities.Message, content string, ds []*entities.Delivery) error
	messageByKey(ctx context.Context, tenantID, key string) (*entities.Message, error)
	getMessage(ctx context.Context, tenantID, id string) (*entities.Message, error)
	setMessageFileID(ctx context.Context, id, fileID string) error
	listMessages(ctx context.Context, tenantID, botID string, limit int, before time.Time) ([]*entities.Message, error)
	deliveriesOf(ctx context.Context, tenantID, messageID string, limit int) ([]*entities.Delivery, error)

	claimDue(ctx context.Context, token string, now, staleBefore int64, limit int) ([]*entities.Delivery, error)
	begin(ctx context.Context, d *entities.Delivery, now int64) (bool, error)
	finish(ctx context.Context, d *entities.Delivery) (bool, error)
	requeue(ctx context.Context, tenantID string, ids []string, now int64) (int, error)

	listDeliveries(ctx context.Context, tenantID string, f entities.Filter) ([]*entities.Delivery, error)
	countDeliveries(ctx context.Context, tenantID, botID string, from, to time.Time) (entities.Counts, error)

	recordMessage(ctx context.Context, chat repositories.ChatInfo, m *entities.ChatMessage) (*entities.Conversation, bool, error)
	editMessage(ctx context.Context, e repositories.Edit) (*entities.ChatMessage, error)
	setMemberStatus(ctx context.Context, chat repositories.ChatInfo, status string, at time.Time) (*entities.Conversation, *entities.Conversation, error)
	moveChat(ctx context.Context, botID, from, to string) error
	listConversations(ctx context.Context, tenantID, botID, query string, limit int, before time.Time) ([]*entities.Conversation, error)
	searchChatMessages(ctx context.Context, tenantID, botID, conversationID, query string, limit int, before time.Time) ([]*entities.ChatMessage, error)
	getConversation(ctx context.Context, tenantID, id string) (*entities.Conversation, error)
	listChatMessages(ctx context.Context, tenantID, conversationID string, limit int, before time.Time) ([]*entities.ChatMessage, error)
	getChatMessage(ctx context.Context, tenantID, id string) (*entities.ChatMessage, error)
	markConversationRead(ctx context.Context, tenantID, id string) error

	prune(ctx context.Context, before, mediaBefore int64) (int64, error)
}

// resealFunc re-seals one stored value under the primary key, reporting
// whether it needed to.
type resealFunc func(tenantID, stored string) (string, bool, error)

var errNotConnected = errors.New("database not connected")

func (s *store) tables() (tgTables, error) {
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
	if errors.Is(err, repositories.ErrIdempotencyKeyTaken) || errors.Is(err, repositories.ErrBotNameTaken) {
		return err
	}
	return fmt.Errorf("failed to %s: %w", what, err)
}

// --- bots -------------------------------------------------------------------

func (s *store) ListBots(ctx context.Context, tenantID string) ([]*entities.Bot, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.listBots(ctx, tenantID)
	if err != nil {
		return nil, wrap(err, "list Telegram bots")
	}
	for _, b := range out {
		b.Token = ""
	}
	return out, nil
}

func (s *store) GetBot(ctx context.Context, tenantID, id string, withToken bool) (*entities.Bot, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	b, err := t.getBot(ctx, tenantID, id)
	if err != nil {
		return nil, wrap(err, "read a Telegram bot")
	}
	return s.open(b, withToken)
}

func (s *store) BotByID(ctx context.Context, id string) (*entities.Bot, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	b, err := t.botByID(ctx, id)
	if err != nil {
		return nil, wrap(err, "read a Telegram bot")
	}
	return s.open(b, true)
}

func (s *store) open(b *entities.Bot, withToken bool) (*entities.Bot, error) {
	if b == nil {
		return nil, nil
	}
	if !withToken {
		b.Token = ""
		return b, nil
	}
	plain, err := s.unseal(b.Token)
	if err != nil {
		return nil, err
	}
	b.Token = plain
	return b, nil
}

func (s *store) CreateBot(ctx context.Context, b *entities.Bot) error {
	sealed, err := s.seal(b.Token)
	if err != nil {
		return err
	}
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.createBot(ctx, b, sealed), "save a Telegram bot")
}

func (s *store) UpdateBot(ctx context.Context, b *entities.Bot) error {
	sealed := ""
	if b.Token != "" {
		var err error
		if sealed, err = s.seal(b.Token); err != nil {
			return err
		}
	}
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.updateBot(ctx, b, sealed), "update a Telegram bot")
}

func (s *store) DeleteBot(ctx context.Context, tenantID, id string) (bool, error) {
	t, err := s.tables()
	if err != nil {
		return false, err
	}
	ok, err := t.deleteBot(ctx, tenantID, id)
	return ok, wrap(err, "delete a Telegram bot")
}

func (s *store) SetBotHealth(ctx context.Context, id string, h entities.Health, since time.Time, note string) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.setBotHealth(ctx, id, h, since, note), "record Telegram bot health")
}

func (s *store) SetWebhook(ctx context.Context, tenantID, id, secretHash, baseURL string, at time.Time) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.setWebhook(ctx, tenantID, id, secretHash, baseURL, at), "record a Telegram webhook")
}

// --- media ------------------------------------------------------------------

func (s *store) CreateMedia(ctx context.Context, m *entities.Media) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.createMedia(ctx, m), "store a Telegram file")
}

func (s *store) GetMedia(ctx context.Context, tenantID, id string, withContent bool) (*entities.Media, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	m, err := t.getMedia(ctx, tenantID, id, withContent)
	return m, wrap(err, "read a Telegram file")
}

func (s *store) SetMediaFileID(ctx context.Context, id, fileID string) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.setMediaFileID(ctx, id, fileID), "record a Telegram file id")
}

// --- sends and deliveries ---------------------------------------------------

func (s *store) CreateMessage(ctx context.Context, m *entities.Message, ds []*entities.Delivery) error {
	content, err := json.Marshal(m.Content)
	if err != nil {
		return err
	}
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.createMessage(ctx, m, string(content), ds), "store a Telegram send")
}

func (s *store) MessageByKey(ctx context.Context, tenantID, key string) (*entities.Message, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	m, err := t.messageByKey(ctx, tenantID, key)
	return m, wrap(err, "read a Telegram send")
}

func (s *store) GetMessage(ctx context.Context, tenantID, id string) (*entities.Message, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	m, err := t.getMessage(ctx, tenantID, id)
	return m, wrap(err, "read a Telegram send")
}

func (s *store) SetMessageFileID(ctx context.Context, id, fileID string) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.setMessageFileID(ctx, id, fileID), "record a Telegram send's file")
}

func (s *store) ListMessages(ctx context.Context, tenantID, botID string, limit int, before time.Time) ([]*entities.Message, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.listMessages(ctx, tenantID, botID, clampLimit(limit), before)
	return out, wrap(err, "list Telegram sends")
}

func (s *store) DeliveriesOf(ctx context.Context, tenantID, messageID string, limit int) ([]*entities.Delivery, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.deliveriesOf(ctx, tenantID, messageID, clampLimit(limit))
	return out, wrap(err, "list a Telegram send's deliveries")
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
	return out, wrap(err, "claim Telegram deliveries")
}

func (s *store) Begin(ctx context.Context, d *entities.Delivery, now time.Time) (bool, error) {
	t, err := s.tables()
	if err != nil {
		return false, err
	}
	ok, err := t.begin(ctx, d, now.UnixMilli())
	return ok, wrap(err, "start a Telegram delivery")
}

func (s *store) Finish(ctx context.Context, d *entities.Delivery) (bool, error) {
	t, err := s.tables()
	if err != nil {
		return false, err
	}
	ok, err := t.finish(ctx, d)
	return ok, wrap(err, "record a Telegram delivery")
}

func (s *store) Requeue(ctx context.Context, tenantID string, ids []string, now time.Time) (int, error) {
	t, err := s.tables()
	if err != nil {
		return 0, err
	}
	n, err := t.requeue(ctx, tenantID, ids, now.UnixMilli())
	return n, wrap(err, "queue Telegram deliveries again")
}

func (s *store) ListDeliveries(ctx context.Context, tenantID string, f entities.Filter) ([]*entities.Delivery, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	f.Limit = clampLimit(f.Limit)
	out, err := t.listDeliveries(ctx, tenantID, f)
	return out, wrap(err, "list Telegram deliveries")
}

func (s *store) CountDeliveries(ctx context.Context, tenantID, botID string, from, to time.Time) (entities.Counts, error) {
	t, err := s.tables()
	if err != nil {
		return entities.Counts{}, err
	}
	c, err := t.countDeliveries(ctx, tenantID, botID, from, to)
	return c, wrap(err, "count Telegram deliveries")
}

// --- inbox ------------------------------------------------------------------

func (s *store) RecordMessage(ctx context.Context, chat repositories.ChatInfo, m *entities.ChatMessage) (*entities.Conversation, bool, error) {
	t, err := s.tables()
	if err != nil {
		return nil, false, err
	}
	c, added, err := t.recordMessage(ctx, chat, m)
	return c, added, wrap(err, "record a Telegram chat message")
}

func (s *store) EditMessage(ctx context.Context, e repositories.Edit) (*entities.ChatMessage, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	m, err := t.editMessage(ctx, e)
	return m, wrap(err, "record a Telegram edit")
}

func (s *store) SetMemberStatus(ctx context.Context, chat repositories.ChatInfo, status string, at time.Time) (*entities.Conversation, *entities.Conversation, error) {
	t, err := s.tables()
	if err != nil {
		return nil, nil, err
	}
	before, after, err := t.setMemberStatus(ctx, chat, status, at)
	return before, after, wrap(err, "record a Telegram chat's member status")
}

func (s *store) MoveChat(ctx context.Context, botID, from, to string) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.moveChat(ctx, botID, from, to), "move a Telegram chat")
}

func (s *store) ListConversations(ctx context.Context, tenantID, botID, query string, limit int, before time.Time) ([]*entities.Conversation, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.listConversations(ctx, tenantID, botID, query, clampLimit(limit), before)
	return out, wrap(err, "list Telegram conversations")
}

func (s *store) SearchChatMessages(ctx context.Context, tenantID, botID, conversationID, query string, limit int, before time.Time) ([]*entities.ChatMessage, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.searchChatMessages(ctx, tenantID, botID, conversationID, query, clampLimit(limit), before)
	return out, wrap(err, "search Telegram chat messages")
}

func (s *store) GetConversation(ctx context.Context, tenantID, id string) (*entities.Conversation, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	c, err := t.getConversation(ctx, tenantID, id)
	return c, wrap(err, "read a Telegram conversation")
}

func (s *store) ListChatMessages(ctx context.Context, tenantID, conversationID string, limit int, before time.Time) ([]*entities.ChatMessage, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	out, err := t.listChatMessages(ctx, tenantID, conversationID, clampLimit(limit), before)
	return out, wrap(err, "list Telegram chat messages")
}

func (s *store) GetChatMessage(ctx context.Context, tenantID, id string) (*entities.ChatMessage, error) {
	t, err := s.tables()
	if err != nil {
		return nil, err
	}
	m, err := t.getChatMessage(ctx, tenantID, id)
	return m, wrap(err, "read a Telegram chat message")
}

func (s *store) MarkConversationRead(ctx context.Context, tenantID, id string) error {
	t, err := s.tables()
	if err != nil {
		return err
	}
	return wrap(t.markConversationRead(ctx, tenantID, id), "mark a Telegram conversation read")
}

func (s *store) Prune(ctx context.Context, before, mediaBefore time.Time) (int64, error) {
	t, err := s.tables()
	if err != nil {
		return 0, err
	}
	n, err := t.prune(ctx, before.UnixMilli(), mediaBefore.UnixMilli())
	return n, wrap(err, "prune Telegram history")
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
		return "", fmt.Errorf("failed to encrypt a Telegram bot token: %w", err)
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
		return "", fmt.Errorf("failed to decrypt a Telegram bot token: %w", err)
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

// RotateSecrets rewrites every stored bot token under the keyring's primary
// key. Values already on it are skipped, so the pass is idempotent.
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
	n, err := t.rotateBots(ctx, reseal)
	if err != nil {
		return n, fmt.Errorf("Telegram bot: %w", err)
	}
	return n, nil
}
