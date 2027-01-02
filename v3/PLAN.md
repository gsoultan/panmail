# Panmail v3 in Rust: port plan and library choices

Prepared 2026-12-20, against panmail v2.3.4. Updated 2027-01-01 for v2.3.7 and the state of the libraries.

## Status on 2027-01-01

Phase 0's library work is done, and phase 1 has started.

| Item | State |
|---|---|
| kinetio-http: Connect protocol and proto3 JSON | Done (0.2.7): unary and streams in Connect's envelopes, canonical JSON, tested against connect-go |
| kinetio: DNS TXT lookups | Done (0.3.6) |
| mailo: SMTP server, IMAP, POP3, SASL, providers, AWS, bounce, webhooks, HTML, templates | Done (0.1.3) |
| TalusDB: field filters and query language | Done (0.2.2) |
| dbio-postgres on kinetio | Done (0.2.2) |
| panmail-sdk Rust client on kinetio | Done (panmail-sdk #30) |
| Golden fixtures from v2 | Started: config file and stored credentials. Templates, webhook signatures, tracking links, PASETO and TOTP still to come |
| Contract suite against a running gateway | Not started |
| Phase 1 skeleton | Started: `v3/` workspace, config, keyring, migrations with schema parity, `/healthz` and `/readyz` |

The Go line has moved from v2.3.4 to v2.3.7 since this plan was written. v3 has to match that:

- **Provider responses** (migration 0034, the `provider_responses` table and the `ProviderResponse` message). This stores what each provider last answered, per send and per channel, with secrets masked and bodies capped at 16 KiB. v3 writes it in phase 2 for email and in phase 4 for the other channels.
- **WhatsApp:** statuses read from Qontak's broadcast log, Cloud API numbers, and template ids on templates and sends (migration 0033). All of this lands in phase 4.
- The migrations need no extra work. v3 embeds v2's SQL files, so 0033 and 0034 already run, and CI checks every new file v2 adds.

**Keeping v2 undisturbed.** Everything for v3 lives in `v3/`, a Cargo workspace. Its one Go program is a module of its own, so `go build ./...`, `go vet ./...` and govulncheck never reach it. It has its own CI workflow, which runs only when `v3/` or the shared migrations change. v2 work never waits on v3 and never breaks it without CI saying so.

## The short answer

- **v3 is Rust, v2.x stays Go.** v2 moves to a `release/v2` branch and gets fixes only. v3 is built inside the same repository, in a `v3/` Cargo workspace, so it shares `api/` (the protos), `web/` (the React UI) and the SQL migrations with v2 until cutover.
- **The library is your own stack:** kinetio as the runtime, kinetio-http for HTTP, RPC and the HTTP client, mailo in place of gsmail, dbio for Postgres, and TalusDB in place of Pebble. Everything else is chosen so that nothing needs a Tokio runtime, because Tokio-bound crates (reqwest, sqlx, lettre, async-imap, the AWS SDK, gcp_auth) cannot run on kinetio.
- **The wire contract does not change.** The dashboard (connect-es) and both SDKs speak the Connect protocol with JSON. If v3 serves the same Connect JSON at the same paths, the React UI and panmail-sdk need no changes. That makes "Connect protocol in kinetio-http" the first piece of work, ahead of any panmail code.
- **v3 is Postgres only, and opens a v2 Postgres database in place** (same SQL schema and migration table). SQLite is dropped: SQLite installs move to Postgres on v2.4 before upgrading. The Pebble data (events, inbound, logs) needs a one-time export and import.

## What is being ported

| Part | Size | Notes |
|---|---|---|
| Hand-written Go | about 68,000 lines | 33 internal packages + `pkg/` |
| Generated Go (storm ORM, protobuf) | about 215,000 lines | Regenerated, not ported |
| Go tests | about 52,000 lines, ~1,400 tests | Replaced by a contract suite plus Rust unit tests |
| RPC surface | 20 services, 145 RPCs, 1 server stream | `StreamDashboard` |
| SQL migrations | 31 files | Reused unchanged |
| gsmail | about 11,000 lines | Being replaced by mailo |
| qontak-sdk | about 2,500 lines | Needs a Rust port for WhatsApp |
| React UI | about 51,000 lines of TS | Unchanged |

Largest hand-written areas: whatsapp, event, telegram, email, push, auth, emailfilter, webhook, inbound.

## Library map

Your crates cover most of it. The gaps column is the work that must happen in those repositories first.

| Go today | v3 choice | Gaps to close |
|---|---|---|
| goroutines, `net/http` | **kinetio** 0.3 | None for v3. |
| connectrpc/connect-go, grpchealth | **kinetio-http** (`grpc`, gRPC-Web, health, reflection) | Done in 0.2.7: Connect protocol and proto3 canonical JSON. |
| protobuf-go + buf | **kinetio-http-build** codegen from the existing `.proto` files | Check it handles every option the 26 protos use. |
| Embedded UI (`-tags builtui`) | `build.rs` that turns `web/dist` into `include_bytes!` tables, served by kinetio-http with gzip | Small. |
| gsmail SMTP client, pool | **mailo-smtp** (done) | |
| gsmail MIME, DKIM | **mailo-mime**, **mailo-dkim** (done) | |
| gsmail IMAP (IDLE, APPEND), POP3, SASL | **mailo-imap**, **mailo-pop3**, **mailo-sasl** | Done in mailo 0.1.3. |
| gsmail SendGrid, Mailgun, Postmark, SES | **mailo-providers**, **mailo-aws** (SigV4 on aws-lc-rs) on the kinetio-http client | Done in mailo 0.1.3. |
| gsmail bounce (DSN/ARF), provider webhooks | **mailo-bounce**, **mailo-webhook** | Done in mailo 0.1.3. |
| gsmail Outlook conversion | **mailo-html** | Done in mailo 0.1.3. |
| gsmail domain health (SPF, DKIM, DMARC, MX) | kinetio DNS | Done in 0.3.6: TXT lookups. |
| emersion/go-smtp server (SMTP submission) | `mailo-smtp` server module | Done in 0.1.3. |
| aymerick/raymond (Handlebars) | **mailo-template**, Handlebars-compatible | Must render the existing templates identically, including the `.Format`/`.In` date helpers. Fallback: the `handlebars` crate (6.4), which is sync and runtime-free. |
| jackc/pgx | **dbio-postgres** on kinetio (`dbio_postgres::kinetio::Conn` and its per-core pool) | None for Postgres. dbio-mysql also makes the MySQL/MariaDB support that never worked in v2 possible. dbio has no SQLite driver. |
| modernc.org/sqlite | **Dropped in v3.** v2.4 ships a SQLite-to-Postgres copy command. | |
| gsoultan/storm (generated repos) | Hand-written repositories on dbio-postgres, one implementation per table (no more pg/lite mirror) | 35 tables. |
| cockroachdb/pebble | **TalusDB**, called off-core | TalusDB replaces Pebble completely. Events, inbound receipts and gateway logs become TalusDB rows (tenant as the source), and dashboard timeseries become TalusDB aggregations instead of stored counters. TalusDB has no updates or point lookups by design, so the few mutable keys (`latest_events`, `event_id` dedupe, `inbound_idx`) move to small SQL tables, or to TalusDB's planned latest-value table. Lookups by message id or recipient need TalusDB's field filters. Pebble files cannot be read from Rust; see Data migration. |
| crypto/*, x/crypto | **aws-lc-rs** (already in your stack): AES-GCM, HMAC, SHA, RSA, ECDSA, Ed25519, random | |
| x/crypto/bcrypt | **bcrypt** crate 0.19 | Existing `$2a$` hashes verify unchanged. |
| o1egl/paseto v2.local | **pasetors** 0.8 with the `v2` feature | Keeps sessions valid across the upgrade. Or accept one forced re-login and move to v4.local. |
| pquerna/otp | Hand-rolled TOTP on aws-lc-rs HMAC (RFC 6238 vectors) | Existing secrets keep working. |
| prometheus/client_golang, otel | Prometheus text exposition written in-house (or the `prometheus` crate); `tracing` for logs | **Keep every metric name** so `deploy/prometheus` dashboards still work. |
| shirou/gopsutil | **sysinfo** 0.40 | |
| ledongthuc/pdf | **pdf-extract** 0.12 (or lopdf 0.48) | Attachment text for email filtering. |
| yaml.v3 | **serde** + **serde_norway** | `serde_yaml` is deprecated. |
| google/uuid | **uuid** 1.29 | |
| qontak-sdk | New Rust crate on the kinetio-http client | about 2,500 lines of Go. |
| Telegram bot API | Port of panmail's own `botapi` on the kinetio-http client | Not teloxide: it is Tokio-bound. |
| FCM | Service-account JWT (RS256 on aws-lc-rs) plus HTTP v1 send | Not gcp_auth: Tokio-bound. |
| Self-update | Port of the existing two-process design on the kinetio-http client | Same `checksums.txt` check. |
| CLI (`reset-password`, setup) | **clap** 4.6, **rpassword** 7.5 | |
| goleak, race detector | Rust ownership, plus kinetio's zero-alloc tests and **dhat** for allocation budgets | |

Rule for adding any other crate: it must be runtime-agnostic (sync, or generic over I/O). Anything that calls `tokio::spawn`, `tokio::time` or `tokio::net` is out.

## Architecture changes that thread-per-core forces

Go code assumes one shared heap. On kinetio each core is its own runtime, so these need a decision rather than a translation:

- **Shared in-memory state.** The send rate limiter (token bucket), the role cache (`RoleIn`) and similar caches are process-global today. Options: per-core caches with short TTLs (fine for the role cache), and for send limits either the database (already used for the backlog ceiling) or one owner core per tenant reached with `spawn_on`.
- **Database connections.** Per-core pools multiply: cores × pool size. Budget it against Postgres `max_connections`, the limit that already shaped horizontal scaling in v2.
- **Background workers** (outbox, webhook delivery, retention, IMAP IDLE, sent copy) are already lease-based in the database, so running them on one designated core, or spread across cores, is safe.
- **Blocking work** (TalusDB, PDF parsing, bcrypt) goes to `spawn_blocking` or a dedicated thread, never inline on a core.

## Performance and reliability goals

v3 must beat v2 by 30x on the gateway's own work, measured against the Go numbers from the zero-allocation audit (2026-12-11, panmail `d9c0eed`, 4 vCPU, PostgreSQL 16 with fsync off, SMTP sink on localhost, 20,000 SendEmail calls over 32 connections). v2 and v3 run back to back on the same machine, so every gate compares like with like.

| Metric (per accepted and delivered email, no DKIM) | Go v2 today | v3 gate (30x) |
|---|---|---|
| CPU per send, including delivery | 1.10 ms | ≤ 37 µs |
| Heap allocations per send, steady state | ~700 | 0 |
| Bytes allocated per send | ~74 KB | 0 |
| Sends accepted per second (4 vCPU) | 1,263 | ≥ 37,900 |
| Send latency p50 / p99 | 21.7 ms / 73 ms | ≤ 0.72 ms / ≤ 2.4 ms |
| DB statements per send | 7 | ≤ 2, batched across sends with dbio pipelines |
| Peak RSS after 20,000 sends | 270 MB | ≤ 9 MB |
| RSS after 100,000-send soak | ~370 MB | ≤ 9 MB, flat |
| Webhook envelope + HMAC signature | 4.6 µs, 37 allocs | ≤ 150 ns, 0 allocs |
| SMTP ingest, parse a 15 KB multipart message | 42 µs, 113 allocs | ≤ 1.4 µs, 0 allocs |
| MIME render, 10 KB | 36 µs, 59 allocs | ≤ 1.2 µs, 0 allocs |
| API key verification | 581 ns, 2 allocs | ≤ 20 ns, 0 allocs |

Two costs cannot shrink 30x, so they are gated separately and kept out of the per-send CPU figure. **RSA-2048 DKIM signing** is one private-key operation per copy (1.28 ms in Go). v3 gates it at aws-lc-rs's own speed with the key parsed once, and offers Ed25519 DKIM, which is far cheaper. **PostgreSQL's own time** (commit, fsync) belongs to the server. v3 cuts it by sending fewer statements and batching them, and reports the gateway's client CPU apart from it.

### What each goal means, and how it is enforced

- **Zero allocation:** no heap allocation per request after warm-up, in panmail's own code and in kinetio, kinetio-http, mailo, dbio and TalusDB. Each crate's counting-allocator test fails CI on a single allocation. Startup, configuration reloads and rare control paths may allocate.
- **Low CPU:** no busy polling. An idle gateway uses ~0% CPU, checked by a test that samples CPU over 60 idle seconds.
- **No crash, no panics:** `#![forbid(unsafe_code)]` in panmail's crates, plus the same clippy denies your libraries use (`unwrap_used`, `expect_used`, `panic`, `indexing_slicing`, `unreachable`, `todo`, `unimplemented`). A panicking handler becomes a 500, never a dead process.
- **No hangs:** every network call, database call and lock wait has a deadline. A watchdog test fails if any core's run loop stalls for more than 100 ms.
- **No bottleneck:** no process-wide lock on the request path. Each core keeps its own state, and anything shared goes through `spawn_on` or the database.
- **Few bugs:** "no bugs" can't be proven, so v3 relies on three checks. The contract suite must match v2 on every RPC. Every parser is fuzzed (MIME, SMTP, IMAP, JSON, protobuf, webhooks). Property tests cover the send pipeline's state machine.
- **No leaks:** the 100,000-send soak must end with RSS, open files and connections flat.

### Benchmark gates

- **Every pull request:** micro-benchmarks for each row above with an exact allocation count. CPU may not regress more than 5% from the main branch.
- **Nightly:** the end-to-end run and the soak on the same rig as the audit, against both v2 and v3, with the results stored beside the audit's.
- **Release:** v3.0 GA ships only when every gate in the table passes on three consecutive nightly runs.

## Phases

Each phase ends with something runnable. Durations are a rough guess for one developer working with Claude, not a commitment.

### Phase 0: close library gaps and freeze the contract (4 to 6 weeks)

- kinetio-http: Connect protocol and proto3 JSON, tested with connect-es and connect-go clients (the conformance suite at connectrpc/conformance).
- kinetio: DNS TXT lookups.
- TalusDB: field filters (message id, recipient, event type), so event history and inbound lookups work without Pebble's key indexes.
- mailo: smtp server module; then imap, pop3, sasl, providers, aws, bounce, webhook, html, template.
- Spike: dbio-postgres per-core pools under load.
- **Contract suite:** a black-box test suite that talks to a running gateway by URL (Connect JSON, SMTP submission, webhooks out, tracking links). Write it against v2 first and make it green. It is how v3 proves parity.
- **Golden fixtures from v2:** template renders, webhook signatures, signed tracking links, encrypted `db_config.yaml`, PASETO tokens, TOTP codes, DKIM output.

### Phase 1: skeleton that opens a v2 install (3 to 4 weeks)

Boot, config, migrations runner (same `schema_migrations` table), storage on Postgres, auth (PASETO, bcrypt, API keys and scopes, the RBAC interceptor), Setup RPC, health and readiness, metrics, embedded UI.
**Done when** the unchanged React dashboard logs in to v3 against a copy of a v2 database.

### Phase 2: the send pipeline (5 to 7 weeks)

SendEmail usecase, provider routing and failover, outbox and its worker, suppression and bounce policy, templates, rate limits, idempotency keys, tracking links, outbound webhooks, events and dashboard aggregations in TalusDB, the dashboard stream.
**Done when** panmail-sdk's Go and PHP tests and the contract suite's send cases pass against v3.

### Phase 3: inbound and everything around mail (4 to 6 weeks)

Inbound (IMAP IDLE, POP3 poller, `/inbound/` HTTP with its auth), ESP feedback (SES, Postmark), SMTP submission, sent copy, email filtering and review queue, content redaction, retention, backup and restore, multi-tenant membership.

### Phase 4: other channels (4 to 5 weeks)

Telegram bots, WhatsApp via the Qontak crate, FCM push.

### Phase 5: operations and release (2 to 3 weeks)

Self-update, the Logs page, host health, Kubernetes manifests, Dockerfile, a release pipeline that publishes the same asset names and `checksums.txt`, so a v2 self-update can see v3.

### Phase 6: cutover (2 to 4 weeks)

Run v2 and v3 side by side on copies of real data, compare outputs, then 3.0.0-beta, rc, GA. Move Go to `release/v2` and remove it from `main`.

Total: roughly 6 to 8 months.

## Data migration v2 to v3

- **SQL on Postgres:** nothing to do. v3 runs the same migrations and reads the same rows. Encrypted columns use the same key and AES-GCM layout, checked by the golden fixtures.
- **SQLite installs:** v2.4 adds `panmail migrate-to-postgres`, which copies every table from SQLite into an empty Postgres database and switches the config. Self-update to v3 refuses while the install is still on SQLite.
- **Pebble (events, inbound receipts, logs):** add `panmail export-kv` to the last v2 release (v2.4), writing a portable stream of key/value pairs. v3 ships `panmail import-kv`. Upgrading means running v2.4, exporting, then starting v3. Self-update from v2 to v3 should refuse unless the export has been done.
- **Sessions:** stay valid if PASETO v2.local is kept.

## The v2 line

- `release/v2` branch, tags `v2.x.y`, built from Go as today.
- Security and data-loss fixes only once v3.0 ships. Suggest 6 months of support after v3 GA, then end of life.
- Release assets stay distinguishable so self-update never crosses a major version without the export step.

## panmail-sdk

The wire contract stays the same, so the Go and PHP SDKs do not change for v3. What does change:

- Its CI runs against both a v2 and a v3 gateway.
- If any RPC or JSON field does change in v3, panmail-sdk is updated in the same piece of work (project rule).
- Optional later: a Rust client in panmail-sdk, built on kinetio-http.

## Main risks

- **Connect support in kinetio-http** is the critical path. Without it the UI and every SDK client break.
- **Postgres on kinetio.** dbio is new, and per-core pools multiply connections. The phase 0 spike must check both.
- **TalusDB is early.** Field filters are not built yet, and v3 needs them for lookups by message and recipient. They sit on the phase 0 critical path next to Connect support.
- **Template output drift** between raymond and the Rust renderer. Mitigated by the golden corpus.
- **Single maintainer of the runtime, HTTP stack and mail library.** Every bug in them becomes a panmail bug. The contract suite and fuzzing are the safety net.
- **Pre-1.0 versions** of kinetio, kinetio-http and mailo. Pin exact versions in v3 and release them together.
