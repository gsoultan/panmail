-- WhatsApp through Qontak (Mekari's WhatsApp Business API).
--
-- Like push, WhatsApp keeps tables of its own rather than rows in
-- email_providers and the outbox, so no email path can pick up a WhatsApp
-- provider or send a WhatsApp message by accident.
--
-- Times are Unix milliseconds. Qontak's own identifiers (templates, rooms,
-- broadcasts, messages) are text: Qontak issues them, Panmail only keeps them.
-- Everything cascades with the tenant.

-- One set of Mekari API credentials and the WhatsApp number it sends from.
CREATE TABLE IF NOT EXISTS whatsapp_providers (
    id {{UUID}} PRIMARY KEY,
    tenant_id {{UUID}} NOT NULL,
    name TEXT NOT NULL,

    -- The Mekari HMAC client id, shown; the client secret, sealed with the
    -- gateway's data key like email_providers.config. Never returned.
    client_id TEXT NOT NULL,
    credentials TEXT NOT NULL,
    -- Empty for https://api.mekari.com.
    base_url TEXT NOT NULL DEFAULT '',

    -- The Qontak channel integration (the number) sends go out from, with
    -- what Qontak says about it, read when the provider is saved.
    channel_integration_id TEXT NOT NULL,
    phone_number TEXT NOT NULL DEFAULT '',
    account_name TEXT NOT NULL DEFAULT '',
    -- TRUE for a number on the WhatsApp Cloud API, whose replies go to
    -- Qontak's wa_cloud endpoints.
    cloud BOOLEAN NOT NULL DEFAULT FALSE,

    -- Direct template sends a minute; 0 means Qontak's documented 100.
    rate_limit_per_minute INTEGER NOT NULL DEFAULT 0,

    -- Qontak does not sign webhooks, so the URL carries a random secret.
    -- Only its SHA-256 is kept, hex.
    webhook_secret_hash TEXT NOT NULL DEFAULT '',
    -- The public base URL the webhook was registered under, and when.
    webhook_base_url TEXT NOT NULL DEFAULT '',
    webhook_connected_at BIGINT NOT NULL DEFAULT 0,

    -- 1 healthy, 2 unhealthy.
    health SMALLINT NOT NULL DEFAULT 1,
    health_since BIGINT NOT NULL DEFAULT 0,
    health_note TEXT NOT NULL DEFAULT '',

    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,

    UNIQUE (tenant_id, name),
    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

-- The provider's message templates, copied from Qontak so the console can
-- show their variables without a call to Qontak. Qontak remains the source:
-- a sync replaces them, and the template webhook updates their status.
CREATE TABLE IF NOT EXISTS whatsapp_templates (
    provider_id {{UUID}} NOT NULL,
    id TEXT NOT NULL,
    tenant_id {{UUID}} NOT NULL,
    name TEXT NOT NULL,
    language TEXT NOT NULL DEFAULT '',
    category TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT '',
    body TEXT NOT NULL DEFAULT '',
    -- As Qontak sent them, JSON.
    header TEXT NOT NULL DEFAULT '',
    footer TEXT NOT NULL DEFAULT '',
    buttons TEXT NOT NULL DEFAULT '',
    -- How many {{n}} the body has.
    variables SMALLINT NOT NULL DEFAULT 0,
    updated_at BIGINT NOT NULL,

    PRIMARY KEY (provider_id, id),
    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

-- One send of one template, to one number or many.
CREATE TABLE IF NOT EXISTS whatsapp_messages (
    id {{UUID}} PRIMARY KEY,
    tenant_id {{UUID}} NOT NULL,
    provider_id {{UUID}} NOT NULL,
    idempotency_key TEXT NOT NULL,
    -- SHA-256 of the request, hex: a key reused for another request is
    -- refused rather than answered with the first one's result.
    request_hash TEXT NOT NULL,
    name TEXT NOT NULL DEFAULT '',
    -- 1 one direct send per recipient through Panmail's queue, 2 one Qontak
    -- broadcast to a contact list Panmail uploads.
    mode SMALLINT NOT NULL,
    template_id TEXT NOT NULL,
    template_name TEXT NOT NULL DEFAULT '',
    language TEXT NOT NULL,
    recipients INTEGER NOT NULL DEFAULT 0,

    -- Mode 2 only: the contact list and broadcast Qontak made, and where the
    -- job stands (1 list to upload, 2 list importing, 3 broadcast created,
    -- 4 failed). next_check_at and the claim drive the worker.
    broadcast_id TEXT NOT NULL DEFAULT '',
    contact_list_id TEXT NOT NULL DEFAULT '',
    bulk_state SMALLINT NOT NULL DEFAULT 0,
    bulk_error TEXT NOT NULL DEFAULT '',
    -- The broadcast's parameters, JSON.
    bulk_params TEXT NOT NULL DEFAULT '',
    send_at BIGINT NOT NULL DEFAULT 0,
    next_check_at BIGINT NOT NULL DEFAULT 0,
    claim_token TEXT NOT NULL DEFAULT '',
    claimed_at BIGINT NOT NULL DEFAULT 0,

    metadata TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,

    UNIQUE (tenant_id, idempotency_key),
    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_whatsapp_messages_tenant_created
    ON whatsapp_messages (tenant_id, created_at);
CREATE INDEX IF NOT EXISTS idx_whatsapp_messages_bulk_due
    ON whatsapp_messages (bulk_state, next_check_at);

-- One message to one number. For mode 1 it is also the queue.
CREATE TABLE IF NOT EXISTS whatsapp_deliveries (
    id {{UUID}} PRIMARY KEY,
    tenant_id {{UUID}} NOT NULL,
    message_id {{UUID}} NOT NULL,
    provider_id {{UUID}} NOT NULL,
    to_number TEXT NOT NULL,
    to_name TEXT NOT NULL DEFAULT '',
    -- The template's values for this number, JSON. Emptied once nothing more
    -- can be attempted.
    params TEXT NOT NULL DEFAULT '',

    -- Panmail's side: 1 queued, 2 accepted by Qontak, 3 retrying, 4 failed.
    outcome SMALLINT NOT NULL,
    -- WhatsApp's side, from Qontak's webhook: 0 none yet, 1 pending, 2 sent,
    -- 3 delivered, 4 read, 5 failed.
    status SMALLINT NOT NULL DEFAULT 0,
    status_at BIGINT NOT NULL DEFAULT 0,
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at BIGINT NOT NULL DEFAULT 0,
    claim_token TEXT NOT NULL DEFAULT '',
    claimed_at BIGINT NOT NULL DEFAULT 0,

    -- Qontak's broadcast (the direct send's own, or the bulk one) and
    -- WhatsApp's message id.
    broadcast_id TEXT NOT NULL DEFAULT '',
    wa_message_id TEXT NOT NULL DEFAULT '',
    http_status SMALLINT NOT NULL DEFAULT 0,
    error_text TEXT NOT NULL DEFAULT '',

    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,

    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_whatsapp_deliveries_due
    ON whatsapp_deliveries (outcome, next_attempt_at);
CREATE INDEX IF NOT EXISTS idx_whatsapp_deliveries_tenant_created
    ON whatsapp_deliveries (tenant_id, created_at);
CREATE INDEX IF NOT EXISTS idx_whatsapp_deliveries_message
    ON whatsapp_deliveries (message_id);
CREATE INDEX IF NOT EXISTS idx_whatsapp_deliveries_broadcast
    ON whatsapp_deliveries (broadcast_id, to_number);

-- A conversation with one customer: a Qontak room.
CREATE TABLE IF NOT EXISTS whatsapp_conversations (
    id {{UUID}} PRIMARY KEY,
    tenant_id {{UUID}} NOT NULL,
    provider_id {{UUID}} NOT NULL,
    room_id TEXT NOT NULL,
    customer_number TEXT NOT NULL,
    customer_name TEXT NOT NULL DEFAULT '',
    cloud BOOLEAN NOT NULL DEFAULT FALSE,
    -- The customer's last message: free replies are open for 24 hours after.
    last_inbound_at BIGINT NOT NULL DEFAULT 0,
    last_message_at BIGINT NOT NULL,
    last_preview TEXT NOT NULL DEFAULT '',
    unread INTEGER NOT NULL DEFAULT 0,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,

    UNIQUE (provider_id, room_id),
    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_whatsapp_conversations_tenant_last
    ON whatsapp_conversations (tenant_id, last_message_at);

-- The messages of a conversation, both ways.
CREATE TABLE IF NOT EXISTS whatsapp_chat_messages (
    id {{UUID}} PRIMARY KEY,
    tenant_id {{UUID}} NOT NULL,
    conversation_id {{UUID}} NOT NULL,
    -- Qontak's message id.
    qontak_id TEXT NOT NULL,
    -- 1 from the customer, 2 to the customer.
    direction SMALLINT NOT NULL,
    sender_name TEXT NOT NULL DEFAULT '',
    type TEXT NOT NULL,
    text TEXT NOT NULL DEFAULT '',
    media_url TEXT NOT NULL DEFAULT '',
    -- As whatsapp_deliveries.status.
    status SMALLINT NOT NULL DEFAULT 0,
    error_text TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,

    UNIQUE (conversation_id, qontak_id),
    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE,
    FOREIGN KEY (conversation_id) REFERENCES whatsapp_conversations(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_whatsapp_chat_messages_qontak
    ON whatsapp_chat_messages (qontak_id);
CREATE INDEX IF NOT EXISTS idx_whatsapp_chat_messages_conversation_created
    ON whatsapp_chat_messages (conversation_id, created_at);
