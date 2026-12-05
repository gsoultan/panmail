package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/gsoultan/panmail/internal/emailfilter"
	"github.com/gsoultan/panmail/pkg/db"
)

// filterTables is what the rule and quarantine stores ask of the database.
// tables_pg.go is the PostgreSQL implementation and tables_lite.gen.go its
// generated SQLite twin.
type filterTables interface {
	createRule(ctx context.Context, r *emailfilter.Rule, enc encodedRule, now time.Time) error
	updateRule(ctx context.Context, r *emailfilter.Rule, enc encodedRule, now time.Time) (int64, error)
	deleteRule(ctx context.Context, tenantID, id string) (int64, error)
	getRule(ctx context.Context, tenantID, id string) (*emailfilter.Rule, error)
	listRules(ctx context.Context, tenantID string) ([]emailfilter.Rule, error)
	enabledRules(ctx context.Context, tenantID string, direction emailfilter.Direction) ([]emailfilter.Rule, error)

	createFiltered(ctx context.Context, m *emailfilter.FilteredMessage, enc encodedFiltered) error
	getFiltered(ctx context.Context, tenantID, id string) (*emailfilter.FilteredMessage, error)
	listFiltered(ctx context.Context, tenantID string, f emailfilter.QuarantineFilter, limit int) ([]emailfilter.FilteredMessage, error)
	reviewFiltered(ctx context.Context, tenantID, id string, status emailfilter.Status, reviewedBy, note string, at time.Time) (int64, error)
	expireDue(ctx context.Context, now time.Time, limit int) ([]emailfilter.FilteredMessage, error)
	pruneFiltered(ctx context.Context, before time.Time) (int64, error)
}

// maxRulesPerTenant bounds one tenant's rule read: a ceiling on a runaway,
// not a page.
const maxRulesPerTenant = 100_000

var errNotConnected = errors.New("database not connected")

func tablesOf(conn db.Connection) (filterTables, error) {
	if conn == nil {
		return nil, errNotConnected
	}
	st, err := db.StormOf(conn)
	if err != nil {
		return nil, errNotConnected
	}
	if st.Engine == db.EngineSQLite {
		return liteTables{ex: st.DB}, nil
	}
	return pgTables{ex: st.DB}, nil
}
