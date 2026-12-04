package postgres

import (
	"context"

	"github.com/gsoultan/panmail/internal/storage/lite/emailevent"
	"github.com/gsoultan/storm/v2/runtime"
)

// liteQueryEvents runs a read of eventColumns written as SQL and decodes it
// with storm's generated scanner. SQLite rows arrive as decoded values.
func liteQueryEvents(ctx context.Context, ex runtime.Executor, sql string, args []any) ([]emailevent.Row, error) {
	rows, err := runtime.AsValueRows(ex.Query(ctx, sql, args))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sl runtime.Slab
	var out []emailevent.Row
	for rows.Next() {
		var r emailevent.Row
		if err := emailevent.Scan(rows.Values(), &r, &sl); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
