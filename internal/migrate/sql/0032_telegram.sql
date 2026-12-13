-- Telegram through the Bot API.
--
-- Like push and WhatsApp, Telegram keeps tables of its own rather than rows
-- in email_providers and the outbox, so no other channel's path can pick up a
-- bot or send a Telegram message by accident.
--
-- Times are Unix milliseconds. Telegram's own identifiers are kept as it
-- issues them: chat ids as text (a number, or @username for a public
-- channel), message ids as BIGINT. Everything cascades with the tenant.

-- One bot: its token from @BotFather and what Telegram says about it.
CREATE TABLE IF NOT EXISTS telegram_bots (
    id {{UUID}} PRIMARY KEY,
    tenant_id {{UUID}} NOT NULL,
    name TEXT NOT NULL,

    -- The bot token, sealed with the gateway's data key like
    -- email_providers.config. Never returned.
    credentials TEXT NOT NULL,

    -- From getMe when the bot is saved.
    telegram_id BIGINT NOT NULL DEFAULT 0,
    username TEXT NOT NULL DEFAULT '',
    first_name TEXT NOT NULL DEFAULT '',
    can_join_groups BOOLEAN NOT NULL DEFAULT FALSE,
    can_read_all_group_messages BOOLEAN NOT NULL DEFAULT FALSE,

    -- Messages a second; 0 means 25, under Telegram's 30.
    rate_limit_per_second INTEGER NOT NULL DEFAULT 0,

    -- Telegram sends the webhook's secret in X-Telegram-Bot-Api-Secret-Token.
    -- Only its SHA-256 is kept, hex.
    webhook_secret_hash TEXT NOT NULL DEFAULT '',
    webhook_base_url TEXT NOT NULL DEFAULT '',
    webhook_connected_at BIGINT NOT NULL DEFAULT 0,

    -- 1 healthy, 2 unhealthy (Telegram refused the token).
    health SMALLINT NOT NULL DEFAULT 1,
    health_since BIGINT NOT NULL DEFAULT 0,
    health_note TEXT NOT NULL DEFAULT '',

    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,

    UNIQUE (tenant_id, name),
    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

-- A file uploaded for a send or a reply. It goes to Telegram once, with the
-- first message; Telegram's file_id is kept and reused from there. The bytes
-- are pruned after 7 days.
CREATE TABLE IF NOT EXISTS telegram_media (
    id {{UUID}} PRIMARY KEY,
    tenant_id {{UUID}} NOT NULL,
    bot_id {{UUID}} NOT NULL,
    file_name TEXT NOT NULL,
    content_type TEXT NOT NULL DEFAULT '',
    size BIGINT NOT NULL,
    content {{BYTES}} NOT NULL,
    -- Telegram's id for the file once it has it, for this bot.
    file_id TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL,

    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_telegram_media_created
    ON telegram_media (created_at);

-- One send of one message, to one chat or many.
CREATE TABLE IF NOT EXISTS telegram_messages (
    id {{UUID}} PRIMARY KEY,
    tenant_id {{UUID}} NOT NULL,
    bot_id {{UUID}} NOT NULL,
    idempotency_key TEXT NOT NULL,
    -- SHA-256 of the request, hex: a key reused for another request is
    -- refused rather than answered with the first one's result.
    request_hash TEXT NOT NULL,
    name TEXT NOT NULL DEFAULT '',
    -- What every chat gets, JSON: type, text, parse mode, media, buttons and
    -- flags.
    content TEXT NOT NULL,
    -- An uploaded file's telegram_media id and name, and Telegram's file_id
    -- once the first delivery uploaded it.
    media_id TEXT NOT NULL DEFAULT '',
    file_name TEXT NOT NULL DEFAULT '',
    file_id TEXT NOT NULL DEFAULT '',
    recipients INTEGER NOT NULL DEFAULT 0,
    metadata TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,

    UNIQUE (tenant_id, idempotency_key),
    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_telegram_messages_tenant_created
    ON telegram_messages (tenant_id, created_at);

-- One message to one chat, and the queue.
CREATE TABLE IF NOT EXISTS telegram_deliveries (
    id {{UUID}} PRIMARY KEY,
    tenant_id {{UUID}} NOT NULL,
    message_id {{UUID}} NOT NULL,
    bot_id {{UUID}} NOT NULL,
    chat_id TEXT NOT NULL,
    chat_name TEXT NOT NULL DEFAULT '',

    -- 1 queued, 2 sent, 3 retrying, 4 failed.
    outcome SMALLINT NOT NULL,
    -- Why it failed: see panmailv1.TelegramFailure.
    failure SMALLINT NOT NULL DEFAULT 0,
    attempts INTEGER NOT NULL DEFAULT 0,
    next_attempt_at BIGINT NOT NULL DEFAULT 0,
    claim_token TEXT NOT NULL DEFAULT '',
    claimed_at BIGINT NOT NULL DEFAULT 0,
    -- When the worker began the call to Telegram; 0 when no call is under
    -- way. A claim that finds it set was interrupted mid-call: the message
    -- may be in the chat, so it is not sent again.
    sending_at BIGINT NOT NULL DEFAULT 0,

    telegram_message_id BIGINT NOT NULL DEFAULT 0,
    http_status SMALLINT NOT NULL DEFAULT 0,
    error_text TEXT NOT NULL DEFAULT '',
    sent_at BIGINT NOT NULL DEFAULT 0,

    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,

    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_telegram_deliveries_due
    ON telegram_deliveries (outcome, next_attempt_at);
CREATE INDEX IF NOT EXISTS idx_telegram_deliveries_tenant_created
    ON telegram_deliveries (tenant_id, created_at);
CREATE INDEX IF NOT EXISTS idx_telegram_deliveries_message
    ON telegram_deliveries (message_id);

-- A chat the bot is in: a person, a group or a channel.
CREATE TABLE IF NOT EXISTS telegram_conversations (
    id {{UUID}} PRIMARY KEY,
    tenant_id {{UUID}} NOT NULL,
    bot_id {{UUID}} NOT NULL,
    chat_id TEXT NOT NULL,
    -- private, group, supergroup or channel.
    chat_type TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    username TEXT NOT NULL DEFAULT '',
    -- The bot's standing: member, administrator, left or kicked.
    member_status TEXT NOT NULL DEFAULT '',
    last_inbound_at BIGINT NOT NULL DEFAULT 0,
    last_message_at BIGINT NOT NULL,
    last_preview TEXT NOT NULL DEFAULT '',
    unread INTEGER NOT NULL DEFAULT 0,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,

    UNIQUE (bot_id, chat_id),
    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_telegram_conversations_tenant_last
    ON telegram_conversations (tenant_id, last_message_at);

-- The messages of a chat, both ways.
CREATE TABLE IF NOT EXISTS telegram_chat_messages (
    id {{UUID}} PRIMARY KEY,
    tenant_id {{UUID}} NOT NULL,
    conversation_id {{UUID}} NOT NULL,
    -- The conversation's bot, kept here too so a report counts a bot's
    -- messages without a join.
    bot_id {{UUID}} NOT NULL,
    -- What makes a message one: its message id in the chat, or "cb:" and a
    -- button press's id. Telegram repeats an update it got no answer to.
    external_id TEXT NOT NULL,
    telegram_message_id BIGINT NOT NULL DEFAULT 0,
    -- 1 from the chat, 2 from the bot.
    direction SMALLINT NOT NULL,
    sender_name TEXT NOT NULL DEFAULT '',
    sender_username TEXT NOT NULL DEFAULT '',
    type TEXT NOT NULL,
    text TEXT NOT NULL DEFAULT '',
    -- Telegram's file_id, to fetch the file with the bot's token.
    file_id TEXT NOT NULL DEFAULT '',
    file_name TEXT NOT NULL DEFAULT '',
    mime_type TEXT NOT NULL DEFAULT '',
    file_size BIGINT NOT NULL DEFAULT 0,
    reply_to_message_id BIGINT NOT NULL DEFAULT 0,
    edited BOOLEAN NOT NULL DEFAULT FALSE,
    -- A send's delivery, for a message a send put here.
    delivery_id TEXT NOT NULL DEFAULT '',
    -- As telegram_deliveries.outcome, for the bot's messages.
    outcome SMALLINT NOT NULL DEFAULT 0,
    error_text TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,

    UNIQUE (conversation_id, external_id),
    FOREIGN KEY (tenant_id) REFERENCES tenants(id) ON DELETE CASCADE,
    FOREIGN KEY (conversation_id) REFERENCES telegram_conversations(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_telegram_chat_messages_conversation_created
    ON telegram_chat_messages (conversation_id, created_at);
CREATE INDEX IF NOT EXISTS idx_telegram_chat_messages_tenant_created
    ON telegram_chat_messages (tenant_id, created_at);
CREATE INDEX IF NOT EXISTS idx_telegram_chat_messages_delivery
    ON telegram_chat_messages (delivery_id);

-- Search, as for WhatsApp (0031): word search through a GIN index on
-- to_tsvector('simple', text), and pg_trgm for substrings of text, titles and
-- usernames. SQLite scans with LIKE. One line per statement, for {{PG_ONLY}}.
{{PG_ONLY}} CREATE EXTENSION IF NOT EXISTS pg_trgm;
{{PG_ONLY}} CREATE INDEX IF NOT EXISTS idx_telegram_chat_messages_text_fts ON telegram_chat_messages USING GIN (to_tsvector('simple', text));
{{PG_ONLY}} CREATE INDEX IF NOT EXISTS idx_telegram_chat_messages_text_trgm ON telegram_chat_messages USING GIN (text gin_trgm_ops);
{{PG_ONLY}} CREATE INDEX IF NOT EXISTS idx_telegram_conversations_title_trgm ON telegram_conversations USING GIN (title gin_trgm_ops);
{{PG_ONLY}} CREATE INDEX IF NOT EXISTS idx_telegram_conversations_username_trgm ON telegram_conversations USING GIN (username gin_trgm_ops);
