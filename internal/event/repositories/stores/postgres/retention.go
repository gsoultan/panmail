package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/gsoultan/panmail/internal/event/repositories/stores"
)

// The shared store's own-table retention, for the shadow phase. Asserted here
// so that a method renamed on either side fails the build rather than silently
// leaving the shadow's tables unpruned.
var _ stores.SharedPruner = (*Store)(nil)

// deleteBatch bounds one DELETE. A first pass over a table that has never been
// pruned can match millions of rows, and one statement over all of them holds
// its locks and its undo for as long as that takes.
const deleteBatch = 5000

// DeleteEventsBefore deletes events older than the cutoff from the database
// alone, without archiving them. See stores.SharedPruner: it is for when
// another store holds the same events and archives them itself.
func (s *Store) DeleteEventsBefore(ctx context.Context, before time.Time) (int64, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return 0, err
	}

	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := t.deleteEventsBatch(ctx, before, deleteBatch)
		if err != nil {
			return total, err
		}
		total += n
		if n < deleteBatch {
			return total, nil
		}
	}
}

// PruneMinuteSeriesBefore deletes per-minute counters for buckets before the
// cutoff, from the database and from the local store, which keeps its own.
func (s *Store) PruneMinuteSeriesBefore(ctx context.Context, before time.Time) (int64, error) {
	n, err := s.local.PruneMinuteSeriesBefore(ctx, before)
	logMirrorPrune("minute_series", n)
	if err != nil {
		return 0, fmt.Errorf("local store: %w", err)
	}
	return s.DeleteMinuteSeriesBefore(ctx, before)
}

// DeleteMinuteSeriesBefore deletes per-minute counters for buckets before the
// cutoff from the database alone.
//
// Minute rows only. Day and hour rows are what a long chart is drawn from, and
// migration 0015 exists because losing them emptied it; they have their own
// retention, DeleteHourDaySeriesBefore, forever by default. The bucket is ISO-ordered text in UTC, so formatting the cutoff the
// same way makes a string comparison a time comparison.
func (s *Store) DeleteMinuteSeriesBefore(ctx context.Context, before time.Time) (int64, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return 0, err
	}
	_, layout := timeseriesFamily("minute")
	return t.deleteMinuteSeries(ctx, before.UTC().Format(layout))
}

// PruneHourDaySeriesBefore deletes hour and day counters for buckets before
// the cutoff, from the database and from the local store, which keeps its own.
func (s *Store) PruneHourDaySeriesBefore(ctx context.Context, before time.Time) (int64, error) {
	n, err := s.local.PruneHourDaySeriesBefore(ctx, before)
	logMirrorPrune("analytics_series", n)
	if err != nil {
		return 0, fmt.Errorf("local store: %w", err)
	}
	return s.DeleteHourDaySeriesBefore(ctx, before)
}

// DeleteHourDaySeriesBefore deletes hour and day counters for buckets before
// the cutoff from the database alone. Each family is compared in its own
// layout, so a day row goes only once the whole day is before the cutoff.
func (s *Store) DeleteHourDaySeriesBefore(ctx context.Context, before time.Time) (int64, error) {
	t, err := tablesOf(s.conn)
	if err != nil {
		return 0, err
	}
	_, hourLayout := timeseriesFamily("hour")
	_, dayLayout := timeseriesFamily("day")
	return t.deleteHourDaySeries(ctx, before.UTC().Format(hourLayout), before.UTC().Format(dayLayout))
}

// PruneResourceHistoryBefore is local: resource samples describe this process
// and are only ever kept in the local store.
func (s *Store) PruneResourceHistoryBefore(ctx context.Context, before time.Time) (int64, error) {
	return s.local.PruneResourceHistoryBefore(ctx, before)
}

// logMirrorPrune reports what retention removed from the local store.
//
// Logged rather than counted: the same events and bodies are in the database,
// whose count is the one returned, and adding the two would report every
// expired event twice.
func logMirrorPrune(class string, removed int64) {
	if removed > 0 {
		slog.Info("retention pruned the local mirror of the shared store",
			"class", class, "removed", removed)
	}
}
