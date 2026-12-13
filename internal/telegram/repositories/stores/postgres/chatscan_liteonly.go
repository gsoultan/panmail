package postgres

import (
	"context"

	"github.com/gsoultan/panmail/internal/storage/lite/telegramchatmessage"
	"github.com/gsoultan/storm/v2/runtime"
)

// liteSearchFullText: SQLite has neither tsvector nor ILIKE; its LIKE
// already ignores ASCII case.
const liteSearchFullText = false

// liteQueryChat runs a read of chatColumns written as SQL and decodes it
// with storm's generated scanner. SQLite rows arrive as decoded values.
func liteQueryChat(ctx context.Context, ex runtime.Executor, sql string, args []any) ([]telegramchatmessage.Row, error) {
	rows, err := runtime.AsValueRows(ex.Query(ctx, sql, args))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sl runtime.Slab
	var out []telegramchatmessage.Row
	for rows.Next() {
		var r telegramchatmessage.Row
		if err := telegramchatmessage.Scan(rows.Values(), &r, &sl); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
