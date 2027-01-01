package usecases

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/gsoultan/panmail/internal/push/entities"
	"github.com/gsoultan/panmail/internal/push/fcm"
	"github.com/gsoultan/panmail/internal/push/repositories"
	"github.com/gsoultan/panmail/internal/push/stats"
	"github.com/gsoultan/panmail/internal/responses"
)

// Bounds on a send.
const (
	maxIdempotencyKey = 200
	maxRecipientID    = 200
	maxMetadataKeys   = 20
	maxMetadataValue  = 500
	validateParallel  = 16
	defaultPageSize   = 50
	maxPageSize       = 500
	maxReportDays     = 400
)

// Device is one device token and the platform the caller says it is on.
type Device struct {
	Token    string
	Platform entities.Platform
}

// SendInput is a push as the API receives it.
type SendInput struct {
	ProviderID     string
	IdempotencyKey string
	RecipientID    string
	Devices        []Device
	Topic          string
	Condition      string
	Content        fcm.Content
	Metadata       map[string]string
}

// SendResult is what SendPush answers.
type SendResult struct {
	Message    *entities.Message
	Deliveries []*entities.Delivery
	Duplicate  bool
}

// target is one address a push goes to.
type target struct {
	kind     entities.TargetKind
	value    string
	platform entities.Platform
}

// Pushes sends pushes and reports on them.
type Pushes struct {
	repo   repositories.Repository
	worker *Worker
	sender Sender
	now    func() time.Time
	newID  func() string
	// responses reads what the providers answered; nil reads none.
	responses responses.Reader
}

// SetResponses gives the usecase where to read what the providers answered.
func (u *Pushes) SetResponses(r responses.Reader) { u.responses = r }

// Responses are what the provider answered to a send, by delivery id.
func (u *Pushes) Responses(ctx context.Context, tenantID, messageID string) []responses.Response {
	return responses.ForDetails(ctx, u.responses, tenantID, messageID)
}

// NewPushes builds the usecase.
func NewPushes(repo repositories.Repository, worker *Worker, sender Sender) *Pushes {
	return &Pushes{repo: repo, worker: worker, sender: sender, now: time.Now, newID: func() string { return uuid.New().String() }}
}

// prepare checks a send, and renders its payload once for every target.
func (u *Pushes) prepare(ctx context.Context, tenantID string, in *SendInput) (*entities.Provider, []byte, []target, error) {
	if utf8.RuneCountInString(in.RecipientID) > maxRecipientID {
		return nil, nil, nil, invalid("recipient_id must be at most %d characters", maxRecipientID)
	}
	if len(in.Metadata) > maxMetadataKeys {
		return nil, nil, nil, invalid("metadata may hold at most %d keys", maxMetadataKeys)
	}
	for k, v := range in.Metadata {
		if k == "" || len(k) > 100 || len(v) > maxMetadataValue || !utf8.ValidString(k) || !utf8.ValidString(v) {
			return nil, nil, nil, invalid("metadata keys must be 1-100 bytes and values at most %d bytes of UTF-8", maxMetadataValue)
		}
	}

	var ts []target
	kinds := 0
	if len(in.Devices) > 0 {
		kinds++
		if len(in.Devices) > fcm.MaxDevices {
			return nil, nil, nil, invalidErr(fcm.ErrTooManyDevices)
		}
		seen := make(map[string]struct{}, len(in.Devices))
		for _, d := range in.Devices {
			if err := fcm.ValidateTarget(entities.TargetToken, d.Token); err != nil {
				return nil, nil, nil, invalidErr(err)
			}
			if _, dup := seen[d.Token]; dup {
				continue
			}
			seen[d.Token] = struct{}{}
			ts = append(ts, target{kind: entities.TargetToken, value: d.Token, platform: d.Platform})
		}
	}
	if in.Topic != "" {
		kinds++
		topic := strings.TrimPrefix(in.Topic, "/topics/")
		if err := fcm.ValidateTarget(entities.TargetTopic, topic); err != nil {
			return nil, nil, nil, invalidErr(err)
		}
		ts = append(ts, target{kind: entities.TargetTopic, value: topic})
	}
	if in.Condition != "" {
		kinds++
		if err := fcm.ValidateTarget(entities.TargetCondition, in.Condition); err != nil {
			return nil, nil, nil, invalidErr(err)
		}
		ts = append(ts, target{kind: entities.TargetCondition, value: in.Condition})
	}
	if kinds != 1 {
		return nil, nil, nil, invalid("give exactly one of devices, topic or condition")
	}

	if in.ProviderID == "" {
		return nil, nil, nil, invalid("provider_id is required")
	}
	p, err := u.repo.GetProvider(ctx, tenantID, in.ProviderID, true)
	if err != nil {
		return nil, nil, nil, err
	}
	if p == nil {
		return nil, nil, nil, ErrProviderNotFound
	}

	c := in.Content
	if c.TTLSeconds == 0 {
		c.TTLSeconds = p.TTLSeconds
	}
	if c.AndroidPriority == "" {
		c.AndroidPriority = p.AndroidPriority
	}
	payload, err := fcm.Build(c)
	if err != nil {
		return nil, nil, nil, invalidErr(err)
	}
	for _, t := range ts {
		if !fcm.Fits(payload, t.value) {
			return nil, nil, nil, invalidErr(fcm.ErrTooLarge)
		}
	}
	return p, payload, ts, nil
}

// requestHash fingerprints what a send asks for, to tell a retry of the same
// request from a different request reusing its key.
func requestHash(in *SendInput, payload []byte, ts []target) string {
	h := sha256.New()
	h.Write([]byte(in.ProviderID))
	h.Write([]byte{0})
	h.Write([]byte(in.RecipientID))
	h.Write([]byte{0})
	h.Write(payload)
	for _, t := range ts {
		h.Write([]byte{0, byte(t.kind), byte(t.platform)})
		h.Write([]byte(t.value))
	}
	for _, k := range fcm.SortedKeys(in.Metadata) {
		h.Write([]byte{0})
		h.Write([]byte(k))
		h.Write([]byte{'='})
		h.Write([]byte(in.Metadata[k]))
	}
	sum := h.Sum(nil)
	return hex.EncodeToString(sum[:16])
}

// Send queues a push: one delivery per target. A token already known to be
// dead is not queued; its delivery is recorded as INVALID_TOKEN at once, and
// FCM is not called for it.
func (u *Pushes) Send(ctx context.Context, tenantID string, in *SendInput) (*SendResult, error) {
	in.IdempotencyKey = strings.TrimSpace(in.IdempotencyKey)
	if in.IdempotencyKey == "" || len(in.IdempotencyKey) > maxIdempotencyKey {
		return nil, invalid("idempotency_key is required, at most %d bytes", maxIdempotencyKey)
	}
	_, payload, ts, err := u.prepare(ctx, tenantID, in)
	if err != nil {
		return nil, err
	}
	hash := requestHash(in, payload, ts)

	if prev, err := u.duplicate(ctx, tenantID, in.IdempotencyKey, hash); prev != nil || err != nil {
		return prev, err
	}

	now := u.now().UTC()
	m := &entities.Message{
		ID: u.newID(), TenantID: tenantID, ProviderID: in.ProviderID,
		IdempotencyKey: in.IdempotencyKey, RequestHash: hash, RecipientID: in.RecipientID,
		TargetKind: ts[0].kind, Payload: payload, Metadata: in.Metadata, CreatedAt: now,
	}
	ds := make([]*entities.Delivery, len(ts))
	queued := 0
	for i, t := range ts {
		d := &entities.Delivery{
			ID: u.newID(), TenantID: tenantID, MessageID: m.ID, ProviderID: in.ProviderID,
			RecipientID: in.RecipientID, TargetKind: t.kind, Target: t.value,
			TargetHash: entities.HashTarget(t.value), TargetDisplay: entities.DisplayTarget(t.kind, t.value),
			Platform: t.platform, Outcome: entities.OutcomeQueued, NextAttemptAt: now,
			CreatedAt: now, UpdatedAt: now,
		}
		if t.kind == entities.TargetToken && u.worker != nil && u.worker.KnownInvalid(ctx, tenantID, d.TargetHash) {
			d.Outcome = entities.OutcomeInvalidToken
			d.ErrorCode = entities.CodeKnownInvalid
			d.SkippedKnownInvalid = true
			d.Target = ""
		} else {
			queued++
		}
		ds[i] = d
	}

	if err := u.repo.CreateMessage(ctx, m, ds); err != nil {
		if errors.Is(err, repositories.ErrIdempotencyKeyTaken) {
			// Another request with this key won the race.
			if prev, err := u.duplicate(ctx, tenantID, in.IdempotencyKey, hash); prev != nil || err != nil {
				return prev, err
			}
		}
		return nil, err
	}
	if u.worker != nil {
		for _, d := range ds {
			if d.SkippedKnownInvalid {
				u.worker.counters.Add(tenantID, d.ProviderID, d.Outcome, d.ErrorCode, d.Platform)
			}
		}
		if queued > 0 {
			u.worker.Trigger()
		}
	}
	for _, d := range ds {
		d.Target = ""
	}
	return &SendResult{Message: m, Deliveries: ds}, nil
}

// duplicate answers a send whose key is taken: with the first send's
// result when it asked for the same thing, with ErrIdempotencyConflict when
// not, and with nothing when the key is free.
func (u *Pushes) duplicate(ctx context.Context, tenantID, key, hash string) (*SendResult, error) {
	prev, err := u.repo.MessageByKey(ctx, tenantID, key)
	if err != nil || prev == nil {
		return nil, err
	}
	if prev.RequestHash != hash {
		return nil, ErrIdempotencyConflict
	}
	ds, err := u.repo.DeliveriesOf(ctx, tenantID, prev.ID)
	if err != nil {
		return nil, err
	}
	for _, d := range ds {
		d.Target = ""
	}
	return &SendResult{Message: prev, Deliveries: ds, Duplicate: true}, nil
}

// Validate asks FCM to check a push for every target without delivering it.
// Nothing is stored but the dead tokens FCM reports.
func (u *Pushes) Validate(ctx context.Context, tenantID string, in *SendInput) ([]*entities.Delivery, error) {
	p, payload, ts, err := u.prepare(ctx, tenantID, in)
	if err != nil {
		return nil, err
	}
	tmpl := fcm.NewTemplate(ts[0].kind, payload)
	now := u.now().UTC()
	out := make([]*entities.Delivery, len(ts))

	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(validateParallel, len(ts)) {
		wg.Go(func() {
			for {
				i := int(next.Add(1) - 1)
				if i >= len(ts) || ctx.Err() != nil {
					return
				}
				out[i] = u.validateOne(ctx, tenantID, p, tmpl, ts[i], now)
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (u *Pushes) validateOne(ctx context.Context, tenantID string, p *entities.Provider, tmpl fcm.Template, t target, now time.Time) *entities.Delivery {
	d := &entities.Delivery{
		ProviderID: p.ID, TargetKind: t.kind, TargetHash: entities.HashTarget(t.value),
		TargetDisplay: entities.DisplayTarget(t.kind, t.value), Platform: t.platform,
		CreatedAt: now, UpdatedAt: now,
	}
	if t.kind == entities.TargetToken && u.worker != nil && u.worker.KnownInvalid(ctx, tenantID, d.TargetHash) {
		d.Outcome, d.ErrorCode, d.SkippedKnownInvalid = entities.OutcomeInvalidToken, entities.CodeKnownInvalid, true
		return d
	}
	if u.worker != nil && !u.worker.wait(ctx, p) {
		d.Outcome, d.ErrorCode = entities.OutcomeRetrying, entities.CodeNetwork
		return d
	}
	buf := fcm.GetBuffer()
	body := tmpl.Append((*buf)[:0], t.value, true)
	r := u.sender.Send(ctx, p, body)
	*buf = body[:0]
	fcm.PutBuffer(buf)

	d.Attempts = 1
	d.Outcome, d.ErrorCode = r.Verdict.Outcome, r.Verdict.Code
	d.HTTPStatus, d.ErrorText, d.FCMMessageID = r.HTTPStatus, r.ErrorText, r.FCMMessageID
	if d.Outcome == entities.OutcomeInvalidToken && u.worker != nil {
		u.worker.RecordInvalid(ctx, tenantID, p.ID, d.TargetHash, d.ErrorCode)
	}
	return d
}

// Message returns one message and its deliveries.
func (u *Pushes) Message(ctx context.Context, tenantID, id string) (*entities.Message, []*entities.Delivery, error) {
	m, err := u.repo.GetMessage(ctx, tenantID, id)
	if err != nil {
		return nil, nil, err
	}
	if m == nil {
		return nil, nil, ErrMessageNotFound
	}
	ds, err := u.repo.DeliveriesOf(ctx, tenantID, id)
	if err != nil {
		return nil, nil, err
	}
	for _, d := range ds {
		d.Target = ""
	}
	return m, ds, nil
}

// ListQuery narrows a delivery listing as the API asks.
type ListQuery struct {
	Filter entities.Filter
	// Query is free text: a device token, a message id, or a recipient id.
	Query     string
	PageToken string
}

// Deliveries lists deliveries newest first, a page at a time.
func (u *Pushes) Deliveries(ctx context.Context, tenantID string, q ListQuery) ([]*entities.Delivery, string, error) {
	f := q.Filter
	f.PageSize = cmp.Or(f.PageSize, defaultPageSize)
	if f.PageSize < 1 || f.PageSize > maxPageSize {
		return nil, "", invalid("page_size must be between 1 and %d", maxPageSize)
	}
	if q.PageToken != "" {
		at, id, ok := decodeCursor(q.PageToken)
		if !ok {
			return nil, "", invalid("page_token is not one this server issued")
		}
		f.AfterCreatedAt, f.AfterID = at, id
	}
	if s := strings.TrimSpace(q.Query); s != "" {
		switch {
		case uuid.Validate(s) == nil:
			f.MessageID = s
		case len(s) > 40 && fcm.ValidToken(s):
			h := entities.HashTarget(s)
			f.TargetHash = &h
		default:
			f.RecipientID = s
		}
	}
	ds, err := u.repo.ListDeliveries(ctx, tenantID, f)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(ds) == f.PageSize {
		last := ds[len(ds)-1]
		next = encodeCursor(last.CreatedAt.UnixMilli(), last.ID)
	}
	for _, d := range ds {
		d.Target = ""
	}
	return ds, next, nil
}

func encodeCursor(at int64, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(at, 10) + "|" + id))
}

func decodeCursor(s string) (int64, string, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return 0, "", false
	}
	at, id, ok := strings.Cut(string(raw), "|")
	if !ok {
		return 0, "", false
	}
	n, err := strconv.ParseInt(at, 10, 64)
	if err != nil || uuid.Validate(id) != nil {
		return 0, "", false
	}
	return n, id, true
}

// Report is the delivery report for a period.
type Report struct {
	Attempts, Accepted, InvalidTokens, Failed, Retrying, QueuedNow int64
	Days                                                           []ReportDay
	Errors                                                         []ErrorBucket
}

// ReportDay is one day of the report.
type ReportDay struct {
	Day                                       string
	Accepted, InvalidTokens, Failed, Retrying int64
}

// ErrorBucket counts one error code.
type ErrorBucket struct {
	Code  entities.ErrorCode
	Count int64
}

// Report adds up the daily counts from from to to (UTC days, inclusive).
// Counts reach the database every few seconds, so the last few seconds may
// be missing.
func (u *Pushes) Report(ctx context.Context, tenantID string, from, to time.Time, providerIDs []string) (*Report, error) {
	now := u.now().UTC()
	if to.IsZero() {
		to = now
	}
	if from.IsZero() {
		from = to.AddDate(0, 0, -6)
	}
	from, to = from.UTC(), to.UTC()
	if from.After(to) {
		return nil, invalid("from must not be after to")
	}
	if to.Sub(from) > maxReportDays*24*time.Hour {
		return nil, invalid("a report covers at most %d days", maxReportDays)
	}
	rows, err := u.repo.DailyStats(ctx, tenantID, providerIDs, stats.Day(from), stats.Day(to))
	if err != nil {
		return nil, err
	}
	r := &Report{}
	days := map[string]*ReportDay{}
	codes := map[entities.ErrorCode]int64{}
	for _, row := range rows {
		d := days[row.Day]
		if d == nil {
			d = &ReportDay{Day: row.Day}
			days[row.Day] = d
		}
		if row.ErrorCode != entities.CodeKnownInvalid {
			r.Attempts += row.Count
		}
		switch row.Outcome {
		case entities.OutcomeAccepted:
			r.Accepted += row.Count
			d.Accepted += row.Count
		case entities.OutcomeInvalidToken:
			r.InvalidTokens += row.Count
			d.InvalidTokens += row.Count
		case entities.OutcomeRejected, entities.OutcomeFailed, entities.OutcomeProviderError:
			r.Failed += row.Count
			d.Failed += row.Count
		case entities.OutcomeRetrying:
			r.Retrying += row.Count
			d.Retrying += row.Count
		}
		if row.ErrorCode != entities.CodeNone {
			codes[row.ErrorCode] += row.Count
		}
	}
	for day := from.Truncate(24 * time.Hour); !day.After(to); day = day.AddDate(0, 0, 1) {
		k := stats.Day(day)
		if d := days[k]; d != nil {
			r.Days = append(r.Days, *d)
		} else {
			r.Days = append(r.Days, ReportDay{Day: k})
		}
	}
	for c, n := range codes {
		r.Errors = append(r.Errors, ErrorBucket{Code: c, Count: n})
	}
	slices.SortFunc(r.Errors, func(a, b ErrorBucket) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Code, b.Code))
	})
	if r.QueuedNow, err = u.repo.CountPending(ctx, tenantID, providerIDs); err != nil {
		return nil, err
	}
	return r, nil
}

// InvalidTokens lists the tenant's dead tokens, by hash.
func (u *Pushes) InvalidTokens(ctx context.Context, tenantID string, pageSize int, pageToken string) ([]*entities.InvalidToken, string, error) {
	pageSize = cmp.Or(pageSize, defaultPageSize)
	if pageSize < 1 || pageSize > maxPageSize {
		return nil, "", invalid("page_size must be between 1 and %d", maxPageSize)
	}
	var after *[16]byte
	if pageToken != "" {
		h, ok := parseHash(pageToken)
		if !ok {
			return nil, "", invalid("page_token is not one this server issued")
		}
		after = &h
	}
	out, err := u.repo.ListInvalidTokens(ctx, tenantID, u.now(), pageSize, after)
	if err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) == pageSize {
		next = hex.EncodeToString(out[len(out)-1].TokenHash[:])
	}
	return out, next, nil
}

func parseHash(s string) ([16]byte, bool) {
	var h [16]byte
	if len(s) != 32 {
		return h, false
	}
	if _, err := hex.Decode(h[:], []byte(s)); err != nil {
		return h, false
	}
	return h, true
}

// ClearInvalidToken forgets a dead token, by the token or its hash, so the
// next push to it is sent. For a device that was reinstalled with the same
// token, which FCM does not normally do, or a token marked dead by mistake.
func (u *Pushes) ClearInvalidToken(ctx context.Context, tenantID, token, tokenHash string) (bool, error) {
	var h [16]byte
	switch {
	case token != "":
		h = entities.HashTarget(token)
	case tokenHash != "":
		var ok bool
		if h, ok = parseHash(strings.ToLower(tokenHash)); !ok {
			return false, invalid("token_hash must be 32 hex characters")
		}
	default:
		return false, invalid("give token or token_hash")
	}
	return u.repo.DeleteInvalidToken(ctx, tenantID, h)
}

// Retry queues failed deliveries again, when their target is still stored.
func (u *Pushes) Retry(ctx context.Context, tenantID string, ids []string) (int, error) {
	if len(ids) == 0 || len(ids) > maxPageSize {
		return 0, invalid("give between 1 and %d delivery_ids", maxPageSize)
	}
	n, err := u.repo.Requeue(ctx, tenantID, ids, u.now())
	if err != nil {
		return 0, err
	}
	if n > 0 && u.worker != nil {
		u.worker.Trigger()
	}
	return n, nil
}
