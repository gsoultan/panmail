//! panmail's schema migrations, applied to PostgreSQL exactly as v2 applies
//! them, so a database either one migrated is a database the other reads.
//!
//! * The SQL is v2's own files, `internal/migrate/sql`, embedded at build time.
//! * The same `{{TOKEN}}` types, the same comment stripping and splitting on
//!   `;`, one savepoint per statement, and "already exists" taken as done.
//! * The same `schema_migrations (version, applied_at)` table, the same
//!   advisory lock (`0x70616e6d`, "panm"), so a v2 and a v3 gateway starting
//!   together on one database never migrate at once.
//! * v2's migrations written in Go are listed in [`GO_MIGRATIONS`]. The only
//!   one so far rewrites SQLite values and does nothing on PostgreSQL, so it is
//!   recorded as applied and nothing runs.
#![forbid(unsafe_code)]

use std::collections::BTreeSet;
use std::fmt;

use dbio_postgres::kinetio::Conn;

include!(concat!(env!("OUT_DIR"), "/migrations.rs"));

/// The advisory lock key v2 takes around a migration run.
pub const LOCK_KEY: i64 = 0x7061_6e6d;

/// v2's migrations written in Go, by version and name. On PostgreSQL they do
/// nothing, and v2 still records them.
pub const GO_MIGRATIONS: &[(u32, &str)] = &[(26, "sqlite_storm_values")];

/// One migration: its version, its name and its SQL (empty for the Go ones).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Migration {
    /// The number in the file name.
    pub version: u32,
    /// The rest of the file name.
    pub name: &'static str,
    /// The SQL as written, before the type tokens are replaced.
    pub body: &'static str,
}

/// Every migration, in version order.
///
/// # Errors
/// A version used twice, which v2 refuses too.
pub fn migrations() -> Result<Vec<Migration>, Error> {
    let mut all: Vec<Migration> = SQL_FILES
        .iter()
        .map(|&(version, name, body)| Migration { version, name, body })
        .chain(GO_MIGRATIONS.iter().map(|&(version, name)| Migration {
            version,
            name,
            body: "",
        }))
        .collect();
    all.sort_by_key(|m| m.version);
    for pair in all.windows(2) {
        if let [a, b] = pair
            && a.version == b.version
        {
            return Err(Error::Duplicate(a.version));
        }
    }
    Ok(all)
}

/// The SQL of a migration body as PostgreSQL runs it: the type tokens
/// replaced, whole-line `--` comments dropped, split on `;`, each statement
/// trimmed. The same steps in the same order as v2's `typesFor` and
/// `splitStatements`, because a statement v2 runs and v3 does not (or the
/// other way round) is a schema that differs.
pub fn statements(body: &str) -> Vec<String> {
    let replaced = body
        .replace("{{JSON}}", "JSONB")
        .replace("{{UUID}}", "UUID")
        .replace("{{TIMESTAMP}}", "TIMESTAMP WITH TIME ZONE")
        .replace("{{BYTES}}", "BYTEA")
        .replace("{{PG_ONLY}}", "");

    let mut stripped = String::with_capacity(replaced.len());
    for line in replaced.split('\n') {
        if line.trim().starts_with("--") {
            continue;
        }
        stripped.push_str(line);
        stripped.push('\n');
    }

    stripped
        .split(';')
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_owned)
        .collect()
}

/// Whether a failed statement means "already done": an object that already
/// exists. v2 matches the message; SQLSTATE class 42 "duplicate_*" codes are
/// checked first so a localized server message still counts.
pub fn is_benign(err: &dbio_postgres::Error) -> bool {
    let Some(db) = err.as_db() else { return false };
    const DUPLICATE: &[&str] = &["42P07", "42701", "42710", "42P06", "42723", "42P04", "42712"];
    if DUPLICATE.contains(&db.code.as_str()) {
        return true;
    }
    let msg = db.message.to_lowercase();
    msg.contains("already exists") || msg.contains("duplicate column")
}

/// What a run did.
#[derive(Debug, Default, Clone, PartialEq, Eq)]
pub struct Report {
    /// Versions applied by this run, in order.
    pub applied: Vec<u32>,
    /// Versions that were already recorded.
    pub already: usize,
}

/// Why a run stopped. Everything applied before the failing migration stays
/// applied; the failing one is rolled back whole.
#[derive(Debug)]
pub enum Error {
    /// Two migrations share a version.
    Duplicate(u32),
    /// Taking or reading the migration state failed.
    Setup(&'static str, dbio_postgres::Error),
    /// A statement of a migration failed.
    Statement {
        /// The migration.
        version: u32,
        /// Its name.
        name: &'static str,
        /// The first 120 characters of the statement, on one line.
        statement: String,
        /// What the server said.
        source: dbio_postgres::Error,
    },
    /// Beginning, recording or committing a migration failed.
    Record(u32, &'static str, dbio_postgres::Error),
}

impl fmt::Display for Error {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Error::Duplicate(v) => write!(f, "duplicate migration version {v}"),
            Error::Setup(what, e) => write!(f, "failed to {what}: {e}"),
            Error::Statement {
                version,
                name,
                statement,
                source,
            } => {
                write!(
                    f,
                    "migration {version:04}_{name} failed: {source} (statement: {statement})"
                )
            }
            Error::Record(v, name, e) => write!(f, "migration {v:04}_{name} could not be recorded: {e}"),
        }
    }
}

impl std::error::Error for Error {}

/// Applies every migration `conn` has not recorded, under v2's advisory lock.
///
/// # Errors
/// See [`Error`].
pub async fn run(conn: &mut Conn) -> Result<Report, Error> {
    let all = migrations()?;

    conn.batch_execute(&format!("SELECT pg_advisory_lock({LOCK_KEY})"))
        .await
        .map_err(|e| Error::Setup("acquire the migration lock", e))?;
    let result = run_locked(conn, &all).await;
    // A failure to unlock is harmless: the lock goes with the connection,
    // which the caller drops after a run.
    let _ = conn
        .batch_execute(&format!("SELECT pg_advisory_unlock({LOCK_KEY})"))
        .await;
    result
}

async fn run_locked(conn: &mut Conn, all: &[Migration]) -> Result<Report, Error> {
    conn.batch_execute(
        "CREATE TABLE IF NOT EXISTS schema_migrations (
            version INTEGER PRIMARY KEY,
            applied_at TIMESTAMP WITH TIME ZONE NOT NULL
        )",
    )
    .await
    .map_err(|e| Error::Setup("prepare the migration table", e))?;

    let applied = applied_versions(conn)
        .await
        .map_err(|e| Error::Setup("read applied migrations", e))?;

    let mut report = Report::default();
    for m in all {
        if applied.contains(&m.version) {
            report.already += 1;
            continue;
        }
        if let Err(e) = apply(conn, m).await {
            let _ = conn.batch_execute("ROLLBACK").await;
            return Err(e);
        }
        report.applied.push(m.version);
    }
    Ok(report)
}

/// The versions `schema_migrations` records.
///
/// # Errors
/// The query's.
pub async fn applied_versions(conn: &mut Conn) -> Result<BTreeSet<u32>, dbio_postgres::Error> {
    let mut set = BTreeSet::new();
    let mut rows = conn.query("SELECT version FROM schema_migrations", &()).await?;
    while let Some(row) = rows.next().await? {
        let v: i32 = row.get(0)?;
        if let Ok(v) = u32::try_from(v) {
            set.insert(v);
        }
    }
    Ok(set)
}

async fn apply(conn: &mut Conn, m: &Migration) -> Result<(), Error> {
    let record = |e| Error::Record(m.version, m.name, e);
    conn.batch_execute("BEGIN").await.map_err(record)?;

    for stmt in statements(m.body) {
        conn.batch_execute("SAVEPOINT migration_statement")
            .await
            .map_err(record)?;
        if let Err(e) = conn.batch_execute(&stmt).await {
            if !is_benign(&e) {
                return Err(Error::Statement {
                    version: m.version,
                    name: m.name,
                    statement: summarize(&stmt),
                    source: e,
                });
            }
            conn.batch_execute("ROLLBACK TO SAVEPOINT migration_statement")
                .await
                .map_err(record)?;
        }
        conn.batch_execute("RELEASE SAVEPOINT migration_statement")
            .await
            .map_err(record)?;
    }

    let version = i32::try_from(m.version).unwrap_or(i32::MAX);
    conn.execute(
        "INSERT INTO schema_migrations (version, applied_at) VALUES ($1, now())",
        &(version,),
    )
    .await
    .map_err(record)?;
    conn.batch_execute("COMMIT").await.map_err(record)?;
    Ok(())
}

fn summarize(stmt: &str) -> String {
    let flat = stmt.split_whitespace().collect::<Vec<_>>().join(" ");
    match flat.char_indices().nth(120) {
        Some((i, _)) => format!("{}…", flat.get(..i).unwrap_or_default()),
        None => flat,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn every_v2_file_is_embedded_in_order() {
        let all = migrations().unwrap();
        assert!(all.len() >= 34, "{} migrations", all.len());
        assert_eq!(all.first().map(|m| m.name), Some("baseline"));
        assert!(all.windows(2).all(|w| w[0].version < w[1].version));
        assert!(all.iter().any(|m| m.name == "provider_responses"));
        // The Go migration's number is not also used by a file.
        assert_eq!(all.iter().filter(|m| m.version == 26).count(), 1);
    }

    #[test]
    fn tokens_comments_and_splitting_follow_v2() {
        let body = "-- a comment; with a semicolon\nCREATE TABLE t (id {{UUID}}, at {{TIMESTAMP}}, j {{JSON}}, b {{BYTES}}); \n\n{{PG_ONLY}}CREATE INDEX i ON t (id);\n   -- indented comment\n";
        assert_eq!(
            statements(body),
            vec![
                "CREATE TABLE t (id UUID, at TIMESTAMP WITH TIME ZONE, j JSONB, b BYTEA)",
                "CREATE INDEX i ON t (id)",
            ]
        );
    }

    #[test]
    fn a_trailing_comment_stays_as_v2_leaves_it() {
        assert_eq!(statements("SELECT 1 -- trailing\n;"), vec!["SELECT 1 -- trailing"]);
    }

    #[test]
    fn long_statements_are_summarized_on_one_line() {
        let s = summarize(&format!("CREATE\n  TABLE {}", "x".repeat(200)));
        assert!(s.ends_with('…') && !s.contains('\n'));
        assert_eq!(s.chars().count(), 121);
    }
}
