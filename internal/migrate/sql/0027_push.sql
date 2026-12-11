-- Push notifications through Firebase Cloud Messaging.
--
-- Push has tables of its own rather than rows in email_providers and the
-- outbox. Every email path reads those two tables and assumes email: a push
-- provider in email_providers is a provider the email router could pick, and
-- a push in the outbox is a request the email worker would try to send. Kept
-- apart, push cannot reach an email path by accident.
--
-- Sized for low storage. Enumerations are SMALLINT codes, a device token is
-- kept whole only while its delivery can still be attempted, and a token is
-- otherwise remembered as the first 16 bytes of its SHA-256, in a uuid column
-- (16 bytes on PostgreSQL). Times are Unix milliseconds, so comparisons mean
-- the same thing on every engine.
--
-- Everything cascades with the tenant.

-- One Firebase project, reached with one service account.
CREATE TABLE IF NOT EXISTS push_providers (
    id {{UUID}} PRIMARY KEY,
    tenant_id {{UUID}} NOT NULL,
    name TEXT NOT NULL,

    -- The service account JSON, encrypted with the gateway's data key like
    -- email_providers.config. Never returned by the API.
    credentials TEXT NOT NULL,

    -- Read from the service account when it is saved, so they can be shown
    -- without decrypting anything.
    project_id TEXT NOT NULL,
    client_email TEXT NOT NULL,
    key_id TEXT NOT NULL DEFAULT '',

    android_priority TEXT NOT NULL DEFAULT 'high',
    ttl_seconds INTEGER NOT NULL DEFAULT 0,
    rate_limit_per_second INTEGER NOT NULL DEFAULT 0,
    unhealthy_after_errors INTEGER NOT NULL DEFAULT 0,
    unhealthy_window_seconds INTEGER NOT NULL DEFAULT 0,

    -- 1 healthy, 2 unhealthy.
    health SMALLINT NOT NULL DEFAULT 1,
    health_since BIGINT NOT NULL DEFAULT 0,
    health_note TEXT NOT NULL DEFAULT '',

    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,

    UNIQUE (tenant_id, name),
    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

-- One send: the FCM message without its token, written once however many
-- devices it goes to.
CREATE TABLE IF NOT EXISTS push_messages (
    id {{UUID}} PRIMARY KEY,
    tenant_id {{UUID}} NOT NULL,
    provider_id {{UUID}} NOT NULL,
    idempotency_key TEXT NOT NULL,
    -- SHA-256 of the request, hex, so a key reused for a different request
    -- is refused rather than answered with the first one's result.
    request_hash TEXT NOT NULL,
    recipient_id TEXT NOT NULL DEFAULT '',
    -- 1 token, 2 topic, 3 condition.
    target_kind SMALLINT NOT NULL,
    -- The FCM message JSON with the target left out.
    payload TEXT NOT NULL,
    metadata TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL,

    UNIQUE (tenant_id, idempotency_key),
    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_push_messages_tenant_created
    ON push_messages (tenant_id, created_at);

-- One message to one target, and the queue: a delivery that can still be
-- attempted is claimed by a worker with a lease, like sent_copy_jobs.
CREATE TABLE IF NOT EXISTS push_deliveries (
    id {{UUID}} PRIMARY KEY,
    tenant_id {{UUID}} NOT NULL,
    message_id {{UUID}} NOT NULL,
    provider_id {{UUID}} NOT NULL,
    recipient_id TEXT NOT NULL DEFAULT '',

    target_kind SMALLINT NOT NULL,
    -- The whole token, topic or condition. Emptied once the delivery is
    -- accepted, rejected or the token is known dead; kept while a retry is
    -- still possible.
    target TEXT NOT NULL DEFAULT '',
    -- First 16 bytes of SHA-256(target), for search without the target.
    target_hash {{UUID}} NOT NULL,
    target_display TEXT NOT NULL,
    -- 0 unknown, 1 android, 2 ios, 3 web.
    platform SMALLINT NOT NULL DEFAULT 0,

    -- PushOutcome numbers.
    outcome SMALLINT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at BIGINT NOT NULL DEFAULT 0,
    claim_token TEXT NOT NULL DEFAULT '',
    claimed_at BIGINT NOT NULL DEFAULT 0,

    fcm_message_id TEXT NOT NULL DEFAULT '',
    http_status SMALLINT NOT NULL DEFAULT 0,
    -- A code from the gateway's own table of FCM errors; the text is derived
    -- from it. error_text holds FCM's words only for a code it did not know.
    error_code SMALLINT NOT NULL DEFAULT 0,
    error_text TEXT NOT NULL DEFAULT '',
    skipped_known_invalid BOOLEAN NOT NULL DEFAULT FALSE,

    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,

    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_push_deliveries_due
    ON push_deliveries (outcome, next_attempt_at);
CREATE INDEX IF NOT EXISTS idx_push_deliveries_tenant_created
    ON push_deliveries (tenant_id, created_at);
CREATE INDEX IF NOT EXISTS idx_push_deliveries_message
    ON push_deliveries (message_id);
CREATE INDEX IF NOT EXISTS idx_push_deliveries_target
    ON push_deliveries (tenant_id, target_hash);

-- Tokens FCM said are dead. Not suppressions: an uninstalled app is not a
-- withdrawn consent, and nothing about the person changes. A row expires and
-- is pruned, so a token wrongly marked dead comes back on its own.
CREATE TABLE IF NOT EXISTS push_invalid_tokens (
    tenant_id {{UUID}} NOT NULL,
    token_hash {{UUID}} NOT NULL,
    provider_id {{UUID}} NOT NULL,
    -- The gateway's FCM error code.
    reason SMALLINT NOT NULL,
    first_seen BIGINT NOT NULL,
    expires_at BIGINT NOT NULL,

    PRIMARY KEY (tenant_id, token_hash),
    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_push_invalid_tokens_expires
    ON push_invalid_tokens (expires_at);

-- The report's numbers: one row per day, provider, outcome and error code.
-- The worker counts in memory and adds its counts here every few seconds, so
-- the dashboard never scans deliveries and a send never waits on a counter.
CREATE TABLE IF NOT EXISTS push_daily_stats (
    tenant_id {{UUID}} NOT NULL,
    provider_id {{UUID}} NOT NULL,
    -- YYYY-MM-DD, UTC.
    day TEXT NOT NULL,
    outcome SMALLINT NOT NULL,
    error_code SMALLINT NOT NULL,
    platform SMALLINT NOT NULL,
    count BIGINT NOT NULL DEFAULT 0,

    PRIMARY KEY (tenant_id, provider_id, day, outcome, error_code, platform),
    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);
