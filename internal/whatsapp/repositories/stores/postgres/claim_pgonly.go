package postgres

import _ "embed"

// The PostgreSQL claims lock with FOR UPDATE SKIP LOCKED. See the files.
var (
	//go:embed sql/claim_due_pg.sql
	pgClaimDueSQL string
	//go:embed sql/claim_bulk_pg.sql
	pgClaimBulkSQL string
)
