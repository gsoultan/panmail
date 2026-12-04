package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	panmailv1 "github.com/gsoultan/panmail/api/panmail/v1"
	"github.com/gsoultan/panmail/internal/event/repositories/entities"
	"github.com/gsoultan/panmail/internal/event/repositories/stores"
	"github.com/gsoultan/panmail/pkg/db"
)

// eventTables is everything the shared store and its writer ask of the
// database. events_pg.go is the PostgreSQL implementation and
// events_lite.gen.go its generated SQLite twin; Store and Writer hold the
// policy — what to mirror, how to batch, when to archive — and this holds
// the statements.
type eventTables interface {
	// insertEvents writes the batch, skipping any event already stored, and
	// reports how many of the batch it could not write because an id in it
	// is not a uuid.
	insertEvents(ctx context.Context, batch []*entities.EmailEvent) (skipped int, err error)
	bumpCounter(ctx context.Context, k counterKey, n int64) error
	bumpSeries(ctx context.Context, k seriesKey, n int64) error

	writeMessage(ctx context.Context, m *entities.EmailMessage) error
	getMessage(ctx context.Context, tenantID, messageID string) (*entities.EmailMessage, error)
	latestMessageFor(ctx context.Context, tenantID, recipient string) (*entities.EmailMessage, error)
	backfillMessageProvider(ctx context.Context, tenantID, messageID, providerID string) error
	deleteMessagesBefore(ctx context.Context, before time.Time) (int64, error)

	// listEvents returns up to limit of the tenant's events matching f,
	// newest first, after the page key when there is one.
	listEvents(ctx context.Context, tenantID string, f stores.ListFilter, after *pageKey, limit int) ([]*entities.EmailEvent, error)
	getEvent(ctx context.Context, tenantID, id string) (*entities.EmailEvent, error)
	listByMessage(ctx context.Context, tenantID, messageID string) ([]*entities.EmailEvent, error)
	countByType(ctx context.Context, tenantID string, start, end time.Time) (map[string]int64, error)
	lifetimeCounts(ctx context.Context, tenantID string) (map[string]int64, error)
	series(ctx context.Context, tenantID, family, from, to string) (map[string]map[string]int64, error)

	heldEvents(ctx context.Context, ids []string) (map[string]bool, error)
	oldestEvents(ctx context.Context, before time.Time, n int) ([]*entities.EmailEvent, error)
	deleteEvents(ctx context.Context, ids []string) error
	deleteEventsBatch(ctx context.Context, before time.Time, n int) (int64, error)
	deleteMinuteSeries(ctx context.Context, before string) (int64, error)
	deleteHourDaySeries(ctx context.Context, hourBefore, dayBefore string) (int64, error)
}

var errNotConnected = errors.New("database not connected")

// tablesOf returns the statements for the engine conn holds now.
func tablesOf(conn db.Connection) (eventTables, error) {
	if conn == nil {
		return nil, errNotConnected
	}
	st, err := db.StormOf(conn)
	if err != nil {
		return nil, errNotConnected
	}
	if st.Engine == db.EngineSQLite {
		return liteEvents{ex: st.DB}, nil
	}
	return pgEvents{ex: st.DB}, nil
}

// counterKey names one lifetime counter.
type counterKey struct{ tenant, eventType string }

// seriesKey names one bucket of one granularity of the analytics series.
type seriesKey struct{ tenant, granularity, bucket, eventType string }

// pageKey is the sort key of the last event on a page: both halves, because
// two events can share a timestamp.
type pageKey struct {
	ts time.Time
	id [16]byte
}

// eventColumns is email_events in the order storm's generated scanner reads
// it, for the one read written as SQL: latestOnlySQL.
const eventColumns = `id, tenant_id, provider_id, provider_name, message_id,
	type, recipient, subject, timestamp, metadata, error_message`

// latestOnlySQL is the delivery list's one-row-per-recipient read.
//
// One row per (message, recipient), newest first — which is what the Pebble
// store's latest_events index holds, keyed by both. Both halves of that key
// matter. Deduplicating by message alone collapses a message sent to three
// recipients into one row, and the delivery list is per recipient: three
// people either received it or did not, and the view exists to say which.
//
// Done in SQL rather than over the page, because filtering after the LIMIT
// returns short pages and computes the next token from a row that was then
// dropped. A window function is the portable way to say it — DISTINCT ON is
// PostgreSQL's alone, and SQLite has had window functions since 3.25 — and it
// is SQL of its own because storm's builder does not rank.
//
// The arguments are what storm binds on both engines: a uuid as 16 bytes and
// a time as a time. The case-insensitive match is lower() on both sides, which
// PostgreSQL and SQLite spell the same way.
func latestOnlySQL(tid [16]byte, f stores.ListFilter, messageID *[16]byte, after *pageKey, limit int) (string, []any) {
	where := []string{"tenant_id = $1"}
	args := []any{tid}
	add := func(clause string, value any) {
		args = append(args, value)
		where = append(where, fmt.Sprintf(clause, len(args)))
	}

	if messageID != nil {
		add("message_id = $%d", *messageID)
	}
	if f.Recipient != "" {
		if f.RecipientExact {
			add("recipient = $%d", f.Recipient)
		} else {
			add("lower(recipient) LIKE lower($%d)", "%"+f.Recipient+"%")
		}
	}
	if f.EventType != panmailv1.EmailEventType_EMAIL_EVENT_TYPE_UNSPECIFIED {
		add("type = $%d", f.EventType.String())
	}
	if f.Subject != "" {
		add("lower(subject) LIKE lower($%d)", "%"+f.Subject+"%")
	}
	if !f.StartTime.IsZero() {
		add("timestamp >= $%d", f.StartTime.UTC())
	}
	if !f.EndTime.IsZero() {
		add("timestamp <= $%d", f.EndTime.UTC())
	}

	if after != nil {
		// Spelled out rather than as a row comparison, so it reads the same on
		// both engines.
		args = append(args, after.ts.UTC(), after.id)
		where = append(where, fmt.Sprintf("(timestamp < $%d OR (timestamp = $%d AND id < $%d))",
			len(args)-1, len(args)-1, len(args)))
	}
	args = append(args, int64(limit))

	return `SELECT ` + eventColumns + ` FROM (
			SELECT ` + eventColumns + `, ROW_NUMBER() OVER (
				PARTITION BY message_id, recipient ORDER BY timestamp DESC, id DESC
			) AS rank FROM email_events WHERE ` + strings.Join(where, " AND ") + `
		) ranked WHERE rank = 1 ORDER BY timestamp DESC, id DESC LIMIT $` + fmt.Sprint(len(args)), args
}
