package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/event/repositories/entities"
	"github.com/gsoultan/panmail/internal/event/repositories/stores"
	"github.com/gsoultan/panmail/internal/storage/ids"
	"github.com/gsoultan/panmail/internal/storage/pg/emailevent"
	"github.com/gsoultan/panmail/internal/storage/pg/emaileventcounter"
	"github.com/gsoultan/panmail/internal/storage/pg/emaileventtimeseries"
	"github.com/gsoultan/panmail/internal/storage/pg/emailmessage"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgEvents is the shared event store's statements on PostgreSQL.
// events_lite.gen.go is its SQLite twin; edit this file and run `make storm`.
type pgEvents struct {
	ex runtime.DB
}

// insertEvents writes the batch in one transaction, so it lands whole or
// not at all, as the single multi-row INSERT it replaces did. An event
// already stored is skipped rather than failing the rest: the shadow phase
// writes the same event from more than one path.
func (s pgEvents) insertEvents(ctx context.Context, batch []*entities.EmailEvent) (int, error) {
	ops := make([]runtime.BatchOp, 0, len(batch))
	skipped := 0
	for _, e := range batch {
		ins, ok := pgEventInsert(e)
		if !ok {
			skipped++
			continue
		}
		op, err := ins.DoNothing().Op()
		if err != nil {
			return skipped, err
		}
		ops = append(ops, op)
	}
	if len(ops) == 0 {
		return skipped, nil
	}
	return skipped, runtime.InTx(ctx, s.ex, func(ex runtime.Executor) error {
		return ex.Batch(ctx, ops, func(_ int, rows runtime.Rows, _ int64, err error) error {
			if rows != nil {
				rows.Close()
			}
			return err
		})
	})
}

func (s pgEvents) bumpCounter(ctx context.Context, k counterKey, n int64) error {
	tid, err := ids.Parse(k.tenant)
	if err != nil {
		return err
	}
	ins := emaileventcounter.Create()
	ins.SetTenantID(tid)
	ins.SetType(k.eventType)
	ins.AddCountOnConflict(n)
	_, err = ins.OnConflictTenantIDType().Insert(ctx, s.ex)
	return err
}

func (s pgEvents) bumpSeries(ctx context.Context, k seriesKey, n int64) error {
	tid, err := ids.Parse(k.tenant)
	if err != nil {
		return err
	}
	ins := emaileventtimeseries.Create()
	ins.SetTenantID(tid)
	ins.SetGranularity(k.granularity)
	ins.SetBucket(k.bucket)
	ins.SetType(k.eventType)
	ins.AddCountOnConflict(n)
	_, err = ins.OnConflictTenantIDGranularityBucketType().Insert(ctx, s.ex)
	return err
}

// writeMessage stores a body once. Written again, only the provider moves,
// and only to a provider that is named: the body admitted first is the body.
func (s pgEvents) writeMessage(ctx context.Context, m *entities.EmailMessage) error {
	id, err := ids.Parse(m.ID)
	if err != nil {
		return err
	}
	tid, err := ids.Parse(m.TenantID)
	if err != nil {
		return err
	}
	pid, hasProvider := pgOptionalID(m.ProviderID)

	ins := emailmessage.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	if hasProvider {
		ins.SetProviderID(pid)
	} else {
		ins.SetProviderIDNull()
	}
	ins.SetFromAddress(m.From)
	if v, ok := encodeList(m.To); ok {
		ins.SetToAddresses(v)
	} else {
		ins.SetToAddressesNull()
	}
	if v, ok := encodeList(m.Cc); ok {
		ins.SetCcAddresses(v)
	} else {
		ins.SetCcAddressesNull()
	}
	if v, ok := encodeList(m.Bcc); ok {
		ins.SetBccAddresses(v)
	} else {
		ins.SetBccAddressesNull()
	}
	if m.Subject != "" {
		ins.SetSubject(m.Subject)
	} else {
		ins.SetSubjectNull()
	}
	if m.BodyHTML != "" {
		ins.SetBodyHtml(m.BodyHTML)
	} else {
		ins.SetBodyHtmlNull()
	}
	if m.BodyText != "" {
		ins.SetBodyText(m.BodyText)
	} else {
		ins.SetBodyTextNull()
	}
	if v, ok := encodeAttachments(m.Attachments); ok {
		ins.SetAttachments(v)
	} else {
		ins.SetAttachmentsNull()
	}
	ins.SetCreatedAt(m.CreatedAt.UTC())

	_, err = ins.DoNothing().Insert(ctx, s.ex)
	if !errors.Is(err, runtime.ErrConflict) {
		return err
	}
	if !hasProvider {
		return nil
	}
	mut := emailmessage.MutateKey(id)
	mut.SetProviderID(pid)
	_, err = emailmessage.New().IDEq(id).UpdateAll(ctx, s.ex, mut)
	return err
}

func (s pgEvents) getMessage(ctx context.Context, tenantID, messageID string) (*entities.EmailMessage, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	mid, err := ids.Lookup(messageID)
	if err != nil {
		return nil, nil
	}
	r, ok, err := emailmessage.New().TenantIDEq(tid).IDEq(mid).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgMessageFromRow(r), nil
}

// latestMessageFor goes through the events rather than the recipient lists,
// because the lists are stored whole and are not queryable, and because an
// event is the only record that ties an address to a message.
func (s pgEvents) latestMessageFor(ctx context.Context, tenantID, recipient string) (*entities.EmailMessage, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	e, ok, err := emailevent.New().
		TenantIDEq(tid).
		RecipientEq(recipient).
		Order(emailevent.Timestamp.Desc()).
		Limit(1).
		One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	r, ok, err := emailmessage.New().TenantIDEq(tid).IDEq(e.MessageID).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgMessageFromRow(r), nil
}

func (s pgEvents) backfillMessageProvider(ctx context.Context, tenantID, messageID, providerID string) error {
	pid, ok := pgOptionalID(providerID)
	if !ok {
		return nil
	}
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil
	}
	mid, err := ids.Lookup(messageID)
	if err != nil {
		return nil
	}
	mut := emailmessage.MutateKey(mid)
	mut.SetProviderID(pid)
	_, err = emailmessage.New().
		TenantIDEq(tid).
		IDEq(mid).
		ProviderIDIsNull().
		UpdateAll(ctx, s.ex, mut)
	return err
}

func (s pgEvents) deleteMessagesBefore(ctx context.Context, before time.Time) (int64, error) {
	return emailmessage.New().CreatedAtLt(before.UTC()).DeleteAll(ctx, s.ex)
}

func (s pgEvents) listEvents(ctx context.Context, tenantID string, f stores.ListFilter, after *pageKey, limit int) ([]*entities.EmailEvent, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	var messageID *[16]byte
	if f.MessageID != "" {
		mid, err := ids.Lookup(f.MessageID)
		if err != nil {
			// Not a uuid, so no event names it.
			return nil, nil
		}
		messageID = &mid
	}

	var rows []emailevent.Row
	if f.LatestOnly {
		statement, args := latestOnlySQL(tid, f, messageID, after, limit)
		rows, err = pgQueryEvents(ctx, s.ex, statement, args)
	} else {
		q := emailevent.New().TenantIDEq(tid)
		if messageID != nil {
			q = q.MessageIDEq(*messageID)
		}
		if f.Recipient != "" {
			if f.RecipientExact {
				q = q.RecipientEq(f.Recipient)
			} else {
				q = q.RecipientILike("%" + f.Recipient + "%")
			}
		}
		if f.EventType != panmailv1.EmailEventType_EMAIL_EVENT_TYPE_UNSPECIFIED {
			q = q.TypeEq(f.EventType.String())
		}
		if f.Subject != "" {
			q = q.SubjectILike("%" + f.Subject + "%")
		}
		if !f.StartTime.IsZero() {
			q = q.TimestampGte(f.StartTime.UTC())
		}
		if !f.EndTime.IsZero() {
			q = q.TimestampLte(f.EndTime.UTC())
		}
		q = q.Order(emailevent.Timestamp.Desc(), emailevent.ID.Desc()).Limit(int64(limit))
		if after != nil {
			q = q.After(emailevent.Row{Timestamp: after.ts.UTC(), ID: after.id})
		}
		rows, err = q.List(ctx, s.ex)
	}
	if err != nil {
		return nil, err
	}
	return pgEventsFromRows(rows), nil
}

func (s pgEvents) getEvent(ctx context.Context, tenantID, id string) (*entities.EmailEvent, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	key, err := ids.Lookup(id)
	if err != nil {
		return nil, nil
	}
	r, ok, err := emailevent.New().TenantIDEq(tid).IDEq(key).One(ctx, s.ex)
	if err != nil || !ok {
		return nil, err
	}
	return pgEventFromRow(r), nil
}

func (s pgEvents) listByMessage(ctx context.Context, tenantID, messageID string) ([]*entities.EmailEvent, error) {
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return nil, nil
	}
	mid, err := ids.Lookup(messageID)
	if err != nil {
		return nil, nil
	}
	var events []*entities.EmailEvent
	err = emailevent.New().
		TenantIDEq(tid).
		MessageIDEq(mid).
		Order(emailevent.Timestamp.Asc(), emailevent.ID.Asc()).
		Limit(maxTimelineEvents).
		Each(ctx, s.ex, func(r emailevent.Row) error {
			events = append(events, pgEventFromRow(r))
			return nil
		})
	return events, err
}

func (s pgEvents) countByType(ctx context.Context, tenantID string, start, end time.Time) (map[string]int64, error) {
	out := make(map[string]int64)
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return out, nil
	}
	q := emailevent.New().TenantIDEq(tid)
	if !start.IsZero() {
		q = q.TimestampGte(start.UTC())
	}
	if !end.IsZero() {
		q = q.TimestampLte(end.UTC())
	}
	groups, err := q.AllByType(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		out[metricName(g.Type)] = g.Events
	}
	return out, nil
}

func (s pgEvents) lifetimeCounts(ctx context.Context, tenantID string) (map[string]int64, error) {
	out := make(map[string]int64)
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return out, nil
	}
	rows, err := emaileventcounter.New().TenantIDEq(tid).Limit(maxEventTypes).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[metricName(r.Type)] = r.Count
	}
	return out, nil
}

func (s pgEvents) series(ctx context.Context, tenantID, family, from, to string) (map[string]map[string]int64, error) {
	out := make(map[string]map[string]int64)
	tid, err := ids.Lookup(tenantID)
	if err != nil {
		return out, nil
	}
	q := emaileventtimeseries.New().TenantIDEq(tid).GranularityEq(family)
	if from != "" {
		q = q.BucketGte(from)
	}
	if to != "" {
		q = q.BucketLte(to)
	}
	err = q.Order(emaileventtimeseries.Bucket.Asc()).
		Limit(maxSeriesRows).
		Each(ctx, s.ex, func(r emaileventtimeseries.Row) error {
			if out[r.Bucket] == nil {
				out[r.Bucket] = make(map[string]int64)
			}
			out[r.Bucket][metricName(r.Type)] = r.Count
			return nil
		})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// heldEvents answers an id that is not a uuid here rather than sending it:
// it cannot be in the table.
func (s pgEvents) heldEvents(ctx context.Context, candidates []string) (map[string]bool, error) {
	keys := ids.ParseAll(candidates)
	held := make(map[string]bool, len(keys))
	if len(keys) == 0 {
		return held, nil
	}
	rows, err := emailevent.New().IDIn(keys...).Limit(int64(len(keys))).List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		held[ids.String(r.ID)] = true
	}
	return held, nil
}

func (s pgEvents) oldestEvents(ctx context.Context, before time.Time, n int) ([]*entities.EmailEvent, error) {
	rows, err := emailevent.New().
		TimestampLt(before.UTC()).
		Order(emailevent.Timestamp.Asc()).
		Limit(int64(n)).
		List(ctx, s.ex)
	if err != nil {
		return nil, err
	}
	return pgEventsFromRows(rows), nil
}

func (s pgEvents) deleteEvents(ctx context.Context, eventIDs []string) error {
	keys := ids.ParseAll(eventIDs)
	if len(keys) == 0 {
		return nil
	}
	_, err := emailevent.New().IDIn(keys...).DeleteAll(ctx, s.ex)
	return err
}

// deleteEventsBatch deletes up to n events older than the cutoff: the ids
// first, then those rows, so one statement never holds more than a batch.
func (s pgEvents) deleteEventsBatch(ctx context.Context, before time.Time, n int) (int64, error) {
	rows, err := emailevent.New().TimestampLt(before.UTC()).Limit(int64(n)).List(ctx, s.ex)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	keys := make([][16]byte, len(rows))
	for i, r := range rows {
		keys[i] = r.ID
	}
	return emailevent.New().IDIn(keys...).DeleteAll(ctx, s.ex)
}

func (s pgEvents) deleteMinuteSeries(ctx context.Context, before string) (int64, error) {
	return emaileventtimeseries.New().
		GranularityEq("minute").
		BucketLt(before).
		DeleteAll(ctx, s.ex)
}

func (s pgEvents) deleteHourDaySeries(ctx context.Context, hourBefore, dayBefore string) (int64, error) {
	return emaileventtimeseries.New().
		AnyOf(
			emaileventtimeseries.And(emaileventtimeseries.Granularity.Eq("hour"), emaileventtimeseries.Bucket.Lt(hourBefore)),
			emaileventtimeseries.And(emaileventtimeseries.Granularity.Eq("day"), emaileventtimeseries.Bucket.Lt(dayBefore)),
		).
		DeleteAll(ctx, s.ex)
}

// pgEventInsert builds the insert for one event, or reports that an id it
// carries cannot be stored.
func pgEventInsert(e *entities.EmailEvent) (emailevent.Ins, bool) {
	id, err := ids.Parse(e.ID)
	if err != nil {
		return emailevent.Ins{}, false
	}
	tid, err := ids.Parse(e.TenantID)
	if err != nil {
		return emailevent.Ins{}, false
	}
	mid, err := ids.Parse(e.MessageID)
	if err != nil {
		return emailevent.Ins{}, false
	}
	ins := emailevent.Create()
	ins.SetID(id)
	ins.SetTenantID(tid)
	// An event recorded before a provider is chosen genuinely has none.
	if pid, ok := pgOptionalID(e.ProviderID); ok {
		ins.SetProviderID(pid)
	} else {
		ins.SetProviderIDNull()
	}
	if e.ProviderName != "" {
		ins.SetProviderName(e.ProviderName)
	} else {
		ins.SetProviderNameNull()
	}
	ins.SetMessageID(mid)
	ins.SetType(e.Type.String())
	ins.SetRecipient(e.Recipient)
	ins.SetSubject(e.Subject)
	ins.SetTimestamp(e.Timestamp.UTC())
	if v, ok := encodeMetadata(e.Metadata); ok {
		ins.SetMetadata(v)
	} else {
		ins.SetMetadataNull()
	}
	if e.ErrorMessage != "" {
		ins.SetErrorMessage(e.ErrorMessage)
	} else {
		ins.SetErrorMessageNull()
	}
	return ins, true
}

// pgOptionalID reads an id that may be absent. One that is not a uuid is
// treated as absent: it names nothing that could be joined to.
func pgOptionalID(s string) ([16]byte, bool) {
	if s == "" {
		return [16]byte{}, false
	}
	id, err := ids.Parse(s)
	if err != nil {
		return [16]byte{}, false
	}
	return id, true
}

func pgEventsFromRows(rows []emailevent.Row) []*entities.EmailEvent {
	out := make([]*entities.EmailEvent, len(rows))
	for i, r := range rows {
		out[i] = pgEventFromRow(r)
	}
	return out
}

func pgEventFromRow(r emailevent.Row) *entities.EmailEvent {
	e := &entities.EmailEvent{
		ID:           ids.String(r.ID),
		TenantID:     ids.String(r.TenantID),
		ProviderName: r.ProviderName.V,
		MessageID:    ids.String(r.MessageID),
		// By name, so a type this build does not know reads as UNSPECIFIED
		// rather than silently matching another type's number.
		Type:         panmailv1.EmailEventType(panmailv1.EmailEventType_value[r.Type]),
		Recipient:    r.Recipient,
		Subject:      r.Subject.V,
		Timestamp:    r.Timestamp,
		ErrorMessage: r.ErrorMessage.V,
	}
	if r.ProviderID.Valid {
		e.ProviderID = ids.String(r.ProviderID.V)
	}
	if r.Metadata.Valid && r.Metadata.V != "" {
		_ = json.Unmarshal([]byte(r.Metadata.V), &e.Metadata)
	}
	return e
}

func pgMessageFromRow(r emailmessage.Row) *entities.EmailMessage {
	m := &entities.EmailMessage{
		ID:        ids.String(r.ID),
		TenantID:  ids.String(r.TenantID),
		From:      r.FromAddress,
		Subject:   r.Subject.V,
		BodyHTML:  r.BodyHtml.V,
		BodyText:  r.BodyText.V,
		CreatedAt: r.CreatedAt,
	}
	if r.ProviderID.Valid {
		m.ProviderID = ids.String(r.ProviderID.V)
	}
	decodeList(r.ToAddresses.V, &m.To)
	decodeList(r.CcAddresses.V, &m.Cc)
	decodeList(r.BccAddresses.V, &m.Bcc)
	if strings.TrimSpace(r.Attachments.V) != "" {
		_ = json.Unmarshal([]byte(r.Attachments.V), &m.Attachments)
	}
	return m
}
