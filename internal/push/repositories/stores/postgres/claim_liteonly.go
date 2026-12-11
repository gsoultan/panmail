package postgres

import _ "embed"

// liteClaimDueSQL is the SQLite claim: the same selection without row locks,
// which SQLite does not have and does not need with one writer at a time.
//
//go:embed sql/claim_due.sql
var liteClaimDueSQL string
