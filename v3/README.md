# panmail v3

panmail v3 is the gateway rewritten in Rust, on your own stack: the
[kinetio](https://github.com/gsoultan/kinetio) runtime,
[kinetio-http](https://github.com/gsoultan/kinetio-http) for HTTP and RPC,
[dbio](https://github.com/gsoultan/dbio) for PostgreSQL,
[mailo](https://github.com/gsoultan/mailo) for mail and
[TalusDB](https://github.com/gsoultan/talusdb) in place of Pebble.

The v2.x line stays in Go, in the rest of this repository. This folder is a
Cargo workspace of its own. The Go toolchain never reads it: its one Go
program, `fixtures/gen`, is a separate module. It runs in its own CI job
(`.github/workflows/v3.yml`), so work on v2 and v3 never holds the other up.
v3 shares three things with v2 and copies none of them: the protos (`api/`),
the web UI (`web/`) and the SQL migrations (`internal/migrate/sql/`).

## What works

| Piece | State |
|---|---|
| `db_config.yaml` | Read exactly as v2 reads it, including the `enc:` database password and the retention upgrade. Checked against a file v2's `config.Save` wrote. |
| Stored credentials | `enc:v1` and `enc:v2` values, key ids, retired keys and rotation. Checked against values v2's keyring wrote. |
| Migrations | v2's own SQL files, with the same tokens, splitting, savepoints, `schema_migrations` table and advisory lock. `scripts/schema-parity.sh` checks three things: v2 and v3 produce an identical `pg_dump` schema, each finds nothing to do on a database the other migrated, and four v3 processes started together migrate once. |
| PostgreSQL | dbio on kinetio, one pool per core. v2's `max_open_conns` is shared out between the cores. |
| `/healthz`, `/readyz` | Same answers as v2. Readiness makes at most one database round trip a second per core. |
| SQLite | Not supported. A v2 SQLite install is refused with a message to move it to PostgreSQL first. |

Nothing else runs yet: no RPC services, no sending, no UI. The order of the
work, the library choices and the performance gates are in [PLAN.md](PLAN.md).

## Running it

```sh
cargo build --release
./target/release/panmail migrate --config ~/.panmail/db_config.yaml   # schema only
PORT=8080 ./target/release/panmail --config ~/.panmail/db_config.yaml
```

v3 has no setup wizard yet. Point it at the configuration of a v2 install
that already uses PostgreSQL, or at a copy of one.

## Checks

```sh
cargo fmt --all -- --check
cargo clippy --workspace --all-targets -- -D warnings
cargo test --workspace
PANMAIL_TEST_POSTGRES=postgres://user:pass@127.0.0.1:5432/postgres scripts/schema-parity.sh
```

The parity script needs Go, `psql` and `pg_dump`, and a role that can create
databases.

## The v2 fixtures

`fixtures/` holds values that v2's own code wrote: a configuration file saved
by `config.Save` and stored credentials encrypted by `pkg/secrets`. The tests
check that v3 reads them as v2 does. Regenerate them with:

```sh
cd fixtures/gen && go run . fixtures ..
```

CI regenerates them on every run and fails if their readable parts have
moved, so a change on the v2 side that v3 has not caught up with shows up
there.

## Rules

- No `unsafe`, and no `unwrap`, `expect`, `panic!` or slice indexing outside
  tests, as in the libraries. Clippy denies them.
- No Tokio. Every dependency runs on kinetio or does no I/O.
- A v2 database and a v2 configuration file work unchanged. Anything that
  would need a conversion is a decision for the plan, not a side effect.
