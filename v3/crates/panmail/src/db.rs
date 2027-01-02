//! The database settings of `db_config.yaml`, as a dbio connection.

use std::time::Duration;

use dbio_postgres::kinetio::{Manager, Pool};
use dbio_postgres::{Config, PoolConfig, SslMode};

/// v2's ping timeout on connect.
const CONNECT_TIMEOUT: Duration = Duration::from_secs(10);

/// The dbio configuration for the file's `database:` section. Built field by
/// field rather than as a URL, so no character of a password needs escaping.
pub(crate) fn pg_config(db: &panmail_config::Database) -> Result<Config, String> {
    let mut cfg = Config::new();
    let port = if db.port == 0 { 5432 } else { db.port };
    let host = if db.host.is_empty() {
        "localhost"
    } else {
        db.host.as_str()
    };
    cfg.host(host, port)
        .user(&db.user)
        .dbname(&db.dbname)
        .application_name("panmail")
        .ssl_mode(ssl_mode(db.ssl_mode())?)
        .connect_timeout(CONNECT_TIMEOUT);
    if !db.password.is_empty() {
        cfg.password(&db.password);
    }
    Ok(cfg)
}

/// libpq's sslmode names. `allow` tries plain text first in libpq; dbio has no
/// such mode, and `prefer` is the closer safe reading.
fn ssl_mode(mode: &str) -> Result<SslMode, String> {
    match mode {
        "disable" => Ok(SslMode::Disable),
        "allow" | "prefer" => Ok(SslMode::Prefer),
        "require" => Ok(SslMode::Require),
        "verify-ca" => Ok(SslMode::VerifyCa),
        "verify-full" => Ok(SslMode::VerifyFull),
        other => Err(format!(
            "database ssl_mode {other:?} is not one of disable, allow, prefer, require, verify-ca, verify-full"
        )),
    }
}

/// One core's pool. v2's `max_open_conns` is the ceiling for the whole
/// process, so it is shared out between the cores, at least one each.
pub(crate) fn core_pool(pg: &Config, max_open_conns: u32, _core: usize) -> Pool {
    let cores = std::thread::available_parallelism().map_or(1, usize::from);
    let total = usize::try_from(max_open_conns).unwrap_or(usize::MAX);
    let config = PoolConfig {
        max_size: (total / cores).max(1),
        ..PoolConfig::default()
    };
    Pool::new(Manager::new(pg.clone()), config)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn every_libpq_sslmode_v2_accepts_maps() {
        for (name, mode) in [
            ("disable", SslMode::Disable),
            ("allow", SslMode::Prefer),
            ("prefer", SslMode::Prefer),
            ("require", SslMode::Require),
            ("verify-ca", SslMode::VerifyCa),
            ("verify-full", SslMode::VerifyFull),
        ] {
            assert_eq!(ssl_mode(name), Ok(mode));
        }
        assert!(ssl_mode("sometimes").is_err());
    }
}
