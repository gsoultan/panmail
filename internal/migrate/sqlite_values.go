package migrate

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
)

// stormValuesVersion is the step that rewrites a SQLite database's stored
// values into the form storm reads and writes. It has no SQL file: it reads
// each value and decides what it is, which SQL cannot do for the timestamps.
const stormValuesVersion = 26

// goMigrations are the steps written in Go rather than SQL. They are ordered
// with the files by version.
var goMigrations = []migration{{
	version: stormValuesVersion,
	name:    "sqlite_storm_values",
	before:  backupBeforeStormValues,
	run:     rewriteForStorm,
}}

// stormTimestampFormat is the one shape storm stores a time in on SQLite.
// It must match storm's runtime/sqlitedrv.TimestampFormat: SQLite compares
// times as text, so every row has to share the shape for an ORDER BY or a
// range to mean what it says.
const stormTimestampFormat = "2006-01-02T15:04:05.000000000Z"

// stormColumns are the columns rewriteForStorm converts: on SQLite, the
// {{UUID}} token renders as VARCHAR(36) and {{TIMESTAMP}} as DATETIME, and
// nothing else is declared either way.
const (
	sqliteUUIDType = "VARCHAR(36)"
	sqliteTimeType = "DATETIME"
)

// stormColumn is one column to convert.
type stormColumn struct {
	table, column string
	isUUID        bool
}

// stormColumnsOf lists the uuid and timestamp columns of every table but the
// migration record, which storm does not read.
func stormColumnsOf(ctx context.Context, q execQuerier) ([]stormColumn, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT name FROM sqlite_master WHERE type = 'table'
		   AND name NOT LIKE 'sqlite_%' AND name <> 'schema_migrations' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		tables = append(tables, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var cols []stormColumn
	for _, table := range tables {
		info, err := q.QueryContext(ctx, `SELECT name, type FROM pragma_table_info(?)`, table)
		if err != nil {
			return nil, err
		}
		for info.Next() {
			var name, declared string
			if err := info.Scan(&name, &declared); err != nil {
				info.Close()
				return nil, err
			}
			switch strings.ToUpper(strings.TrimSpace(declared)) {
			case sqliteUUIDType:
				cols = append(cols, stormColumn{table: table, column: name, isUUID: true})
			case sqliteTimeType:
				cols = append(cols, stormColumn{table: table, column: name})
			}
		}
		info.Close()
		if err := info.Err(); err != nil {
			return nil, err
		}
	}
	return cols, nil
}

// pendingFilter selects the values of a column still in the old form: a uuid
// still written as text, a time not in storm's shape.
func (c stormColumn) pendingFilter() string {
	col := quoteIdent(c.column)
	if c.isUUID {
		return "typeof(" + col + ") = 'text'"
	}
	return "typeof(" + col + ") = 'text' AND NOT (length(" + col + ") = 30 AND substr(" + col +
		", 11, 1) = 'T' AND substr(" + col + ", 30, 1) = 'Z')"
}

// needsStormValues reports whether any value is still in the old form. A new
// database, and one already converted, has none.
func needsStormValues(ctx context.Context, q execQuerier) (bool, error) {
	cols, err := stormColumnsOf(ctx, q)
	if err != nil {
		return false, err
	}
	for _, c := range cols {
		rows, err := q.QueryContext(ctx,
			"SELECT 1 FROM "+quoteIdent(c.table)+" WHERE "+c.pendingFilter()+" LIMIT 1")
		if err != nil {
			return false, err
		}
		found := rows.Next()
		rows.Close()
		if err := rows.Err(); err != nil {
			return false, err
		}
		if found {
			return true, nil
		}
	}
	return false, nil
}

// backupBeforeStormValues copies the database file aside before its values
// are rewritten, so the step that cannot be taken back by a restart can be
// taken back by restoring the copy.
//
// Outside the step's transaction because VACUUM cannot run inside one, and
// only when there is something to convert, so a new database is not copied.
func backupBeforeStormValues(ctx context.Context, conn *sql.Conn, dialect string) error {
	if strings.ToLower(dialect) != DialectSQLite {
		return nil
	}
	needed, err := needsStormValues(ctx, conn)
	if err != nil || !needed {
		return err
	}

	var file string
	rows, err := conn.QueryContext(ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'`)
	if err != nil {
		return err
	}
	if rows.Next() {
		if err := rows.Scan(&file); err != nil {
			rows.Close()
			return err
		}
	}
	rows.Close()
	if file == "" {
		// An in-memory database has no file to copy and nothing to lose.
		return nil
	}

	dest := fmt.Sprintf("%s.before-storm-%s", file, time.Now().UTC().Format("20060102T150405Z"))
	if _, err := os.Stat(dest); err == nil {
		return fmt.Errorf("a backup is already at %s; move it aside and start again", dest)
	}
	slog.Info("copying the database before converting its values for storm", "backup", dest)
	if _, err := conn.ExecContext(ctx, "VACUUM INTO ?", dest); err != nil {
		return fmt.Errorf("could not copy the database to %s before converting it: %w", dest, err)
	}
	return nil
}

// rewriteForStorm converts every stored uuid and time to storm's form, in the
// step's transaction.
//
// A uuid becomes its 16 bytes: storm binds an id as bytes, and a text id never
// equals a byte one. A time becomes UTC in one fixed-width layout: storm
// compares times as text, and the old rows hold whatever the driver wrote —
// often Go's String() form with a zone name and a monotonic clock reading.
//
// Foreign keys are checked at commit rather than per row, because a parent's
// id and its children's references change in separate statements and agree
// again only when both have run.
//
// A value that is neither cannot be stored in storm's form, and the step stops
// on it rather than leaving a row that no query can find.
func rewriteForStorm(ctx context.Context, tx *sql.Tx, dialect string) error {
	if strings.ToLower(dialect) != DialectSQLite {
		return nil
	}
	if _, err := tx.ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
		return err
	}
	cols, err := stormColumnsOf(ctx, tx)
	if err != nil {
		return err
	}

	for _, c := range cols {
		n, err := rewriteColumn(ctx, tx, c)
		if err != nil {
			return fmt.Errorf("%s.%s: %w", c.table, c.column, err)
		}
		if n > 0 {
			slog.Info("converted stored values for storm", "table", c.table, "column", c.column, "rows", n)
		}
	}
	return nil
}

func rewriteColumn(ctx context.Context, tx *sql.Tx, c stormColumn) (int, error) {
	type pending struct {
		rowid int64
		value string
	}
	rows, err := tx.QueryContext(ctx,
		"SELECT rowid, "+quoteIdent(c.column)+" FROM "+quoteIdent(c.table)+" WHERE "+c.pendingFilter())
	if err != nil {
		return 0, err
	}
	var all []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.rowid, &p.value); err != nil {
			rows.Close()
			return 0, err
		}
		all = append(all, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(all) == 0 {
		return 0, nil
	}

	update, err := tx.PrepareContext(ctx,
		"UPDATE "+quoteIdent(c.table)+" SET "+quoteIdent(c.column)+" = ? WHERE rowid = ?")
	if err != nil {
		return 0, err
	}
	defer update.Close()

	for _, p := range all {
		var value any
		switch {
		case c.isUUID && strings.TrimSpace(p.value) == "":
			// An empty optional id written as text rather than as NULL.
			value = nil
		case c.isUUID:
			id, err := uuid.Parse(strings.TrimSpace(p.value))
			if err != nil {
				return 0, fmt.Errorf("row %d holds %q, which is not a uuid", p.rowid, p.value)
			}
			value = id[:]
		default:
			at, ok := parseLegacyTime(p.value)
			if !ok {
				return 0, fmt.Errorf("row %d holds %q, which is not a time", p.rowid, p.value)
			}
			value = at.UTC().Format(stormTimestampFormat)
		}
		if _, err := update.ExecContext(ctx, value, p.rowid); err != nil {
			return 0, fmt.Errorf("row %d: %w", p.rowid, err)
		}
	}
	return len(all), nil
}

// legacyTimeLayouts are the shapes a time was written in before storm: by the
// SQLite driver (Go's String() form, with or without fractional seconds), by
// hand as RFC 3339, and by SQLite's own CURRENT_TIMESTAMP.
var legacyTimeLayouts = []string{
	"2006-01-02 15:04:05.999999999 -0700 MST",
	"2006-01-02 15:04:05.999999999 -0700",
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02T15:04:05.999999999-07:00",
	time.RFC3339Nano,
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04",
	"2006-01-02",
}

// parseLegacyTime reads a time in any shape the old rows hold. One without a
// zone is UTC, which is what SQLite's own clock writes.
func parseLegacyTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	// Go's String() appends the monotonic clock reading, which means nothing
	// outside the process that wrote it. Either sign: a time computed by
	// subtracting from now renders as "m=-1.5".
	if i := strings.Index(raw, " m="); i != -1 {
		raw = raw[:i]
	}
	for _, layout := range legacyTimeLayouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
