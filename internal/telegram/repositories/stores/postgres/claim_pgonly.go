package postgres

import _ "embed"

// The PostgreSQL claim locks with FOR UPDATE SKIP LOCKED. See the file.
//
//go:embed sql/claim_due_pg.sql
var pgClaimDueSQL string
