# 0006 — Telegram bots

**Status:** Implemented: backend, console, webhooks and SDKs (Go, PHP).
**Builds on:** `docs/design/0001-multi-channel.md`, and follows the shape of
the FCM (`0003`) and WhatsApp (`0004`, `0005`) channels.

---

## 1. What we are adding

Telegram as a fourth channel, through the Telegram Bot API:

- **Bots.** A tenant adds a bot made with @BotFather by pasting its token.
  Panmail calls `getMe` to check it and keeps the bot's id, username and
  abilities. The token is sealed with the keyring (`credentials` column) and
  never returned. Secret rotation re-seals it like every other credential.
- **Sends.** Text, photo, document, video, audio, voice or animation, from an
  upload or an https link, with a caption, formatting (MarkdownV2 or HTML),
  inline buttons (link or callback), silent, protected and no-preview flags.
  One send can go to many chats (numeric chat id, or `@channel` username).
- **Inbox.** Updates arrive by webhook and are kept per chat: messages,
  edits, button presses (callback queries) and member changes (blocked,
  added, removed). History is searchable (Postgres FTS and trigram; LIKE on
  SQLite). Replies go out at once, optionally as a reply to one message.
- **Statuses and reports.** Every delivery has an outcome (queued, retrying,
  sent, failed) and, when failed, a reason (blocked, chat not found, not a
  member, deactivated, bad request, unauthorized, unknown, gave up).
- **Webhooks out.** `TELEGRAM_SENT`, `TELEGRAM_FAILED`,
  `TELEGRAM_MESSAGE_RECEIVED`, `TELEGRAM_CHAT_STATUS`, and the shared
  `PROVIDER_UNHEALTHY` / `PROVIDER_RECOVERED`.

Telegram bots get no delivery or read receipts: a message Telegram accepted
is in the chat. So "sent" is the last good state, and the dashboard counts it
as delivered.

## 2. Storage (migration 0032)

| Table | Holds |
|---|---|
| `telegram_bots` | profile, sealed token, rate limit, webhook secret hash, health |
| `telegram_media` | uploads (`{{BYTES}}`), with the Telegram `file_id` once sent, kept 7 days |
| `telegram_messages` | one send: content, name, idempotency key and request hash |
| `telegram_deliveries` | one chat of a send: outcome, failure, attempts, claim, `sending_at` |
| `telegram_conversations` | one chat of a bot: type, title, member status, unread |
| `telegram_chat_messages` | the chat's history, both directions, with file metadata |

`{{BYTES}}` is a new migration token: `BYTEA` on Postgres, `LONGBLOB`
elsewhere. Deleting a bot deletes its chats and history.

## 3. Delivery worker

Same rules as the hardened WhatsApp and push workers:

- Claims with `FOR UPDATE SKIP LOCKED` (a lease of 2 minutes), 8 at a time.
- **Begin before send.** Each delivery's claim is renewed and `sending_at` is
  set before the API call. A delivery reclaimed with `sending_at` set may
  have gone out, so it is failed as *unknown* and never resent.
- Results are written with `context.WithoutCancel`, retried 3 times, so a
  shutdown mid-send cannot lose a result that Telegram already acted on.
- A panic in one delivery is recovered, and that delivery is failed as *unknown* (it may have gone out), so the rest of the batch carries on.
- Rate limit per bot (default 25 a second, under Telegram's ~30).
  `retry_after` from a 429 is obeyed and does not spend an attempt.
- Retry schedule 5s, 30s, 2m, 10m, 30m; 6 attempts, then *gave up*.
- A file is uploaded once per send; later chats reuse its `file_id`.
- `migrate_to_chat_id` (a group became a supergroup) moves the chat and
  retries at once.
- A 401 pauses the bot (unhealthy, `PROVIDER_UNHEALTHY`); Verify or a good
  call marks it healthy again (`PROVIDER_RECOVERED`).
- A 403 "blocked by the user" fails the delivery as *blocked* and marks the
  chat blocked, raising `TELEGRAM_CHAT_STATUS` the first time.

## 4. Incoming webhook

`POST /hooks/telegram/{bot_id}`, set with `setWebhook` by Connect. Connect
makes a 32-byte secret, stores only its SHA-256, and passes the secret to
Telegram, which sends it back in `X-Telegram-Bot-Api-Secret-Token`. It is
compared in constant time. Unknown bot or bad secret: 404. A malformed update
is dropped with 200 so Telegram does not resend it. A storage error is 503 so
Telegram retries. A button press is answered in the webhook response body
(`answerCallbackQuery`), with no extra call.

The webhook URL is the console's public base URL. Telegram needs https on
port 443, 80, 88 or 8443. **`getUpdates` polling is not supported**: a
gateway that is not reachable from the internet cannot receive messages, but
it can still send.

## 5. API

`TelegramService` (22 RPCs) with scopes `telegram:send`, `telegram:read`
and `telegram:write`. Uploads through the console are capped at 35 MB
(base64 in JSON must fit the 48 MiB RPC limit); Telegram itself takes photos
up to 10 MB and downloads up to 20 MB.

## 6. Out of scope

Payments, games, inline mode, stickers as a send kind, polls, forum topics
and message reactions. Each can be added as a content kind or update kind
without changing the tables above.
