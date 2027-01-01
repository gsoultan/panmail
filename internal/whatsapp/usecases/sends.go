package usecases

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	qontak "github.com/gsoultan/qontak-sdk"

	"github.com/gsoultan/panmail/internal/responses"
	"github.com/gsoultan/panmail/internal/whatsapp/channels"
	"github.com/gsoultan/panmail/internal/whatsapp/entities"
	"github.com/gsoultan/panmail/internal/whatsapp/repositories"
)

// Bounds on a send.
const (
	maxRecipients     = qontak.MaxContactListRows
	maxIdempotencyKey = 200
	maxMetadataKeys   = 20
	maxMetadataValue  = 500
	maxValue          = 1024
	maxName           = 200
	maxHeaderParams   = 5
	maxButtons        = 10
	maxSendAhead      = 30 * 24 * time.Hour
	defaultPageSize   = 50
	maxPageSize       = 500
	// shownDeliveries is how many deliveries a send's answer carries.
	shownDeliveries = 100
)

var headerFormats = []string{"DOCUMENT", "IMAGE", "VIDEO", "TEXT"}

// Recipient is one number of a send.
type Recipient struct {
	Number string
	Name   string
	// Values fill {{1}}, {{2}}, ... in order.
	Values []string
}

// SendInput is a send as the API receives it.
type SendInput struct {
	ProviderID     string
	TemplateID     string
	Language       string
	Name           string
	Mode           entities.Mode
	Recipients     []Recipient
	HeaderFormat   string
	HeaderParams   []channels.KeyValue
	Buttons        []channels.Button
	SendAt         time.Time
	IdempotencyKey string
	Metadata       map[string]string
}

// SendResult is what SendWhatsApp answers.
type SendResult struct {
	Message    *entities.Message
	Deliveries []*entities.Delivery
	Duplicate  bool
}

// extras are a send's header and buttons, the same for every recipient,
// stored on the message as JSON.
type extras struct {
	Header  *channels.Header  `json:"header,omitempty"`
	Buttons []channels.Button `json:"buttons,omitempty"`
}

// Sends queues WhatsApp sends and reports on them.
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

// NewSends builds the usecase.
func NewSends(repo repositories.Repository, worker *Worker) *Sends {
	return &Sends{repo: repo, worker: worker, now: time.Now, newID: func() string { return uuid.New().String() }}
}

// hostHeaderMedia moves a media header's file to the provider's own storage
// when the provider sends only from there (Qontak), and points the header
// at the stored copy. The request hash is taken before, so a repeat of the
// send is still recognised as one.
func (u *Sends) hostHeaderMedia(ctx context.Context, tenantID string, p *entities.Provider, in *SendInput) error {
	if u.worker == nil || u.worker.gateway == nil || p.Kind.Or0() != entities.KindQontak {
		return nil
	}
	switch in.HeaderFormat {
	case "DOCUMENT", "IMAGE", "VIDEO":
	default:
		return nil
	}
	at, fileName := -1, ""
	for i, kv := range in.HeaderParams {
		switch kv.Key {
		case "url":
			at = i
		case "filename":
			fileName = kv.Value
		}
	}
	if at < 0 {
		return nil
	}
	full, err := u.repo.GetProvider(ctx, tenantID, p.ID, true)
	if err != nil {
		return err
	}
	if full == nil {
		return ErrProviderNotFound
	}
	d, err := u.worker.gateway.Driver(full)
	if err != nil {
		return err
	}
	hosted, err := u.worker.gateway.rehost(ctx, full.Kind, d, in.HeaderParams[at].Value, fileName)
	if err != nil {
		return err
	}
	params := slices.Clone(in.HeaderParams)
	params[at].Value = hosted
	in.HeaderParams = params
	return nil
}

// checkValue applies WhatsApp's rule for a template value: no line breaks
// or tabs, and not more than four spaces in a row.
func checkValue(v string) error {
	switch {
	case strings.TrimSpace(v) == "":
		return invalid("a template value cannot be empty")
	case utf8.RuneCountInString(v) > maxValue || !utf8.ValidString(v):
		return invalid("a template value must be at most %d characters", maxValue)
	case strings.ContainsAny(v, "\n\r\t") || strings.Contains(v, "     "):
		return invalid("WhatsApp refuses template values with line breaks, tabs or more than four spaces in a row")
	}
	return nil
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

// check validates in against the template and normalises its numbers.
func (in *SendInput) check(t *entities.Template, now time.Time) error {
	in.Name = strings.TrimSpace(in.Name)
	in.HeaderFormat = strings.ToUpper(strings.TrimSpace(in.HeaderFormat))
	in.Mode = cmp.Or(in.Mode, entities.ModeDirect)
	in.Language = cmp.Or(strings.TrimSpace(in.Language), t.Language)
	switch {
	case in.Mode != entities.ModeDirect && in.Mode != entities.ModeBulk:
		return invalid("mode must be DIRECT or BULK")
	case len(in.Recipients) == 0:
		return invalid("give at least one recipient")
	case len(in.Recipients) > maxRecipients:
		return invalid("a send takes at most %d recipients", maxRecipients)
	case utf8.RuneCountInString(in.Name) > maxName:
		return invalid("name must be at most %d characters", maxName)
	case len(in.IdempotencyKey) > maxIdempotencyKey:
		return invalid("idempotency_key must be at most %d bytes", maxIdempotencyKey)
	case in.HeaderFormat != "" && !slices.Contains(headerFormats, in.HeaderFormat):
		return invalid("header_format must be one of %s", strings.Join(headerFormats, ", "))
	case in.HeaderFormat == "" && len(in.HeaderParams) > 0:
		return invalid("header_params need a header_format")
	case len(in.HeaderParams) > maxHeaderParams || len(in.Buttons) > maxButtons:
		return invalid("at most %d header parameters and %d buttons", maxHeaderParams, maxButtons)
	case !in.SendAt.IsZero() && in.Mode != entities.ModeBulk:
		return invalid("send_at is for bulk sends; a direct send goes now")
	case !in.SendAt.IsZero() && (in.SendAt.Before(now) || in.SendAt.After(now.Add(maxSendAhead))):
		return invalid("send_at must be in the next 30 days")
	}
	if !t.Approved() {
		return invalid("template %s is %s; only an approved template can be sent", t.Name, cmp.Or(t.Status, "not approved"))
	}
	if err := checkMetadata(in.Metadata); err != nil {
		return err
	}
	for _, kv := range in.HeaderParams {
		if kv.Key == "" || len(kv.Value) > 2048 {
			return invalid("a header parameter needs a key and a value of at most 2048 bytes")
		}
	}
	seen := make(map[string]struct{}, len(in.Recipients))
	for i := range in.Recipients {
		r := &in.Recipients[i]
		n, err := normaliseNumber(r.Number)
		if err != nil {
			return err
		}
		if _, dup := seen[n]; dup {
			return invalid("%s is listed twice", n)
		}
		seen[n] = struct{}{}
		r.Number = n
		r.Name = strings.TrimSpace(r.Name)
		if utf8.RuneCountInString(r.Name) > maxName || strings.ContainsAny(r.Name, "\n\r") {
			return invalid("a recipient's name must be one line of at most %d characters", maxName)
		}
		if len(r.Values) != t.Variables {
			return invalid("template %s takes %d values; %s has %d", t.Name, t.Variables, n, len(r.Values))
		}
		for _, v := range r.Values {
			if err := checkValue(v); err != nil {
				return err
			}
		}
	}
	return nil
}

// requestHash identifies what was asked, so a repeated idempotency key can
// be told apart from a reused one.
func requestHash(in *SendInput) string {
	raw, _ := json.Marshal(struct {
		*SendInput
		SendAt int64
	}{in, in.SendAt.UnixMilli()})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// Send stores a send and its deliveries; the worker sends them.
func (u *Sends) Send(ctx context.Context, tenantID string, in SendInput) (*SendResult, error) {
	p, err := u.repo.GetProvider(ctx, tenantID, in.ProviderID, false)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, ErrProviderNotFound
	}
	t, err := u.repo.GetTemplate(ctx, tenantID, p.ID, in.TemplateID)
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, ErrTemplateNotFound
	}
	now := u.now().UTC()
	if err := in.check(t, now); err != nil {
		return nil, err
	}
	switch kind := p.Kind.Or0(); {
	case in.Mode == entities.ModeBulk && kind != entities.KindQontak:
		return nil, invalid("a broadcast to a contact list goes through Qontak only; send %s numbers directly", kind.Label())
	case kind == entities.KindTwilio && (len(in.HeaderParams) > 0 || len(in.Buttons) > 0):
		return nil, invalid("Twilio templates here take body values only, not header parameters or button values")
	}
	hash := requestHash(&in)
	if in.IdempotencyKey != "" {
		if res, err := u.replay(ctx, tenantID, in.IdempotencyKey, hash); res != nil || err != nil {
			return res, err
		}
	}

	if err := u.hostHeaderMedia(ctx, tenantID, p, &in); err != nil {
		return nil, err
	}
	ex := extras{Buttons: in.Buttons}
	if in.HeaderFormat != "" {
		ex.Header = &channels.Header{Format: in.HeaderFormat, Params: in.HeaderParams}
		if ex.Header.Params == nil {
			ex.Header.Params = []channels.KeyValue{}
		}
	}
	exJSON, err := json.Marshal(ex)
	if err != nil {
		return nil, err
	}
	m := &entities.Message{
		ID: u.newID(), TenantID: tenantID, ProviderID: p.ID,
		IdempotencyKey: in.IdempotencyKey, RequestHash: hash, Name: in.Name,
		Mode: in.Mode, TemplateID: t.ID, TemplateName: t.Name, Language: in.Language,
		Recipients: len(in.Recipients), BulkParams: string(exJSON), SendAt: in.SendAt,
		Metadata: in.Metadata, CreatedAt: now, UpdatedAt: now,
	}
	if m.IdempotencyKey == "" {
		// The unique index wants a value; the id is one nobody can repeat.
		m.IdempotencyKey = "auto:" + m.ID
	}
	if in.Mode == entities.ModeBulk {
		m.BulkState, m.NextCheckAt = entities.BulkUpload, now
	}
	ds := make([]*entities.Delivery, len(in.Recipients))
	for i, r := range in.Recipients {
		params := make(map[string]string, len(r.Values))
		for j, v := range r.Values {
			params[strconv.Itoa(j+1)] = v
		}
		if len(params) == 0 {
			// Params mark a delivery that can still be sent; keep one.
			params["_"] = ""
		}
		d := &entities.Delivery{
			ID: u.newID(), TenantID: tenantID, MessageID: m.ID, ProviderID: p.ID,
			ToNumber: r.Number, ToName: r.Name, Params: params,
			Outcome: entities.OutcomeQueued, CreatedAt: now, UpdatedAt: now,
		}
		if in.Mode == entities.ModeDirect {
			d.NextAttemptAt = now
		}
		ds[i] = d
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
	if m.IdempotencyKey != in.IdempotencyKey {
		m.IdempotencyKey = ""
	}
	return &SendResult{Message: m, Deliveries: ds[:min(len(ds), shownDeliveries)]}, nil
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
	if strings.HasPrefix(m.IdempotencyKey, "auto:") {
		m.IdempotencyKey = ""
	}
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
func (u *Sends) Messages(ctx context.Context, tenantID, providerID string, size int, before time.Time) ([]*entities.Message, error) {
	n, err := pageSize(size)
	if err != nil {
		return nil, err
	}
	ms, err := u.repo.ListMessages(ctx, tenantID, providerID, n, before)
	for _, m := range ms {
		if strings.HasPrefix(m.IdempotencyKey, "auto:") {
			m.IdempotencyKey = ""
		}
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
	if q.PageToken != "" {
		at, id, ok := decodeCursor(q.PageToken)
		if !ok {
			return nil, "", invalid("page_token is not one this server issued")
		}
		f.BeforeCreatedAt, f.BeforeID = at, id
	}
	if f.Number != "" {
		f.Number = Digits(f.Number)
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

// Retry queues failed direct deliveries again.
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

// Report counts deliveries created in [from, to).
func (u *Sends) Report(ctx context.Context, tenantID, providerID string, from, to time.Time) (entities.Counts, error) {
	if !from.IsZero() && !to.IsZero() && !from.Before(to) {
		return entities.Counts{}, invalid("from must be before to")
	}
	return u.repo.CountDeliveries(ctx, tenantID, providerID, from, to)
}
