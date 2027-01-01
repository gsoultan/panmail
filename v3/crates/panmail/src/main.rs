//! The panmail gateway, v3.
//!
//! What runs so far: it reads a v2 install's `db_config.yaml`, opens its
//! PostgreSQL database through dbio on kinetio, brings the schema up to date
//! with the same migrations v2 runs, and serves `/healthz` and `/readyz` on
//! every core. The RPC services come next; see `v3/README.md`.
//!
//! ```text
//! panmail [--config PATH]    serve (PORT, default 8080)
//! panmail migrate [--config PATH]
//! panmail --version
//! ```
#![forbid(unsafe_code)]

mod db;
mod health;

use std::path::PathBuf;
use std::process::ExitCode;

/// Set by the release build; `development` otherwise, as in v2.
const VERSION: &str = match option_env!("PANMAIL_VERSION") {
    Some(v) => v,
    None => "development",
};

const DEFAULT_PORT: &str = "8080";

#[derive(Debug, PartialEq, Eq)]
enum Command {
    Serve,
    Migrate,
    Version,
}

#[derive(Debug, PartialEq, Eq)]
struct Args {
    command: Command,
    config: Option<PathBuf>,
}

fn parse_args(mut args: impl Iterator<Item = String>) -> Result<Args, String> {
    let mut parsed = Args {
        command: Command::Serve,
        config: None,
    };
    let mut first = true;
    while let Some(arg) = args.next() {
        match arg.as_str() {
            "migrate" if first => parsed.command = Command::Migrate,
            "--version" | "-version" => parsed.command = Command::Version,
            "--config" | "-config" => {
                parsed.config = Some(args.next().ok_or("--config needs a path")?.into());
            }
            other => match other
                .strip_prefix("--config=")
                .or_else(|| other.strip_prefix("-config="))
            {
                Some(path) => parsed.config = Some(path.into()),
                None => return Err(format!("unknown argument {other:?}")),
            },
        }
        first = false;
    }
    Ok(parsed)
}

fn main() -> ExitCode {
    let args = match parse_args(std::env::args().skip(1)) {
        Ok(a) => a,
        Err(e) => {
            eprintln!("panmail: {e}\nusage: panmail [migrate] [--config PATH] | panmail --version");
            return ExitCode::from(2);
        }
    };
    if args.command == Command::Version {
        println!("Panmail Gateway v{VERSION}");
        return ExitCode::SUCCESS;
    }
    match run(args) {
        Ok(()) => ExitCode::SUCCESS,
        Err(e) => {
            eprintln!("panmail: {e}");
            ExitCode::FAILURE
        }
    }
}

fn run(args: Args) -> Result<(), String> {
    let path = match args.config {
        Some(p) => p,
        None => panmail_config::default_path().map_err(|e| e.to_string())?,
    };
    let Some(cfg) = panmail_config::load(&path).map_err(|e| e.to_string())? else {
        return Err(format!(
            "{} does not exist. panmail v3 has no setup wizard yet: set the gateway up with v2, then start v3 on the same configuration",
            path.display()
        ));
    };
    cfg.require_postgres().map_err(|e| e.to_string())?;

    // The keyring is not used yet, but a data key that does not parse is a
    // configuration error today, not when the first provider is read.
    match cfg.data_key() {
        Ok(key) => {
            let ring =
                panmail_secrets::Keyring::new(&key, &cfg.retired_data_keys()).map_err(|e| format!("data key: {e}"))?;
            eprintln!("panmail: stored credentials use key {}", ring.primary_key_id());
        }
        Err(_) => eprintln!("panmail: no data key configured; stored credentials cannot be read"),
    }

    let pg = db::pg_config(&cfg.database)?;

    let report = kinetio::block_on(async {
        let mut conn = dbio_postgres::kinetio::Conn::connect_config(&pg)
            .await
            .map_err(|e| format!("cannot connect to PostgreSQL: {e}"))?;
        panmail_migrate::run(&mut conn).await.map_err(|e| e.to_string())
    })?;
    eprintln!(
        "panmail: schema up to date ({} migrations applied now, {} already)",
        report.applied.len(),
        report.already
    );
    if args.command == Command::Migrate {
        return Ok(());
    }

    let port = std::env::var("PORT")
        .ok()
        .filter(|p| !p.is_empty())
        .unwrap_or_else(|| DEFAULT_PORT.into());
    let server = kinetio_http::Server::bind(format!("0.0.0.0:{port}"))
        .map_err(|e| format!("cannot listen on port {port}: {e}"))?;
    let max_conns = cfg.database.max_open_conns();
    eprintln!("panmail: v{VERSION} listening on :{port}");
    server
        .serve(|core| health::router(db::core_pool(&pg, max_conns, core)))
        .map_err(|e| e.to_string())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn args(list: &[&str]) -> Result<Args, String> {
        parse_args(list.iter().map(|s| (*s).to_owned()))
    }

    #[test]
    fn arguments_read_as_v2_spells_them() {
        assert_eq!(
            args(&[]).unwrap(),
            Args {
                command: Command::Serve,
                config: None
            }
        );
        assert_eq!(
            args(&["-config", "/etc/p.yaml"]).unwrap().config,
            Some("/etc/p.yaml".into())
        );
        assert_eq!(args(&["--config=/x"]).unwrap().config, Some("/x".into()));
        assert_eq!(args(&["-version"]).unwrap().command, Command::Version);
        assert_eq!(args(&["migrate", "--config", "/x"]).unwrap().command, Command::Migrate);
        assert!(args(&["--config"]).is_err());
        assert!(args(&["--bogus"]).is_err());
        assert!(
            args(&["--config", "/x", "migrate"]).is_err(),
            "migrate is a subcommand, first"
        );
    }
}
