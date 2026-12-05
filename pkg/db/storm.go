package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gsoultan/storm/v2/runtime"
	"github.com/gsoultan/storm/v2/runtime/caduceusdrv"
	"github.com/gsoultan/storm/v2/runtime/sqlitedrv"
)

// Engines a Storm executor can run against.
const (
	EnginePostgres = "postgres"
	EngineSQLite   = "sqlite"
)

// Storm is the storm executor that the stores query through, paired with the
// *sql.DB it was opened beside.
//
// The two are kept together because the *sql.DB is still what everything
// outside the stores holds — migrations, readiness, backups, pool metrics —
// and what first-run setup swaps at run time. A store asks for the executor
// of whichever handle is installed now, so a swap moves both at once.
//
// On SQLite the executor is the same *sql.DB seen through storm's value
// adapter, so there is one pool. On PostgreSQL storm speaks the wire protocol
// itself, through its own pool, because its generated code decodes PostgreSQL's
// binary format and database/sql hands back only text.
type Storm struct {
	// Engine is EnginePostgres or EngineSQLite.
	Engine string
	// DB runs statements and starts transactions.
	DB runtime.DB

	close func()
}

// stormPools maps a *sql.DB to the Storm opened beside it.
var stormPools sync.Map

// StormOf returns the executor for the handle conn holds now.
func StormOf(conn Connection) (*Storm, error) {
	if conn == nil || !conn.IsConnected() {
		return nil, errors.New("database not connected")
	}
	return StormFor(conn.GetDB())
}

// StormFor returns the executor paired with sqlDB.
//
// A SQLite handle needs nothing but itself, so one opened without Connect —
// a test's, a restore's — is adopted on first use. A PostgreSQL handle needs
// the connection string, which database/sql does not give back, so it must
// have come from Connect or been passed to AttachPostgres.
func StormFor(sqlDB *sql.DB) (*Storm, error) {
	if sqlDB == nil {
		return nil, errors.New("database not connected")
	}
	if s, ok := stormPools.Load(sqlDB); ok {
		return s.(*Storm), nil
	}
	if isPostgresDriver(sqlDB) {
		return nil, errors.New("no storm pool is attached to this PostgreSQL handle: open it with db.Connect or db.AttachPostgres")
	}
	s := &Storm{Engine: EngineSQLite, DB: sqlitedrv.NewPool(sqlDB), close: func() {}}
	actual, _ := stormPools.LoadOrStore(sqlDB, s)
	return actual.(*Storm), nil
}

// AttachPostgres opens storm's pool for the PostgreSQL database dsn names and
// pairs it with sqlDB, which must be a handle on the same database.
//
// maxConns bounds the pool; zero takes defaultMaxOpenConns.
func AttachPostgres(ctx context.Context, sqlDB *sql.DB, dsn string, maxConns int) error {
	if maxConns <= 0 {
		maxConns = defaultMaxOpenConns
	}
	cfg, err := caduceusdrv.ParseConfig(stormDSN(dsn))
	if err != nil {
		return fmt.Errorf("storm pool: %w", err)
	}
	cfg.MaxConns = maxConns
	cfg.MaxConnLifetime = 5 * time.Minute
	cfg.MaxConnIdleTime = 2 * time.Minute
	// No server-side statement cache. The connection string asks pgx for the
	// simple protocol so that a transaction-mode pooler such as PgBouncer
	// works; a statement prepared on one server connection and executed on
	// another is the same failure, and this is how storm avoids it.
	cfg.StatementCacheCapacity = -1
	pool, err := caduceusdrv.NewPoolConfig(ctx, cfg)
	if err != nil {
		return fmt.Errorf("storm pool: %w", err)
	}
	s := &Storm{Engine: EnginePostgres, DB: pool, close: pool.Close}
	if old, loaded := stormPools.Swap(sqlDB, s); loaded {
		old.(*Storm).close()
	}
	return nil
}

// ReleaseStorm closes the executor paired with sqlDB, if any. The *sql.DB
// itself is the caller's to close.
func ReleaseStorm(sqlDB *sql.DB) {
	if sqlDB == nil {
		return
	}
	if s, ok := stormPools.LoadAndDelete(sqlDB); ok {
		s.(*Storm).close()
	}
}

// stormDSN drops the settings only pgx understands. caduceus refuses a
// parameter it does not know rather than forwarding it to the server.
func stormDSN(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return dsn
	}
	q := u.Query()
	q.Del("default_query_exec_mode")
	u.RawQuery = q.Encode()
	return u.String()
}

func isPostgresDriver(sqlDB *sql.DB) bool {
	return strings.Contains(strings.ToLower(fmt.Sprintf("%T", sqlDB.Driver())), "stdlib")
}

// Close closes sqlDB and the storm executor opened beside it. A handle from
// Connect is closed with this rather than its own Close, which would leave
// storm's PostgreSQL pool and its connections open.
func Close(sqlDB *sql.DB) error {
	ReleaseStorm(sqlDB)
	return sqlDB.Close()
}
