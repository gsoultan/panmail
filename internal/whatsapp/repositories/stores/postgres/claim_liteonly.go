package postgres

import _ "embed"

// The SQLite claims: the same selections without row locks, which SQLite
// does not have and does not need with one writer at a time.
var (
	//go:embed sql/claim_due.sql
	liteClaimDueSQL string
	//go:embed sql/claim_bulk.sql
	liteClaimBulkSQL string
)
