package postgres

import _ "embed"

// pgClaimDueSQL is the PostgreSQL claim, which locks with FOR UPDATE SKIP
// LOCKED. See the file.
//
//go:embed sql/claim_due_pg.sql
var pgClaimDueSQL string
