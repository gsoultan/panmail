# 0004 — WhatsApp through Qontak: sending, bulk, inbox and templates

**Status:** Implemented: backend, console page and webhook events.
**Builds on:** `docs/design/0001-multi-channel.md` (channels and providers) and
`docs/design/0003-fcm-push.md` (outbox worker, provider health, report shape).

---

## 1. What we are adding

1. **WhatsApp as a channel**, sent through Qontak (Mekari's WhatsApp Business API
   provider). It has its own page under **Channels** in the console.
2. **Template sends** to one number or many, in two ways:
   - **Direct**: Panmail queues one delivery per number and sends each one
     through Qontak's direct broadcast, within the number's rate limit.
   - **Bulk**: Panmail uploads the list to Qontak as a contact list and starts one
     Qontak broadcast. This suits thousands of numbers. Qontak allows one bulk
     broadcast every 5 minutes per organization.
3. **Two-way chat**: Panmail receives customers' messages through Qontak's webhook
   and keeps them as conversations. Free-text replies are allowed inside WhatsApp's
   24-hour window.
4. **Templates**: Panmail syncs approved templates from Qontak and can submit new
   ones for WhatsApp's review.
5. **Webhook events** for every step, through the existing signed webhook worker.

Every Qontak call lives in `github.com/gsoultan/qontak-sdk`. That repository holds
HMAC auth, typed requests, webhook event parsing and a fake server (`qontaktest`)
that the tests here run against. Panmail does not build Qontak requests itself.

---

## 2. Providers

A provider is one Qontak account (client ID and secret, HMAC) plus one WhatsApp
number (`channel_integration_id`).

- The console finds the account's numbers with `DiscoverWhatsAppNumbers`, so nobody
  types an integration id. Whether the number uses the Cloud API (`wa_cloud`) or the
  older API (`wa`) is read from the integration, never asked.
- The client secret is sealed with the keyring like every other provider secret,
  and it takes part in key rotation. Responses never return it.
- `base_url` only accepts https hosts under `mekari.com` or `qontak.com`. Credentials
  cannot be sent anywhere else.
- Health works the same way as push. Repeated 401 or 403 answers mark the provider
  `UNHEALTHY`, pause its queue and fire `PROVIDER_UNHEALTHY`. A passing check fires
  `PROVIDER_RECOVERED`. In both events `data.channel` is `whatsapp`.

## 3. Sending and failure handling

Every Qontak answer is classified once. Retries, outcomes and events all follow that
classification.

| Qontak answer | Outcome | Retry? |
|---|---|---|
| 2xx | `ACCEPTED`, then statuses arrive from the webhook | – |
| 401 / 403 | `RETRYING`, counts toward unhealthy | yes |
| 408 / 429 / 503, honouring `Retry-After` | `RETRYING` | yes |
| other 4xx (bad number, bad template values…) | `FAILED` | no |
| other 5xx, or a transport error after the request left | `FAILED` with "outcome unknown" | **no** |
| DNS or dial error (the request never left) | `RETRYING` | yes |
| retries used up (6 attempts) | `FAILED` | – |

**The unknown-outcome rule:** a message that may have reached the customer is never
sent again automatically, because a duplicate WhatsApp message costs money and
trust. An operator can still retry a `FAILED` delivery from the console.

Template values are checked before anything is queued. WhatsApp refuses values with
line breaks, tabs or more than four spaces in a row. A send is idempotent on
`idempotency_key`, and the console sends a fresh key for each send.

Bulk moves through the states `UPLOADING`, `IMPORTING` and then `SENT` or `FAILED`.
If Qontak has not finished importing the list after 24 hours, the send is marked
`FAILED`.

## 4. Inbound and the inbox

- Qontak signs nothing, so the webhook URL holds a random secret:
  `/hooks/whatsapp/<provider id>/<secret>`. Panmail stores only the secret's SHA-256
  hash. A wrong or unknown path answers 404.
- `ConnectWhatsAppWebhooks` registers that URL with Qontak, for both message
  interactions and WABA statuses. A Qontak organization has **one** webhook URL, so
  Panmail takes it over, and routes each event by `channel_integration_id` among the
  tenant's providers that share the client ID.
- The handler answers within Qontak's 5 seconds (4 s timeout) and accepts at most
  1 MiB. A failure on Panmail's side answers 503, so Qontak tries again.
- Messages are deduplicated on (conversation, Qontak message id). A customer message
  opens the 24-hour window. `ReplyWhatsApp` refuses free text once the window has
  closed, and the console then offers to send a template instead.

## 5. API, scopes and events

- `WhatsAppService` (ConnectRPC) has 22 RPCs: providers, templates, sends, deliveries,
  the report and the inbox.
- Scopes:
  - `whatsapp:send`: send, reply and mark read.
  - `whatsapp:read`: everything that only reads.
  - `whatsapp:write`: providers, webhooks, templates and retries.
- Webhook events:
  - `WHATSAPP_ACCEPTED`
  - `WHATSAPP_FAILED`
  - `WHATSAPP_STATUS` (sent, delivered, read or failed per recipient)
  - `WHATSAPP_MESSAGE_RECEIVED` (with `reply_before`)
  - `WHATSAPP_TEMPLATE_STATUS`
- Delivery rows and chat history are pruned after 90 days.

## 6. Console

The page is at `/channels/whatsapp`. It follows the Push page's layout: the channel
header, then these tabs:

| Tab | What it does |
|---|---|
| Overview | Counts, recent sends, deliveries with retry |
| Inbox | Conversations, the thread, a reply box with the window countdown |
| Send | Template, recipients pasted or from a CSV, direct or broadcast, an optional schedule for a broadcast |
| Templates | Sync and create |
| Providers | Credentials, pick the number, connect webhooks, check |

WhatsApp also appears on the Dashboard (a channel card and its own view), in
Analytics and in Test delivery.
