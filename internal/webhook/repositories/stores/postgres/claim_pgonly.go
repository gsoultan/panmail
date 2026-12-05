package postgres

import _ "embed"

// pgClaimDueDeliveriesSQL is the PostgreSQL claim. It ranks with a window
// function and locks with FOR UPDATE SKIP LOCKED, neither of which storm's
// builder expresses together, so it stays SQL and runs through storm's
// executor. See the file for why each part is there.
//
//go:embed sql/claim_due_deliveries_pg.sql
var pgClaimDueDeliveriesSQL string
