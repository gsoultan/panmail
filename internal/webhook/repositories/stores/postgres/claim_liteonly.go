package postgres

import _ "embed"

// liteClaimDueDeliveriesSQL is the SQLite claim: the same fair selection as
// PostgreSQL's, without row locks, which SQLite does not have and does not
// need because it runs one writer at a time.
//
//go:embed sql/claim_due_deliveries.sql
var liteClaimDueDeliveriesSQL string
