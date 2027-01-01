-- What a provider answered, kept for the "Provider response" section of a
-- send's details: on every channel, the answer to the send itself, and for
-- WhatsApp and email also what the provider later said became of the message.
--
-- One row per send and kind, replaced by the newer answer: this is the last
-- thing the provider said, not a log. Tokens and secrets are masked before a
-- body is written, and a body is cut at 16 KiB. Times are Unix milliseconds.
CREATE TABLE IF NOT EXISTS provider_responses (
    tenant_id {{UUID}} NOT NULL,

    -- The send. Text, because email message ids are not all UUIDs.
    message_id TEXT NOT NULL,
    -- Which part of it: a WhatsApp, Telegram or push delivery's id, an email
    -- recipient's address, or '' for a whole WhatsApp broadcast.
    subject TEXT NOT NULL,
    -- 1 the answer to the send, 2 the delivery result.
    kind SMALLINT NOT NULL,

    -- 1 email, 2 WhatsApp, 3 Telegram, 4 push. Each is kept as long as the
    -- channel's own history.
    channel SMALLINT NOT NULL,

    -- Who answered ("Qontak", "FCM", "SendGrid") and through what ("webhook",
    -- "broadcast log"; '' for the answer to a call).
    source TEXT NOT NULL,
    via TEXT NOT NULL DEFAULT '',
    http_status INTEGER NOT NULL DEFAULT 0,
    body TEXT NOT NULL,

    -- The provider's own id for an email. Its webhooks name the message by it.
    external_id TEXT NOT NULL DEFAULT '',
    at BIGINT NOT NULL,

    PRIMARY KEY (tenant_id, message_id, subject, kind),
    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_provider_responses_external
    ON provider_responses (tenant_id, external_id);
CREATE INDEX IF NOT EXISTS idx_provider_responses_channel_at
    ON provider_responses (channel, at);
