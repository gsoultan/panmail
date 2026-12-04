package postgres

import _ "embed"

// pgClaimPendingOutboxSQL is the PostgreSQL claim: an UPDATE over a subquery
// locked with FOR UPDATE SKIP LOCKED, which storm's builder does not express
// as one statement, so it stays SQL and runs through storm's executor. See
// the file for why the lock is there.
//
//go:embed sql/claim_pending_outbox_pg.sql
var pgClaimPendingOutboxSQL string
