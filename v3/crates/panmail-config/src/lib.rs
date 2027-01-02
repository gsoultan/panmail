//! panmail's configuration file, `db_config.yaml`, read exactly as v2 reads
//! it: the same keys, the same defaults, the same `enc:` database password
//! and the same one-time retention upgrade. v3 reads a v2 install's file as
//! it stands; nothing has to be rewritten to upgrade.
//!
//! The file is found at `--config`, or at `~/.panmail/db_config.yaml`.
#![forbid(unsafe_code)]

use std::fmt;
use std::path::{Path, PathBuf};

use serde::Deserialize;

pub use panmail_secrets::Error as SecretError;

/// The whole file.
#[derive(Clone, Default, Deserialize, PartialEq, Eq)]
#[serde(default)]
pub struct Config {
    /// Where the database is.
    pub database: Database,
    /// The session-token key.
    pub auth: Auth,
    /// Seed values for the settings that now live in the database.
    pub app: App,
    /// The key stored credentials are encrypted with.
    pub secrets: Secrets,
}

/// `database:`. The keys are v2's `pkg/db.Config`, lower-cased by its YAML
/// library where they carry no tag.
#[derive(Clone, Default, Deserialize, PartialEq, Eq)]
#[serde(default)]
pub struct Database {
    /// `postgres` is the only type v3 runs on. v2 also took `sqlite`.
    #[serde(rename = "type")]
    pub kind: String,
    /// Host name or address.
    pub host: String,
    /// TCP port.
    pub port: u16,
    /// Role to log in as.
    pub user: String,
    /// In the clear once loaded; `enc:...` in the file.
    pub password: String,
    /// Database name.
    pub dbname: String,
    /// The SQLite file, for a v2 SQLite install.
    pub filepath: String,
    /// v2's connection ceiling; 0 means its default of 25.
    pub max_open_conns: u32,
    /// libpq's sslmode; empty means `prefer`, as in v2.
    pub ssl_mode: String,
}

impl fmt::Debug for Database {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("Database")
            .field("kind", &self.kind)
            .field("host", &self.host)
            .field("port", &self.port)
            .field("user", &self.user)
            .field("password", &if self.password.is_empty() { "" } else { "<redacted>" })
            .field("dbname", &self.dbname)
            .field("filepath", &self.filepath)
            .field("max_open_conns", &self.max_open_conns)
            .field("ssl_mode", &self.ssl_mode)
            .finish()
    }
}

impl Database {
    /// v2's default connection ceiling, used when the file gives none.
    pub const DEFAULT_MAX_OPEN_CONNS: u32 = 25;

    /// The sslmode to connect with: the file's, or `prefer`.
    pub fn ssl_mode(&self) -> &str {
        if self.ssl_mode.is_empty() {
            "prefer"
        } else {
            &self.ssl_mode
        }
    }

    /// The connection ceiling: the file's, or 25.
    pub fn max_open_conns(&self) -> u32 {
        if self.max_open_conns == 0 {
            Self::DEFAULT_MAX_OPEN_CONNS
        } else {
            self.max_open_conns
        }
    }
}

/// `auth:`.
#[derive(Clone, Default, Deserialize, PartialEq, Eq)]
#[serde(default)]
pub struct Auth {
    /// 32 bytes in hex: the PASETO v2.local key, and the key the database
    /// password in this file is encrypted with.
    pub symmetric_key: String,
}

impl fmt::Debug for Auth {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("Auth").field("symmetric_key", &"<redacted>").finish()
    }
}

/// `app:`. Seed values, copied into the database by the first gateway that
/// starts and never read again after that. Every retention is in days and
/// zero means forever.
#[derive(Clone, Debug, Default, Deserialize, PartialEq, Eq)]
#[serde(default)]
pub struct App {
    /// The gateway's public URL.
    pub base_url: String,
    /// 2 on every file v2 has written since per-class retention; absent before.
    pub retention_schema: u32,
    /// Delivery events; absent means the default of 14.
    pub log_retention_days: Option<u32>,
    /// Webhook notifications; absent means the default of 7.
    pub webhook_retention_days: Option<u32>,
    /// Message bodies and attachments.
    pub message_retention_days: u32,
    /// Permanently failed outbox rows.
    pub outbox_retention_days: u32,
    /// The gateway's own log.
    pub app_log_retention_days: u32,
    /// Received mail.
    pub inbound_retention_days: u32,
    /// Archived delivery events.
    pub archive_retention_days: u32,
    /// Messages held for review.
    pub quarantine_retention_days: u32,
    /// Hour and day counters.
    pub analytics_retention_days: u32,
    /// Outbox retry delays, as Go durations ("1m", "5m").
    pub retry_pattern: Vec<String>,
}

/// `secrets:`.
#[derive(Clone, Default, Deserialize, PartialEq, Eq)]
#[serde(default)]
pub struct Secrets {
    /// The data key, unless `PANMAIL_SECRET_KEY` gives it.
    pub data_key: String,
    /// Keys an interrupted key change is still moving values off.
    pub retired_data_keys: Vec<String>,
}

impl fmt::Debug for Secrets {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("Secrets")
            .field("data_key", &if self.data_key.is_empty() { "" } else { "<redacted>" })
            .field("retired_data_keys", &self.retired_data_keys.len())
            .finish()
    }
}

impl fmt::Debug for Config {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("Config")
            .field("database", &self.database)
            .field("auth", &self.auth)
            .field("app", &self.app)
            .field("secrets", &self.secrets)
            .finish()
    }
}

/// Why the file could not be used.
#[derive(Debug)]
pub enum Error {
    /// The file exists and could not be read.
    Read(PathBuf, std::io::Error),
    /// It is not the YAML v2 writes.
    Parse(PathBuf, serde_norway::Error),
    /// The `enc:` database password does not open with `auth.symmetric_key`.
    Password(SecretError),
    /// No home directory to find `~/.panmail` in.
    NoHome,
    /// A database v3 does not run on.
    Unsupported(String),
}

impl fmt::Display for Error {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Error::Read(p, e) => write!(f, "cannot read {}: {e}", p.display()),
            Error::Parse(p, e) => write!(f, "{} is not a valid panmail configuration: {e}", p.display()),
            Error::Password(e) => write!(f, "failed to decrypt database password: {e}"),
            Error::NoHome => f.write_str("cannot find the home directory; pass --config"),
            Error::Unsupported(m) => f.write_str(m),
        }
    }
}

impl std::error::Error for Error {}

/// The default path, `~/.panmail/db_config.yaml`.
///
/// # Errors
/// [`Error::NoHome`] when neither `HOME` nor `USERPROFILE` is set.
pub fn default_path() -> Result<PathBuf, Error> {
    let home = std::env::var_os("HOME")
        .filter(|h| !h.is_empty())
        .or_else(|| std::env::var_os("USERPROFILE").filter(|h| !h.is_empty()))
        .ok_or(Error::NoHome)?;
    Ok(PathBuf::from(home).join(".panmail").join("db_config.yaml"))
}

/// Reads the file at `path`. `Ok(None)` means it does not exist: a first run,
/// which v2 answers with the setup wizard.
///
/// # Errors
/// See [`Error`].
pub fn load(path: &Path) -> Result<Option<Config>, Error> {
    let data = match std::fs::read(path) {
        Ok(d) => d,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(None),
        Err(e) => return Err(Error::Read(path.to_owned(), e)),
    };
    parse(&data).map(Some).map_err(|e| match e {
        ParseError::Yaml(e) => Error::Parse(path.to_owned(), e),
        ParseError::Password(e) => Error::Password(e),
    })
}

/// Why [`parse`] failed.
#[derive(Debug)]
pub enum ParseError {
    /// Not valid YAML of this shape.
    Yaml(serde_norway::Error),
    /// The database password does not decrypt.
    Password(SecretError),
}

/// Parses the file's bytes, decrypts the database password and applies v2's
/// retention upgrade.
///
/// # Errors
/// See [`ParseError`].
pub fn parse(data: &[u8]) -> Result<Config, ParseError> {
    // An empty file is an empty document to Go's yaml and an error to serde.
    let mut cfg: Config = if data.iter().all(u8::is_ascii_whitespace) {
        Config::default()
    } else {
        serde_norway::from_slice(data).map_err(ParseError::Yaml)?
    };
    migrate_retention(&mut cfg);

    if !cfg.auth.symmetric_key.is_empty()
        && let Some(cipher) = cfg
            .database
            .password
            .strip_prefix(panmail_secrets::config_password::PREFIX)
    {
        cfg.database.password =
            panmail_secrets::config_password::decrypt(cipher, &cfg.auth.symmetric_key).map_err(ParseError::Password)?;
    }
    Ok(cfg)
}

/// The retention encoding v2 writes; see [`App::retention_schema`].
pub const CURRENT_RETENTION_SCHEMA: u32 = 2;

/// Before per-class retention, every file the setup wizard wrote said
/// `log_retention_days: 0` meaning "not configured". A file without the
/// schema marker is one of those, so its zero is dropped and the default
/// applies, exactly as v2's `migrateRetention` does.
fn migrate_retention(cfg: &mut Config) {
    if cfg.app.retention_schema >= CURRENT_RETENTION_SCHEMA {
        return;
    }
    if cfg.app.log_retention_days == Some(0) {
        cfg.app.log_retention_days = None;
    }
}

impl Config {
    /// Refuses a database v3 does not run on, with what to do instead.
    ///
    /// # Errors
    /// [`Error::Unsupported`] for anything but `postgres`.
    pub fn require_postgres(&self) -> Result<(), Error> {
        match self.database.kind.as_str() {
            "postgres" => Ok(()),
            "sqlite" => Err(Error::Unsupported(
                "this install uses SQLite, which panmail v3 does not support. Move it to \
                 PostgreSQL on panmail v2 first, then upgrade"
                    .to_owned(),
            )),
            other => Err(Error::Unsupported(format!(
                "unsupported database type: {other:?}; panmail v3 runs on PostgreSQL (type postgres)"
            ))),
        }
    }

    /// The key stored credentials are encrypted with: `PANMAIL_SECRET_KEY`,
    /// else the file's `secrets.data_key`, as in v2.
    ///
    /// # Errors
    /// [`SecretError::NoKey`] when neither gives one.
    pub fn data_key(&self) -> Result<String, SecretError> {
        data_key_from(std::env::var(panmail_secrets::ENV_KEY_NAME).ok(), self)
    }

    /// The decrypt-only keys: `PANMAIL_SECRET_KEYS_RETIRED`, then the file's.
    pub fn retired_data_keys(&self) -> Vec<String> {
        let env = std::env::var(panmail_secrets::ENV_RETIRED_KEYS_NAME).unwrap_or_default();
        let mut keys = panmail_secrets::parse_retired_keys(&env);
        keys.extend(self.secrets.retired_data_keys.iter().cloned());
        keys
    }
}

fn data_key_from(env: Option<String>, cfg: &Config) -> Result<String, SecretError> {
    match env {
        Some(k) if !k.is_empty() => Ok(k),
        _ if !cfg.secrets.data_key.is_empty() => Ok(cfg.secrets.data_key.clone()),
        _ => Err(SecretError::NoKey),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_pre_schema_zero_means_not_configured() {
        let cfg = parse(b"app:\n  log_retention_days: 0\n  webhook_retention_days: 0\n").unwrap();
        assert_eq!(cfg.app.log_retention_days, None);
        // Only the log retention changed meaning; v2 leaves the webhook one.
        assert_eq!(cfg.app.webhook_retention_days, Some(0));
    }

    #[test]
    fn a_marked_zero_means_forever() {
        let cfg = parse(b"app:\n  retention_schema: 2\n  log_retention_days: 0\n").unwrap();
        assert_eq!(cfg.app.log_retention_days, Some(0));
    }

    #[test]
    fn an_explicit_fourteen_survives_either_way() {
        let cfg = parse(b"app:\n  log_retention_days: 14\n").unwrap();
        assert_eq!(cfg.app.log_retention_days, Some(14));
    }

    #[test]
    fn empty_and_unknown_keys_are_fine_as_in_v2() {
        assert_eq!(parse(b"").unwrap(), Config::default());
        let cfg = parse(b"database:\n  type: postgres\n  some_future_key: 1\nextra: true\n").unwrap();
        assert_eq!(cfg.database.kind, "postgres");
    }

    #[test]
    fn defaults_are_v2s() {
        let db = Database::default();
        assert_eq!(db.ssl_mode(), "prefer");
        assert_eq!(db.max_open_conns(), 25);
    }

    #[test]
    fn a_plain_password_is_left_alone() {
        let cfg = parse(b"auth:\n  symmetric_key: abcd\ndatabase:\n  password: hunter2\n").unwrap();
        assert_eq!(cfg.database.password, "hunter2");
    }

    #[test]
    fn the_environment_key_wins() {
        let mut cfg = Config::default();
        assert_eq!(data_key_from(None, &cfg), Err(SecretError::NoKey));
        cfg.secrets.data_key = "file".into();
        assert_eq!(data_key_from(Some(String::new()), &cfg).unwrap(), "file");
        assert_eq!(data_key_from(Some("env".into()), &cfg).unwrap(), "env");
    }

    #[test]
    fn only_postgres_is_accepted() {
        let mut cfg = Config::default();
        cfg.database.kind = "sqlite".into();
        let err = cfg.require_postgres().unwrap_err().to_string();
        assert!(err.contains("SQLite") && err.contains("PostgreSQL"), "{err}");
        cfg.database.kind = "mysql".into();
        assert!(cfg.require_postgres().is_err());
        cfg.database.kind = "postgres".into();
        assert!(cfg.require_postgres().is_ok());
    }

    #[test]
    fn debug_output_never_shows_a_secret() {
        let cfg = parse(include_bytes!("../../../fixtures/db_config.yaml")).unwrap();
        let shown = format!("{cfg:?}");
        assert!(!shown.contains(&cfg.database.password));
        assert!(!shown.contains(&cfg.auth.symmetric_key));
        assert!(!shown.contains(&cfg.secrets.data_key));
    }
}
