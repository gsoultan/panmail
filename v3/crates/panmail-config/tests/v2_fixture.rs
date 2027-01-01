//! The file v2's `config.Save` wrote (`v3/fixtures/db_config.yaml`), read
//! here and compared with what v2's `config.Load` read back from it
//! (`db_config.loaded.json`). Both come from `v3/fixtures/gen`.
#![allow(clippy::unwrap_used, clippy::indexing_slicing)]

use std::path::Path;

use serde_json::Value;

#[test]
fn reads_what_v2_wrote_as_v2_reads_it() {
    let dir = Path::new(env!("CARGO_MANIFEST_DIR")).join("../../fixtures");
    let cfg = panmail_config::load(&dir.join("db_config.yaml")).unwrap().unwrap();
    let want: Value =
        serde_json::from_str(&std::fs::read_to_string(dir.join("db_config.loaded.json")).unwrap()).unwrap();

    let db = &want["Database"];
    assert_eq!(cfg.database.kind, db["Type"]);
    assert_eq!(cfg.database.host, db["Host"]);
    assert_eq!(u64::from(cfg.database.port), db["Port"]);
    assert_eq!(cfg.database.user, db["User"]);
    assert_eq!(
        cfg.database.password, db["Password"],
        "the enc: password decrypts as in v2"
    );
    assert_eq!(cfg.database.dbname, db["DBName"]);
    assert_eq!(cfg.database.filepath, db["FilePath"]);
    assert_eq!(u64::from(cfg.database.max_open_conns), db["MaxOpenConns"]);
    assert_eq!(cfg.database.ssl_mode, db["SSLMode"]);

    assert_eq!(cfg.auth.symmetric_key, want["Auth"]["SymmetricKey"]);

    let app = &want["App"];
    assert_eq!(cfg.app.base_url, app["BaseURL"]);
    assert_eq!(u64::from(cfg.app.retention_schema), app["RetentionSchema"]);
    assert_eq!(
        cfg.app.log_retention_days.map(u64::from),
        app["LogRetentionDays"].as_u64()
    );
    assert_eq!(
        cfg.app.webhook_retention_days.map(u64::from),
        app["WebhookRetentionDays"].as_u64()
    );
    for (ours, key) in [
        (cfg.app.message_retention_days, "MessageRetentionDays"),
        (cfg.app.outbox_retention_days, "OutboxRetentionDays"),
        (cfg.app.app_log_retention_days, "AppLogRetentionDays"),
        (cfg.app.inbound_retention_days, "InboundRetentionDays"),
        (cfg.app.archive_retention_days, "ArchiveRetentionDays"),
        (cfg.app.quarantine_retention_days, "QuarantineRetentionDays"),
        (cfg.app.analytics_retention_days, "AnalyticsRetentionDays"),
    ] {
        assert_eq!(u64::from(ours), app[key], "{key}");
    }
    let pattern: Vec<&str> = app["RetryPattern"]
        .as_array()
        .unwrap()
        .iter()
        .filter_map(Value::as_str)
        .collect();
    assert_eq!(cfg.app.retry_pattern, pattern);

    assert_eq!(cfg.secrets.data_key, want["Secrets"]["DataKey"]);
    assert_eq!(cfg.secrets.retired_data_keys[0], want["Secrets"]["RetiredDataKeys"][0]);
}

#[test]
fn a_missing_file_is_a_first_run() {
    assert!(
        panmail_config::load(Path::new("/nonexistent/db_config.yaml"))
            .unwrap()
            .is_none()
    );
}

#[test]
fn a_password_under_another_key_is_an_error_not_a_blob() {
    let raw = std::fs::read_to_string(Path::new(env!("CARGO_MANIFEST_DIR")).join("../../fixtures/db_config.yaml"))
        .unwrap()
        .replace("000102030405060708090a0b0c0d0e0f", "ffffffffffffffffffffffffffffffff");
    assert!(matches!(
        panmail_config::parse(raw.as_bytes()),
        Err(panmail_config::ParseError::Password(_))
    ));
}
