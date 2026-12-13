package postgres

import (
	"context"

	"github.com/gsoultan/panmail/internal/storage/pg/whatsappchatmessage"
	"github.com/gsoultan/storm/v2/runtime"
)

// pgSearchFullText: PostgreSQL has word search and ILIKE.
const pgSearchFullText = true

// pgQueryChat runs a read of chatColumns written as SQL and decodes it with
// storm's generated scanner. PostgreSQL rows arrive as wire bytes.
func pgQueryChat(ctx context.Context, ex runtime.Executor, sql string, args []any) ([]whatsappchatmessage.Row, error) {
	rows, err := ex.Query(ctx, sql, args)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sl runtime.Slab
	var out []whatsappchatmessage.Row
	for rows.Next() {
		var r whatsappchatmessage.Row
		if err := whatsappchatmessage.Scan(rows.RawValues(), &r, &sl); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
