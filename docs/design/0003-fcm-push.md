# 0003 — FCM push delivery, failure detection, report and webhooks

**Status:** Backend implemented (see "Implementation notes" at the end). UI and SDK follow.
**Builds on:** `docs/design/0001-multi-channel.md` (Channel + ProviderType, generic
envelope, "invalid address is not suppression", ACCEPTED vs DELIVERED).

---

## 1. What we are adding

1. **Send push through FCM** (HTTP v1 API, service-account auth) to a device token,
   a topic or a condition, from the API, the SDK and a "Send push" screen.
2. **Detect delivery failures** by classifying every FCM response, retrying what is
   temporary, and recording what is permanent.
3. **A push delivery report**: dashboard in the UI, the same data over the API,
   plus CSV export and an optional daily email.
4. **Webhook events** for failures and status changes, through the existing durable,
   signed webhook worker and the same envelope.

Out of scope for v1 (unchanged from 0001 §9 Q3): Panmail does **not** own a device
token registry. The caller sends the token each time. Panmail remembers only which
tokens FCM said are dead, so it can skip them and tell the caller.

---

## 2. Failure detection: the classifier

Every FCM answer maps to exactly one **outcome**. This table is the heart of the
feature; the report, retries and webhooks all read from it.

| FCM answer | Outcome | Retry? | Blames | Action |
|---|---|---|---|---|
| 200 + `name` | `ACCEPTED` | – | – | event `PUSH_ACCEPTED` |
| 404 `UNREGISTERED` | `INVALID_TOKEN` | no | token | record invalid address, `PUSH_TOKEN_INVALID` |
| 400 `INVALID_ARGUMENT` on `message.token` | `INVALID_TOKEN` | no | token | same as above |
| 400 `INVALID_ARGUMENT` (payload, >4 KB, bad field) | `REJECTED` | no | message | `PUSH_FAILED` |
| 429 `QUOTA_EXCEEDED` | `RETRYING` | yes, honour `Retry-After` | FCM quota | `PUSH_RETRYING` |
| 503 `UNAVAILABLE`, 500 `INTERNAL` | `RETRYING` | yes, tenant retry pattern | FCM | `PUSH_RETRYING` |
| retries exhausted | `FAILED` | – | – | `PUSH_FAILED` |
| 401 `THIRD_PARTY_AUTH_ERROR` (APNs/Web cert) | `PROVIDER_ERROR` | no | provider | counts toward unhealthy |
| 403 `SENDER_ID_MISMATCH`, 401/403 on OAuth | `PROVIDER_ERROR` | no | provider | counts toward unhealthy |
| network timeout / no answer | `RETRYING` | yes | network | `PUSH_RETRYING` |

Rules carried over from 0001 and the October review:

- **A dead token never suppresses anyone.** It goes to `invalid_addresses`
  (channel-scoped, TTL 30 days by default), not to `suppressions`.
- **Provider errors never blame the recipient.** N credential errors in a window mark
  the provider `UNHEALTHY`, pause its sends (they stay in the outbox), and fire
  `PROVIDER_UNHEALTHY`. A passing health check fires `PROVIDER_RECOVERED`.
- **FCM confirms acceptance, not delivery.** `DELIVERED` exists only when the
  optional BigQuery delivery-export import is on (Android only). The UI says
  "Not tracked" rather than showing 0% or copying the accepted number.
- Errors are matched on `details[].errorCode` (the `FcmError` type), never on message
  text, so the outbox worker does not grow another string parser
  (see the send-refusal-codes notes).

---

## 3. Data model

Postgres/SQLite through Storm for state that is queried and aggregated; the Pebble
event store keeps the per-event history as today (tenant-prefixed keys).

```sql
-- providers: from 0001 §8 (email_providers -> providers + channel column).
-- FCM config lives in the existing encrypted config blob:
--   { service_account_json (write-only), project_id, client_email, key_id,
--     defaults: { android_priority, ttl_seconds, collapse_key },
--     rate_limit_per_second, unhealthy_after: { errors, window_seconds },
--     bigquery: { enabled, dataset } }
ALTER TABLE providers ADD COLUMN health       VARCHAR(16) NOT NULL DEFAULT 'HEALTHY';
ALTER TABLE providers ADD COLUMN health_since TIMESTAMP;
ALTER TABLE providers ADD COLUMN health_note  TEXT;

-- One row per (message, target). A message to 3 tokens has 3 deliveries.
CREATE TABLE push_deliveries (
  id               VARCHAR(36) PRIMARY KEY,
  tenant_id        VARCHAR(36) NOT NULL,
  message_id       VARCHAR(36) NOT NULL,
  provider_id      VARCHAR(36) NOT NULL,
  recipient_id     VARCHAR(255),           -- caller-supplied, optional (0001 Q2)
  target_kind      VARCHAR(16) NOT NULL,   -- TOKEN | TOPIC | CONDITION
  target_hash      CHAR(64)    NOT NULL,   -- sha256(token), for lookups
  target_display   VARCHAR(64) NOT NULL,   -- "dQ7aa1L…:APA91bE0p4Rt" (truncated)
  platform         VARCHAR(16),            -- android | ios | web | unknown
  outcome          VARCHAR(24) NOT NULL,   -- QUEUED|ACCEPTED|RETRYING|INVALID_TOKEN|REJECTED|FAILED|PROVIDER_ERROR|DELIVERED
  attempts         INT         NOT NULL DEFAULT 0,
  next_attempt_at  TIMESTAMP,
  fcm_message_name VARCHAR(255),           -- projects/x/messages/123 on success
  last_http_status INT,
  last_error_code  VARCHAR(48),            -- UNREGISTERED, QUOTA_EXCEEDED, ...
  last_error_text  TEXT,
  idempotency_key  VARCHAR(255),
  template_id      VARCHAR(36),
  created_at       TIMESTAMP NOT NULL,
  updated_at       TIMESTAMP NOT NULL
);
CREATE INDEX idx_pd_tenant_time    ON push_deliveries(tenant_id, created_at DESC);
CREATE INDEX idx_pd_tenant_outcome ON push_deliveries(tenant_id, outcome, created_at DESC);
CREATE INDEX idx_pd_message        ON push_deliveries(tenant_id, message_id);
CREATE INDEX idx_pd_target         ON push_deliveries(tenant_id, target_hash);
CREATE UNIQUE INDEX uq_pd_idem     ON push_deliveries(tenant_id, idempotency_key, target_hash)
  WHERE idempotency_key IS NOT NULL;

-- Dead tokens. Not consent, so not suppressions (0001 §4).
CREATE TABLE invalid_addresses (
  tenant_id    VARCHAR(36) NOT NULL,
  channel      VARCHAR(32) NOT NULL,      -- CHANNEL_PUSH
  address_hash CHAR(64)    NOT NULL,
  reason       VARCHAR(48) NOT NULL,      -- UNREGISTERED | INVALID_ARGUMENT
  provider_id  VARCHAR(36) NOT NULL,
  first_seen   TIMESTAMP   NOT NULL,
  expires_at   TIMESTAMP   NOT NULL,      -- pruned by the retention worker
  PRIMARY KEY (tenant_id, channel, address_hash)
);

-- Rollup so the dashboard never scans deliveries. Upserted in the same
-- transaction that changes push_deliveries.outcome.
CREATE TABLE push_daily_stats (
  tenant_id   VARCHAR(36) NOT NULL,
  provider_id VARCHAR(36) NOT NULL,
  day         DATE        NOT NULL,       -- UTC bucket; UI converts (see review-2026-10 UTC buckets)
  outcome     VARCHAR(24) NOT NULL,
  error_code  VARCHAR(48) NOT NULL DEFAULT '',
  platform    VARCHAR(16) NOT NULL DEFAULT '',
  count       BIGINT      NOT NULL,
  PRIMARY KEY (tenant_id, provider_id, day, outcome, error_code, platform)
);
```

Notes:
- The token itself is stored only as a hash plus a truncated display form; the
  full token is in the outbox row while the send is pending and is dropped with it.
  Content redaction and retention policies apply as for email bodies.
- Retention: `push_deliveries` and `invalid_addresses` join the seven existing
  retention policies (two new ones, zero means forever, same key construction).
- Outbox: push rides the existing outbox with lease claiming; the payload column
  holds the rendered FCM message. No second queue.

---

## 4. API (ConnectRPC, `api/panmail/v1`)

```proto
service PushService {
  // Send to up to 500 targets; one push_delivery per target.
  rpc SendPush(SendPushRequest) returns (SendPushResponse);
  // Same request, FCM validate_only = true. Still records invalid tokens.
  rpc ValidatePush(SendPushRequest) returns (SendPushResponse);

  rpc GetPushMessage(GetPushMessageRequest) returns (PushMessage);      // with deliveries + timeline
  rpc ListPushDeliveries(ListPushDeliveriesRequest) returns (ListPushDeliveriesResponse);
  rpc GetPushReport(GetPushReportRequest) returns (PushReport);         // KPIs, per-day series, breakdown
  rpc ExportPushDeliveries(ListPushDeliveriesRequest) returns (stream ExportChunk); // CSV

  rpc ListInvalidTokens(ListInvalidTokensRequest) returns (ListInvalidTokensResponse);
  rpc ClearInvalidToken(ClearInvalidTokenRequest) returns (google.protobuf.Empty);
  rpc RetryPushDeliveries(RetryPushDeliveriesRequest) returns (RetryPushDeliveriesResponse);
}

message SendPushRequest {
  string provider_id = 1;          // optional; routing picks a healthy FCM provider
  string idempotency_key = 2;      // required (0001 Q1)
  string recipient_id = 3;         // optional, echoed on events and webhooks
  oneof target_set {
    TokenList tokens = 10;         // repeated string, max 500
    string topic = 11;
    string condition = 12;
  }
  string template_id = 20;         // push rendition, or inline fields below
  google.protobuf.Struct template_data = 21;
  PushNotification notification = 22;   // title, body, image_url
  map<string, string> data = 23;
  PushOptions options = 24;        // ttl, priority, collapse_key, android/apns/webpush overrides
  map<string, string> metadata = 25;
}

message SendPushResponse {
  string message_id = 1;
  repeated PushDeliveryResult deliveries = 2;   // immediate outcome per target
}

message PushDeliveryResult {
  string delivery_id = 1;
  string target_display = 2;
  PushOutcome outcome = 3;           // ACCEPTED | QUEUED | INVALID_TOKEN | REJECTED ...
  string error_code = 4;             // FCM errorCode, empty on success
  string error_message = 5;
  bool   skipped_known_invalid = 6;  // answered from invalid_addresses, FCM not called
}

message ListPushDeliveriesRequest {
  google.protobuf.Timestamp from = 1;
  google.protobuf.Timestamp to = 2;
  repeated string provider_ids = 3;
  repeated PushOutcome outcomes = 4;
  repeated string error_codes = 5;
  repeated string platforms = 6;
  string query = 7;          // message id, recipient id, idempotency key, or a full token (hashed server-side)
  int32 page_size = 8;       // max 500, like events
  string page_token = 9;
}

message PushReport {
  int64 attempts = 1;
  int64 accepted = 2;
  int64 invalid_tokens = 3;
  int64 failed = 4;
  int64 retrying = 5;
  optional int64 delivered = 6;        // unset when BigQuery import is off
  repeated DailyPoint series = 7;      // day, accepted, invalid, failed
  repeated ErrorBucket breakdown = 8;  // error_code, blame, count, recovered_by_retry
}
```

RBAC and scopes (deny-by-default table, each RPC must be listed):

| RPC | Roles | API key scope |
|---|---|---|
| SendPush, ValidatePush | Editor+ | `push:send` |
| Get/List/Report/Export | Viewer+ | `push:read` |
| ClearInvalidToken, RetryPushDeliveries | Editor+ | `push:write` |
| FCM provider CRUD | Editor+ | `providers:write` (generalized per 0001 §8) |

---

## 5. Webhook events

New `WebhookTriggerEvent` values, numbered straight on from 11 with no gap: `samples.Events()` walks the enum from 1 and stops at the first missing number, so a gap would hide every later event from the UI.

```proto
WEBHOOK_TRIGGER_EVENT_PUSH_ACCEPTED       = 12;
WEBHOOK_TRIGGER_EVENT_PUSH_DELIVERED      = 13;  // BigQuery import only
WEBHOOK_TRIGGER_EVENT_PUSH_RETRYING       = 14;
WEBHOOK_TRIGGER_EVENT_PUSH_FAILED         = 15;
WEBHOOK_TRIGGER_EVENT_PUSH_TOKEN_INVALID  = 16;
WEBHOOK_TRIGGER_EVENT_PROVIDER_UNHEALTHY  = 17;  // any channel, not push-only
WEBHOOK_TRIGGER_EVENT_PROVIDER_RECOVERED  = 18;
```

Same envelope as `worker.Envelope` (`event`, `tenant_id`, `timestamp`, `data`), same
`X-Panmail-Signature / -Timestamp / -Event / -Delivery` headers, same durable worker
and retries. `samples.go` gains a sample for each, built from the real `PushEvent`
type so the "Send test event" button cannot drift from production.

`data` for push events:

```json
{
  "id": "evt_01JF8QX5…",
  "message_id": "msg_01JF8QX4M2",
  "delivery_id": "dlv_02",
  "provider_id": "prv_fcm_prod",
  "channel": "CHANNEL_PUSH",
  "type": "PUSH_EVENT_TYPE_TOKEN_INVALID",
  "recipient_id": "user_8812",
  "target": { "token": "dQ7aa1L…:APA91bE0p4Rt" },
  "platform": "ios",
  "attempt": 1,
  "fcm": { "http_status": 404, "error_code": "UNREGISTERED", "message": "Requested entity was not found." },
  "classification": "INVALID_TOKEN",
  "retryable": false,
  "next_attempt_at": null,
  "idempotency_key": "ship-8812-v1",
  "metadata": { "template": "order_shipped" },
  "timestamp": "2026-12-11T06:41:02.232Z"
}
```

`target.token` in webhooks: the **full** token is sent for `PUSH_TOKEN_INVALID`
(the subscriber needs it to delete the row on their side; the request is signed and
goes only to the tenant's own endpoint). Every other event sends the truncated form.
This is the one decision in this doc worth a second look (§8 Q2).

`PROVIDER_UNHEALTHY` data: `provider_id`, `provider_name`, `channel`, `reason`
(`THIRD_PARTY_AUTH_ERROR`…), `errors_in_window`, `since`, `paused_messages`.

---

## 6. SDK surface (`panmail-sdk`, Go first, PHP to follow)

```go
// Send
res, err := client.SendPush(ctx, panmail.Push{
    IdempotencyKey: "ship-8812-v1",
    RecipientID:    "user_8812",
    Tokens:         []string{tokA, tokB},           // or Topic / Condition
    Template:       "order_shipped",
    Data:           map[string]any{"order_id": 8812},
})
for _, d := range res.Deliveries {
    if d.Outcome == panmail.PushInvalidToken { deleteToken(d.Token) }
}

client.ValidatePush(ctx, p)                                   // dry run
client.PushMessage(ctx, messageID)                            // detail + timeline
client.PushDeliveries(ctx, panmail.PushFilter{Outcomes: ..})  // iterator, bounded pages like MessageEvents
client.PushReport(ctx, panmail.ReportRange{From, To})
client.InvalidTokens(ctx, filter); client.ClearInvalidToken(ctx, token)

// Webhooks: ParseWebhook returns new payload types; unknown events stay non-fatal.
switch e := parsed.Payload.(type) {
case *panmail.PushEvent:       // Type, Outcome, Token, ErrorCode, Retryable, RecipientID ...
case *panmail.ProviderHealth:  // Healthy bool, Reason, Since
}
```

Error sentinels follow `errors.go`: `ErrPushTooLarge` (client-side 4 KB check),
`ErrNoTarget`, `ErrTooManyTokens` (>500). Status constants: `PushAccepted`,
`PushRetrying`, `PushInvalidToken`, `PushRejected`, `PushFailed`, `PushDelivered`.
`sdkcontract` tests in panmail keep the wire names in step.

---

## 7. UI (see the mockups)

1. **Providers → Push (FCM)**: channel tabs on the existing Providers page, service
   account upload with parsed project id/client email, "Verify" (OAuth + validate_only
   dry run), defaults, failure handling, optional BigQuery import, health card.
2. **Send push**: provider + template, tokens/topic/condition, overrides, 4 KB meter,
   dry-run toggle, Android preview, per-token result table, "Copy as API call".
3. **Push report**: filters (period, provider, outcome, error code, platform, search),
   six KPI tiles, outcomes per day, failure breakdown by error code with who it blames,
   failed/invalid table with webhook status; CSV, copy API query, daily email.
4. **Message detail**: per-token tabs, timeline (queued → attempts → classification
   → invalid-token record → webhook), "why it failed" panel, raw FCM response and
   request (token redacted), replay webhooks, resend failed.
5. **Webhooks**: grouped Mail / Push events with descriptions, provider filter,
   sample payload per event, recent deliveries.

Built with the current stack: Mantine 9 + TanStack Query/Router/Form, `@mantine/charts`
for the series, features under `web/src/features/push/`.

---

## 8. Open questions

- **Q1. Order versus 0001's build order. Decided 2026-12-11: FCM ships before Telegram.**
  Do 0001 step 3 (channel column + generic provider) and step 4 (ACCEPTED split),
  then FCM; Telegram comes after.
- **Q2. Full token in `PUSH_TOKEN_INVALID` webhooks. Decided 2026-12-11: yes.**
  The signed webhook carries the full token so the caller can delete it. Goal stated by
  the owner: do not spam FCM. So the known-invalid skip (§2, `skipped_known_invalid`)
  is ON by default for every FCM provider: a token FCM called dead is answered
  `TOKEN_INVALID` locally for 30 days and FCM is not called again.
- **Q3. Invalid-token TTL.** 30 days proposed; a token FCM called UNREGISTERED does not
  come back, but a mis-classified INVALID_ARGUMENT could. "Clear invalid flag" covers it.
- **Q4. BigQuery delivery import** needs the BigQuery client and dataset access; worth
  it only if someone needs true Android delivery rates. Recommended: v2.

## 9. Build order (each step shippable)

1. Channel column + `PushService` skeleton + FCM provider type, config, Verify.
2. Sender + classifier + outbox integration + `push_deliveries` + invalid addresses.
3. Events, webhook triggers + samples, SDK `SendPush` / `ParseWebhook` types.
4. Report: rollup table, `GetPushReport`, `ListPushDeliveries`, dashboard + detail pages.
5. Provider health (unhealthy/recovered), CSV export, daily email.
6. (v2) BigQuery delivery import, topic subscription management.

---

## 10. Resource budget: low memory, zero allocation, low CPU, low storage

Owner requirement (2026-12-11). Every item below is a design rule, and each hot path
gets a benchmark gate in CI, as `api-key-scopes` already does.

**Honest limit:** Go's `net/http` and TLS allocate on every request, and Panmail cannot
remove that. "Zero allocation" applies to **Panmail's own code on the per-token path**:
the dead-token check, building the payload, classifying the response and counting. It is
enforced with `testing.AllocsPerRun(...) == 0` tests and `-benchmem` benchmarks.

### Zero-allocation hot path (per token)
| Step | How |
|---|---|
| Dead-token check | Bloom filter per provider in memory, filled from `invalid_addresses` at boot. Lookups hash into a `[16]byte` on the stack. A hit is confirmed against the DB (rare). A miss, the common case, costs no DB call and no allocation. |
| Build FCM JSON | The template is rendered **once per message**, into a prefix and a suffix around the token. For each token: `append(buf, prefix…, token…, suffix…)` into a `sync.Pool` buffer. No `json.Marshal` per token. |
| Parse FCM answer | 200: the body is read into a pooled buffer and `name` is sliced out without unmarshalling. Error: `errorCode` is matched with `bytes.Index` against a fixed table, mapped to a `uint8` code. No maps, no strings built. |
| Classify | A `switch` on `uint8` returns an outcome `uint8`. No error wrapping on the hot path. |
| Count | Per-provider `[outcome][errcode]atomic.Uint64` array, with no map. A flusher writes `push_daily_stats` every 10 s in one batched upsert, instead of one write per delivery. |

### Low CPU
- One shared `http.Client` with HTTP/2 to `fcm.googleapis.com`, so many sends share one TLS connection. Bounded workers come from the provider's rate limit, with no goroutine per token.
- The OAuth token is cached and refreshed in the background about 5 minutes before expiry, so it is never minted on the send path.
- The dead-token skip means a dead token costs zero network calls after the first.
- Webhooks: `PUSH_ACCEPTED` is off by default, since it is the high-volume one. An optional batch mode sends up to 100 events per POST.

### Low memory
- Bloom filter sized at about 1.2 bytes per dead token at 1% false positives, so 1 million dead tokens is about 1.2 MB. The full token is never kept in memory after its send.
- Pools for request/response buffers, capped at 8 KB each (the FCM message limit is 4 KB), so a large body cannot grow the pool.
- No in-memory report cache: the dashboard reads the small rollup table.

### Low storage
- Tokens are stored as a **16-byte binary hash** (`BYTEA`/`BLOB`), not 64-char hex, plus 8 display bytes. The full token lives only in the outbox row while pending.
- Enums (`outcome`, `error_code`, `platform`, `target_kind`) are `SMALLINT`, not `VARCHAR`. Error text is not stored for known codes, since it is derived from the code. Raw text is kept only for unknown codes.
- **Accepted deliveries** keep a row for 7 days by default (enough for message detail), failures for 30 days. Both are configurable retention policies. Long-term history lives only in the rollup table, at one row per (day, provider, outcome, code, platform).
- `invalid_addresses` expire after 30 days and are pruned by the retention worker.
- Rough sizing: about 60 bytes per delivery row plus indexes, so 1 million sends a day at 7-day retention is about 0.6–0.8 GB. The rollup is a few KB per day.

### Gates in CI
- `BenchmarkPushHotPath` (check → build → classify → count) must report `0 allocs/op`.
- `TestPushHotPathAllocs` runs `testing.AllocsPerRun` and fails on more than 0.
- `BenchmarkBloomLookup`, `BenchmarkBuildPayload` and `BenchmarkClassify`, each with `-benchmem`, are tracked the same way as the existing performance notes.

---

## 11. Attachments

FCM cannot carry a file. The whole message is capped at 4 KB, and the only media field
is `notification.image`, which is an **HTTPS URL** the device downloads itself (Android
shows it directly; iOS needs the app's Notification Service Extension and
`mutable-content: 1`, which Panmail sets automatically when an image is present).

So a push "attachment" is always **a link the app fetches**. Two ways to supply it:

| Mode | How | Storage on Panmail | When |
|---|---|---|---|
| **A. Caller's URL (v1, recommended)** | `notification.image_url` for a picture, `attachments[{name, url, mime, size}]` for anything else, placed in `data.attachments` as compact JSON. | **Zero.** Panmail never touches the file. | Default. Fits the low-storage rule. |
| **B. Hosted by Panmail (v2, optional)** | Caller uploads bytes in `SendPush`; Panmail stores them once (content-hash dedupe), and sends a **signed, expiring URL** (same HMAC signing as tracking links). | Bounded: per-file cap (e.g. 10 MB), per-tenant quota, TTL = push TTL (max 28 days), then pruned by retention. | Only for callers with nowhere to host files. Off by default. |

Rules either way:
- Panmail validates before sending: `https://` only, image MIME for `image_url`, and the
  4 KB total after the URLs are added. Too big is `REJECTED` locally (`ErrPushTooLarge`),
  and FCM is never called.
- Panmail does **not** download the caller's URL to check it (no CPU, bandwidth or SSRF
  risk). A broken link is the app's problem to report, the same as email links.
- Image fetch failures happen on the device, after FCM, so they are invisible to Panmail.
  The report says so rather than guessing.
- Same email template, different channel: if a template's email rendition has
  attachments, the push rendition does **not** inherit them. The push rendition must name
  its own `image_url`/`attachments`, so a 5 MB PDF never silently becomes a push failure.

UI: on **Send push**, an "Image URL" field (already in the mockup) plus an
"Attachments (links)" list of name + URL rows with a size check. Mode B adds an upload
button behind a tenant setting.

### Pictures and sounds specifically

| Media | What FCM supports | Panmail field |
|---|---|---|
| **Picture** | `notification.image`: an HTTPS URL. Android shows it as the big picture; iOS shows it only if the app ships a Notification Service Extension. Keep it under ~1 MB so devices download it in time. | `image_url` (sets FCM `notification.image`, APNs `fcm_options.image` + `mutable-content: 1`, Web `webpush.notification.image`) |
| **Sound** | **A name, not a file.** The sound must already be inside the app: Android `res/raw/<name>` (and on Android 8+ the sound belongs to the **notification channel**, so send `channel_id`); iOS a file in the app bundle or `Library/Sounds`. `"default"` plays the system sound. | `sound` (sets `android.notification.sound`, `apns.payload.aps.sound`) and `android_channel_id` |

So a sound cannot be attached the way a picture can. If the app needs a *new* sound
without an app update, the only route is: send its URL in `data`, the app downloads it
to `Library/Sounds` (iOS) or creates a channel with it (Android), and later pushes name
it. Panmail just carries the URL (mode A) and the name.

Validation: `sound` must match `^[A-Za-z0-9_.-]{1,64}$` (a resource name, not a path or
URL); a URL in `sound` is `REJECTED` locally with a clear message instead of letting FCM
accept it and the device silently play nothing.

Send-push screen: "Image URL" field with a thumbnail preview, a "Sound" field (default /
custom name), and an "Android channel" field shown when a custom sound is set.

---

## 12. Memory safety, no leaks, Rust-class speed

### Memory safety
Go already gives what Rust's borrow checker is mostly used for here: bounds-checked
slices, no use-after-free, no manual frees. The holes that remain, and how this design
closes them:

| Hole | Rule |
|---|---|
| `unsafe` / cgo | Forbidden in `internal/push/...`. A CI grep fails the build on `import "unsafe"` or `import "C"` there. |
| Data races (Go's real unsafety) | Every test runs under `-race` (already the gate in `make check`). Counters are `atomic`, the dead-token filter uses copy-on-write swap via `atomic.Pointer`, with no shared maps. |
| Panics from parsing untrusted bytes | The FCM response parser and payload builder get `go test -fuzz` targets. A panic or out-of-range slice is a failing test. |
| Pooled buffer reused after return | Buffers never escape the function that took them from the pool; a `vet`-style test checks the hot path keeps them local. |

### No memory leaks
In Go, leaks are almost always one of five things. Each one has a rule:

1. **Goroutine leaks:** no goroutine without an owner. Every worker is started by the push service with a `context` and stopped in `Shutdown`, joined with a `WaitGroup`. Tests check the goroutine count returns to the baseline after shutdown.
2. **Unclosed HTTP bodies:** every response body is read to a cap (8 KB) and closed in one helper (`drainClose`). Nothing else calls `resp.Body` directly.
3. **Unbounded growth:** every queue, map and cache has a hard limit. The outbox is bounded (as in the secrets-and-outbox-bounds notes), the filter has a fixed size, and pools drop buffers over 8 KB instead of keeping them.
4. **Timers and tickers:** `time.NewTimer` + `Stop`, never `time.After` in a loop.
5. **Contexts:** every `WithTimeout`/`WithCancel` has its `cancel` deferred (`vet` lostcancel is on).

Proof, not promises: a **soak test** (the existing soak setup) sends 10 million pushes to a
fake FCM server, including 30% dead tokens and 5% 503s, and records heap in-use and
goroutine count every minute. Pass = both flat after warm-up. `GOMEMLIMIT` is set so
the GC keeps the heap inside a fixed budget.

### "As fast as Rust"
Honest answer: for this feature Go with a zero-allocation hot path is effectively as
fast as Rust, because the work is **waiting on FCM over the network** (about 50–250 ms per
send), not CPU. Rust would save microseconds of CPU on a millisecond-scale network wait, and
the GC has almost nothing to collect when the hot path allocates nothing. Rewriting in
Rust would split the codebase and gain nothing measurable.

What actually decides throughput, and is in the design:
- HTTP/2 multiplexing to FCM (hundreds of sends in flight on one connection),
- the dead-token skip (no network at all),
- batched stat writes (no DB write per send),
- PGO: build the release binary with a CPU profile from the soak test (`default.pgo`),
  usually a 2–7% gain for free.

Targets, checked by benchmark: under 1 µs and 0 allocs for Panmail's per-token work;
at least 5,000 sends/s per gateway against a fake FCM, limited by the provider's rate
limit rather than CPU.


---

## Implementation notes (backend)

Where the build differs from the proposal above, the code is the authority:

- **Own tables, not the email ones.** `push_providers`, `push_messages`,
  `push_deliveries` (which is also the queue), `push_invalid_tokens` and
  `push_daily_stats`, in migration `0027_push.sql`. Email providers and the
  outbox are untouched.
- **Queue.** The push worker (`internal/push/usecases/worker.go`) claims due
  deliveries with a claim token and a 2-minute lease (`FOR UPDATE SKIP LOCKED`
  on PostgreSQL), sends with 32 goroutines per batch under a per-provider token
  bucket, and writes each result only while its claim still holds.
- **Retries** are fixed: 30s, 2m, 10m, 30m, 2h (6 attempts), or FCM's
  Retry-After when longer, capped at 1h. Then FAILED. `RetryPushDeliveries`
  queues a FAILED or PROVIDER_ERROR delivery again while its token is still
  stored.
- **Dead tokens** are always skipped. A per-instance Bloom filter (1% false
  positives) answers "not dead" without the database; a hit is confirmed by a
  primary-key lookup. Entries expire after 30 days.
- **Tokens at rest.** A delivery keeps its full token only while it may still
  be sent (queued, retrying, or a retryable failure). Every other outcome
  clears it; lists show `target_display` and the database keeps a 16-byte hash.
- **Provider health.** Credential errors (OAuth refused, permission denied,
  unknown project, sender mismatch, APNs auth) count per provider in memory;
  3 within 300s (configurable) mark it UNHEALTHY, pause its deliveries without
  spending attempts, and raise PROVIDER_UNHEALTHY. Every 2 minutes a
  `validate_only` probe to the topic `panmail-health` checks it; a pass, or a
  passing Verify, resumes it and raises PROVIDER_RECOVERED.
- **Webhooks.** "Is anyone subscribed" is cached per tenant and event for 30s,
  so a tenant without a PUSH_ACCEPTED webhook costs no query per push.
  PUSH_DELIVERED is reserved and never sent.
- **Report** comes from `push_daily_stats`, flushed from in-memory atomic
  counters every 10s, so it can lag by that much. CSV export is built in the
  browser from `ListPushDeliveries`.
- **Retention** is the push worker's own: accepted deliveries 7 days, other
  deliveries and messages 30 days, daily stats about 400 days.
- **Templates** are not supported in this version: title and body are inline.
- **Scopes.** `push:send`, `push:read`, `push:write`, separate from the email
  scopes.
- **Zero-allocation gates.** `Classify`, `Template.Append` with a pooled
  buffer, `HashTarget`, the dead-token lookup and the counters each have an
  `AllocsPerRun == 0` test. No `unsafe`, no cgo; every goroutine the worker
  starts is joined before `RunOnce` returns.
