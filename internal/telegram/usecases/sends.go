package usecases

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/telegram/entities"
	"github.com/gsoultan/panmail/internal/telegram/repositories"
)

// Bounds on a send.
const (
	maxRecipients     = 10_000
	maxIdempotencyKey = 200
	maxMetadataKeys   = 20
	maxMetadataValue  = 500
	maxName           = 200
	defaultPageSize   = 50
	maxPageSize       = 500
	// shownDeliveries is how many deliveries a send's answer carries.
	shownDeliveries = 100
)

// Recipient is one chat of a send.
type Recipient struct {
	ChatID string
	Name   string
}

// SendInput is a send as the API receives it.
type SendInput struct {
	BotID          string
	Recipients     []Recipient
	Content        entities.Content
	Name           string
	IdempotencyKey string
	Metadata       map[string]string
}

// SendResult is what SendTelegram answers.
type SendResult struct {
	Message    *entities.Message
	Deliveries []*entities.Delivery
	Duplicate  bool
}

// Sends queues Telegram sends and reports on them.
type Sends struct {
	repo   repositories.Repository
	worker *Worker
	now    func() time.Time
	newID  func() string
	// responses reads what the providers answered; nil reads none.
	responses responses.Reader
}

// SetResponses gives the usecase where to read what the providers answered.
func (u *Sends) SetResponses(r responses.Reader) { u.responses = r }

// Responses are what the provider answered to a send, by delivery id.
func (u *Sends) Responses(ctx context.Context, tenantID, messageID string) []responses.Response {
	return responses.ForDetails(ctx, u.responses, tenantID, messageID)
}

// NewSends builds the usecase. worker may be nil; the queue is then sent
// by whichever instance runs one.
func NewSends(repo repositories.Repository, worker *Worker) *Sends {
	return &Sends{repo: repo, worker: worker, now: time.Now, newID: func() string { return uuid.New().String() }}
}

func checkMetadata(m map[string]string) error {
	if len(m) > maxMetadataKeys {
		return invalid("metadata may hold at most %d keys", maxMetadataKeys)
	}
	for k, v := range m {
		if k == "" || len(k) > 100 || len(v) > maxMetadataValue {
			return invalid("metadata keys are 1 to 100 bytes and values at most %d", maxMetadataValue)
		}
	}
	return nil
}

func (in *SendInput) check() error {
	in.Name = strings.TrimSpace(in.Name)
	switch {
	case len(in.Recipients) == 0:
		return invalid("give at least one recipient")
	case len(in.Recipients) > maxRecipients:
		return invalid("a send takes at most %d recipients", maxRecipients)
	case utf8.RuneCountInString(in.Name) > maxName:
		return invalid("name must be at most %d characters", maxName)
	case len(in.IdempotencyKey) > maxIdempotencyKey:
		return invalid("idempotency_key must be at most %d bytes", maxIdempotencyKey)
	case strings.HasPrefix(in.IdempotencyKey, "auto:"):
		return invalid("idempotency_key cannot start with auto:")
	}
	if err := checkMetadata(in.Metadata); err != nil {
		return err
	}
	if err := checkContent(&in.Content); err != nil {
		return err
	}
	seen := make(map[string]struct{}, len(in.Recipients))
	for i := range in.Recipients {
		r := &in.Recipients[i]
		id, err := checkChatID(r.ChatID)
		if err != nil {
			return err
		}
		if _, dup := seen[strings.ToLower(id)]; dup {
			return invalid("chat %s is listed twice", id)
		}
		seen[strings.ToLower(id)] = struct{}{}
		r.ChatID = id
		r.Name = strings.TrimSpace(r.Name)
		if utf8.RuneCountInString(r.Name) > maxName || strings.ContainsAny(r.Name, "\n\r") {
			return invalid("a recipient's name must be one line of at most %d characters", maxName)
		}
	}
	return nil
}

// requestHash identifies what was asked, so a repeated idempotency key can
// be told apart from a reused one.
func requestHash(in *SendInput) string {
	raw, _ := json.Marshal(in)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Send stores a send and its deliveries; the worker sends them.
func (u *Sends) Send(ctx context.Context, tenantID string, in SendInput) (*SendResult, error) {
	b, err := u.repo.GetBot(ctx, tenantID, in.BotID, false)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, ErrBotNotFound
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	hash := requestHash(&in)
	if in.IdempotencyKey != "" {
		if res, err := u.replay(ctx, tenantID, in.IdempotencyKey, hash); res != nil || err != nil {
			return res, err
		}
	}
	now := u.now().UTC()
	m := &entities.Message{
		ID: u.newID(), TenantID: tenantID, BotID: b.ID,
		IdempotencyKey: in.IdempotencyKey, RequestHash: hash, Name: in.Name,
		Content: in.Content, Recipients: len(in.Recipients),
		Metadata: in.Metadata, CreatedAt: now, UpdatedAt: now,
	}
	if in.Content.MediaID != "" {
		md, err := u.repo.GetMedia(ctx, tenantID, in.Content.MediaID, false)
		if err != nil {
			return nil, err
		}
		if md == nil || md.BotID != b.ID {
			return nil, ErrMediaNotFound
		}
		if in.Content.Type == "photo" && md.Size > maxPhoto {
			return nil, invalid("a photo is at most %d MB; send the file as a document", maxPhoto>>20)
		}
		m.FileName, m.FileID = md.FileName, md.FileID
	}
	if m.IdempotencyKey == "" {
		// The unique index wants a value; the id is one nobody can repeat.
		m.IdempotencyKey = "auto:" + m.ID
	}
	ds := make([]*entities.Delivery, len(in.Recipients))
	for i, r := range in.Recipients {
		ds[i] = &entities.Delivery{
			ID: u.newID(), TenantID: tenantID, MessageID: m.ID, BotID: b.ID,
			ChatID: r.ChatID, ChatName: r.Name, Outcome: entities.OutcomeQueued,
			NextAttemptAt: now, CreatedAt: now, UpdatedAt: now,
		}
	}
	if err := u.repo.CreateMessage(ctx, m, ds); err != nil {
		if errors.Is(err, repositories.ErrIdempotencyKeyTaken) {
			if res, err := u.replay(ctx, tenantID, in.IdempotencyKey, hash); res != nil || err != nil {
				return res, err
			}
		}
		return nil, err
	}
	if u.worker != nil {
		u.worker.Trigger()
	}
	hideAutoKey(m)
	return &SendResult{Message: m, Deliveries: ds[:min(len(ds), shownDeliveries)]}, nil
}

func hideAutoKey(m *entities.Message) {
	if strings.HasPrefix(m.IdempotencyKey, "auto:") {
		m.IdempotencyKey = ""
	}
}

// replay answers a repeated idempotency key with the first send.
func (u *Sends) replay(ctx context.Context, tenantID, key, hash string) (*SendResult, error) {
	m, err := u.repo.MessageByKey(ctx, tenantID, key)
	if err != nil || m == nil {
		return nil, err
	}
	if m.RequestHash != hash {
		return nil, ErrIdempotencyConflict
	}
	ds, err := u.repo.DeliveriesOf(ctx, tenantID, m.ID, shownDeliveries)
	if err != nil {
		return nil, err
	}
	return &SendResult{Message: m, Deliveries: ds, Duplicate: true}, nil
}

// Get returns a send with its first deliveries.
func (u *Sends) Get(ctx context.Context, tenantID, id string) (*entities.Message, []*entities.Delivery, error) {
	m, err := u.repo.GetMessage(ctx, tenantID, id)
	if err != nil {
		return nil, nil, err
	}
	if m == nil {
		return nil, nil, ErrMessageNotFound
	}
	ds, err := u.repo.DeliveriesOf(ctx, tenantID, id, shownDeliveries)
	if err != nil {
		return nil, nil, err
	}
	hideAutoKey(m)
	return m, ds, nil
}

func pageSize(n int) (int, error) {
	n = cmp.Or(n, defaultPageSize)
	if n < 1 || n > maxPageSize {
		return 0, invalid("page_size must be between 1 and %d", maxPageSize)
	}
	return n, nil
}

// Messages lists sends newest first.
func (u *Sends) Messages(ctx context.Context, tenantID, botID string, size int, before time.Time) ([]*entities.Message, error) {
	n, err := pageSize(size)
	if err != nil {
		return nil, err
	}
	ms, err := u.repo.ListMessages(ctx, tenantID, botID, n, before)
	for _, m := range ms {
		hideAutoKey(m)
	}
	return ms, err
}

// DeliveryQuery filters a delivery list.
type DeliveryQuery struct {
	entities.Filter
	PageToken string
}

// Deliveries lists deliveries newest first, a page at a time.
func (u *Sends) Deliveries(ctx context.Context, tenantID string, q DeliveryQuery) ([]*entities.Delivery, string, error) {
	n, err := pageSize(q.Limit)
	if err != nil {
		return nil, "", err
	}
	f := q.Filter
	f.Limit = n
	f.ChatID = strings.TrimSpace(f.ChatID)
	if q.PageToken != "" {
		at, id, ok := decodeCursor(q.PageToken)
		if !ok {
			return nil, "", invalid("page_token is not one this server issued")
		}
		f.BeforeCreatedAt, f.BeforeID = at, id
	}
	ds, err := u.repo.ListDeliveries(ctx, tenantID, f)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(ds) == n {
		last := ds[len(ds)-1]
		next = encodeCursor(last.CreatedAt, last.ID)
	}
	return ds, next, nil
}

func encodeCursor(at time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(at.UnixMilli(), 10) + "|" + id))
}

func decodeCursor(s string) (time.Time, string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return time.Time{}, "", false
	}
	ms, id, ok := strings.Cut(string(raw), "|")
	n, err := strconv.ParseInt(ms, 10, 64)
	if !ok || err != nil || id == "" {
		return time.Time{}, "", false
	}
	return time.UnixMilli(n).UTC(), id, true
}

// Retry queues failed deliveries again.
func (u *Sends) Retry(ctx context.Context, tenantID string, ids []string) (int, error) {
	if len(ids) == 0 || len(ids) > maxPageSize {
		return 0, invalid("give 1 to %d delivery ids", maxPageSize)
	}
	n, err := u.repo.Requeue(ctx, tenantID, ids, u.now().UTC())
	if err == nil && n > 0 && u.worker != nil {
		u.worker.Trigger()
	}
	return n, err
}

// Report counts deliveries created, and messages received, in [from, to).
func (u *Sends) Report(ctx context.Context, tenantID, botID string, from, to time.Time) (entities.Counts, error) {
	if !from.IsZero() && !to.IsZero() && !from.Before(to) {
		return entities.Counts{}, invalid("from must be before to")
	}
	return u.repo.CountDeliveries(ctx, tenantID, botID, from, to)
}
