package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gsoultan/panmail/internal/event/repositories/entities"
	"github.com/gsoultan/panmail/internal/event/repositories/stores"
	"github.com/gsoultan/panmail/internal/storage/ids"
)

const (
	// maxTimelineEvents bounds one message's timeline. A message produces a
	// few events per recipient; this is a ceiling on a runaway, not a page.
	maxTimelineEvents = 100_000

	// maxEventTypes bounds the lifetime counters read for one tenant: one row
	// per event type.
	maxEventTypes = 1000

	// maxSeriesRows bounds one chart's read of the series. A month of minute
	// buckets across every event type is well inside it.
	maxSeriesRows = 5_000_000
)

// List returns a tenant's events, newest first, with keyset pagination.
//
// Keyset rather than OFFSET, matching the quarantine store: events are written
// while they are being read, and an offset page skips or repeats rows as new
// ones arrive. The token is the timestamp and id of the last row returned,
// because timestamp alone is not unique — three events for one message can
// share a microsecond, and a token that dropped the id would lose whichever of
// them sorted after it.
func (s *Store) List(ctx context.Context, tenantID string, filter stores.ListFilter) ([]*entities.EmailEvent, string, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, "", err
	}

	size := filter.PageSize
	if size <= 0 || size > 500 {
		size = 50
	}

	var after *pageKey
	if filter.PageToken != "" {
		ts, id, err := decodePageToken(filter.PageToken)
		if err != nil {
			return nil, "", err
		}
		key, err := ids.Lookup(id)
		if err != nil {
			// A token no page of this store issued names no row to follow.
			return nil, "", fmt.Errorf("malformed page token")
		}
		after = &pageKey{ts: ts, id: key}
	}

	events, err := t.listEvents(ctx, tenantID, filter, after, size+1)
	if err != nil {
		return nil, "", err
	}

	// One more than the page was asked for is how we know there is another
	// page without counting the whole table.
	var next string
	if len(events) > size {
		last := events[size-1]
		next = encodePageToken(last.Timestamp, last.ID)
		events = events[:size]
	}

	return events, next, nil
}

func (s *Store) GetByID(ctx context.Context, tenantID, id string) (*entities.EmailEvent, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, err
	}
	// Absent is not an error: the caller asked whether it exists.
	return t.getEvent(ctx, tenantID, id)
}

// ListByMessageID returns one message's timeline, oldest first, because that is
// the order a timeline is read in.
func (s *Store) ListByMessageID(ctx context.Context, tenantID, messageID string) ([]*entities.EmailEvent, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, err
	}
	return t.listByMessage(ctx, tenantID, messageID)
}

// GetMetrics counts events by type.
//
// A zero start and end means all time, which is what the dashboard's headline
// figures ask for. The counts are of events, not of messages — a message that
// was sent and then delivered contributes to both, which is what the Pebble
// counters did too.
func (s *Store) GetMetrics(ctx context.Context, tenantID string, startTime, endTime time.Time) (map[string]int64, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, err
	}

	// All-time reads the counters, not the events.
	//
	// Two reasons, both measured. count(*) over ten million events is a
	// parallel sequential scan and 965 ms on every dashboard load, where a
	// counter read is a primary-key lookup. And count(*) counts *retained*
	// rows, so the headline figure would drop the first time retention pruned
	// — while the Pebble store this replaced kept lifetime totals its
	// retention pass never touched. Matching that is the point.
	if startTime.IsZero() && endTime.IsZero() {
		return t.lifetimeCounts(ctx, tenantID)
	}

	// A window is answered from the events, through the (tenant_id, timestamp)
	// index, and costs what the window holds rather than what the table does:
	// 101 ms for a day of a ten-million-row table.
	return t.countByType(ctx, tenantID, startTime, endTime)
}

// metricName is the key the dashboard uses for an event type: the enum name
// without its prefix, which is what the Pebble store wrote.
func metricName(eventType string) string {
	return strings.TrimPrefix(eventType, "EMAIL_EVENT_TYPE_")
}

// GetTimeSeriesMetrics buckets counts by day or hour.
//
// The bucket is formatted in SQL rather than in Go so the grouping happens in
// the database: pulling every row back to count them in a loop is the shape
// this whole change exists to avoid.
// GetTimeSeriesMetrics reads the per-bucket counters.
//
// The counters rather than the events, for the same reason GetMetrics reads
// them: retention prunes rows and never touches counters, so a chart of the
// last ninety days keeps showing ninety days. Counting rows would empty every
// bucket older than log_retention_days, and the chart would show history
// disappearing rather than history.
//
// An unrecognised granularity falls back to day, matching the Pebble store —
// which is the behaviour a caller gets today for anything but the three names.
func (s *Store) GetTimeSeriesMetrics(ctx context.Context, tenantID string, startTime, endTime time.Time, granularity string) (map[string]map[string]int64, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, err
	}

	family, layout := timeseriesFamily(granularity)

	// The bucket is text, and the layouts are ISO-ordered, so a string
	// comparison is a time comparison. Formatting the bounds the same way is
	// what makes that true.
	var from, to string
	if !startTime.IsZero() {
		from = startTime.UTC().Format(layout)
	}
	if !endTime.IsZero() {
		to = endTime.UTC().Format(layout)
	}
	return t.series(ctx, tenantID, family, from, to)
}

// timeseriesFamily maps a requested granularity onto a stored family and the
// layout that formats a bound for it.
//
// Minute is here because Pebble supports it and the granularity comes straight
// off the request. The first version of this store handled only hour and fell
// through to day for everything else, so a client asking for minute silently
// received day buckets — the wrong data, with no error to say so.
func timeseriesFamily(granularity string) (family, layout string) {
	switch granularity {
	case "minute":
		return "minute", "2006-01-02 15:04"
	case "hour":
		return "hour", "2006-01-02 15"
	default:
		return "day", "2006-01-02"
	}
}

// archiveBatch bounds how many events are held in memory at once while
// expiring. A cutoff can match tens of millions of rows, and reading them all
// to archive them would trade a disk problem for a memory one.
const archiveBatch = 5000

// eventArchiver writes expiring events to this instance's JSONL archives.
//
// Asserted rather than required, so a local store that cannot archive degrades
// to deleting rather than refusing to expire anything.
type eventArchiver interface {
	ArchiveEvents(ctx context.Context, events []*entities.EmailEvent) error
}

// TruncateBefore archives events older than the cutoff and then deletes them.
//
// The archive is the point, and it is why this is not one DELETE. Pebble's
// retention pass wrote every expiring event to a per-tenant JSONL file before
// removing it — app.archive_retention_days is documented as the escape hatch
// for log_retention_days, which defaults to fourteen days rather than to
// forever. A bare DELETE here would have silently stopped writing those
// archives, and a deployment would not have noticed until it went looking for
// mail history that no longer existed.
//
// Archive first, delete second, in batches. Archiving a row that is then not
// deleted costs a duplicate archive entry on the next pass; deleting a row that
// was not archived loses it, and nothing recovers from that.
//
// The local store is pruned first, because it is being written too — unless
// -stop-local-events is set, every event lands in both — and pruning only the
// database left events.db growing for ever. Before the database's rows are
// gone, so the local pass can ask which of its events the database holds and
// archive only the rest: each expired event reaches the archive exactly once.
// The count returned is the database's, which is the store this one answers
// for; the local pass logs its own.
func (s *Store) TruncateBefore(ctx context.Context, before time.Time) (int64, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return 0, err
	}

	if mirror, ok := s.local.(localMirror); ok {
		n, err := mirror.TruncateBeforeArchivingOnly(ctx, before, s.heldEvents)
		logMirrorPrune("events", n)
		if err != nil {
			return 0, fmt.Errorf("local store: %w", err)
		}
	}
	return s.archiveAndDeleteEvents(ctx, t, before)
}

// localMirror is the local store's prune for events it shares with the
// database. Asserted, so a local store that cannot do it is left alone rather
// than pruned in a way that could archive twice or not at all.
type localMirror interface {
	TruncateBeforeArchivingOnly(ctx context.Context, before time.Time, elsewhere stores.ArchivedElsewhere) (int64, error)
}

// heldEvents reports which of the ids are in email_events, for the local
// store's prune to leave their archiving to this one.
func (s *Store) heldEvents(ctx context.Context, candidates []string) (map[string]bool, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return nil, err
	}
	return t.heldEvents(ctx, candidates)
}

// archiveAndDeleteEvents is the database half of TruncateBefore.
func (s *Store) archiveAndDeleteEvents(ctx context.Context, t eventTables, before time.Time) (int64, error) {
	archiver, canArchive := s.local.(eventArchiver)
	var total int64

	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}

		batch, err := t.oldestEvents(ctx, before, archiveBatch)
		if err != nil {
			return total, err
		}
		if len(batch) == 0 {
			return total, nil
		}

		if canArchive {
			if err := archiver.ArchiveEvents(ctx, batch); err != nil {
				// Stop rather than delete. Whatever could not be archived is
				// still in the table, so the next pass tries again; deleting
				// past a failed archive is the one outcome with no recovery.
				return total, err
			}
		}

		eventIDs := make([]string, len(batch))
		for i, e := range batch {
			eventIDs[i] = e.ID
		}
		if err := t.deleteEvents(ctx, eventIDs); err != nil {
			return total, err
		}
		total += int64(len(batch))

		// A short batch means the cutoff is exhausted.
		if len(batch) < archiveBatch {
			return total, nil
		}
	}
}

// The token carries both halves of the sort key. Two events can share a
// timestamp, and a token that dropped the id would lose whichever sorted after
// it on the page boundary.
func encodePageToken(ts time.Time, id string) string {
	return ts.UTC().Format(time.RFC3339Nano) + "|" + id
}

func decodePageToken(token string) (time.Time, string, error) {
	at, id, found := strings.Cut(token, "|")
	if !found {
		return time.Time{}, "", fmt.Errorf("malformed page token")
	}
	ts, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return time.Time{}, "", fmt.Errorf("malformed page token: %w", err)
	}
	return ts, id, nil
}
