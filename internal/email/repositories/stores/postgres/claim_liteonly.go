package postgres

import _ "embed"

// liteClaimPendingOutboxSQL is the SQLite claim: the same selection as
// PostgreSQL's, without row locks, which SQLite does not have and does not
// need because it runs one writer at a time.
//
//go:embed sql/claim_pending_outbox.sql
var liteClaimPendingOutboxSQL string
