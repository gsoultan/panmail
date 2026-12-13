# 0005 — WhatsApp providers: Qontak, Meta Cloud API and Twilio

**Status:** Implemented: backend, console and webhooks.
**Builds on:** `docs/design/0004-whatsapp-qontak.md`. Everything there still
holds for Qontak; this note says what changes when a provider is another API.

---

## 1. What we are adding

A WhatsApp provider now has a **kind**: the WhatsApp Business API it goes
through. Qontak is one of three.

| Kind | `client_id` | `client_secret` | `signing_secret` | `channel_integration_id` |
|---|---|---|---|---|
| Qontak | Mekari HMAC client id | Mekari client secret | (none) | Qontak channel integration |
| Meta Cloud API | WhatsApp Business Account id | system user access token | app secret | phone number id |
| Twilio | Account SID | auth token | (none: the auth token signs) | sender number |

- The kind is set on create and never changes. Existing providers read as
  Qontak (`kind` column, default 1, migration 0030).
- Both secrets are sealed together in the existing credentials column. A value
  that holds only a client secret is read as before, so nothing is re-encrypted.
- Qontak calls still all go through `qontak-sdk`. Meta and Twilio are small
  drivers inside Panmail (`internal/whatsapp/channels`), behind one `Driver`
  interface the usecases hold.

## 2. What each kind can do

| | Qontak | Meta | Twilio |
|---|---|---|---|
| Find numbers | yes | yes (`/{waba}/phone_numbers`) | no, the sender is typed |
| Direct template send | by template id | by name and language | by Content SID (`HX…`) |
| Header and button values | yes | yes | no, body values only |
| Bulk (contact-list broadcast) | yes | refused | refused |
| Replies inside 24 hours | yes | yes | yes |
| Template sync and submit | yes | yes | yes, text templates only |
| Webhook set up by Panmail | yes | no, pasted into Meta | no, pasted into Twilio |

A delivery keeps the API's message id (wamid, message SID) as its broadcast
id, so statuses find it the same way Qontak's broadcast log does. The
unknown-outcome rule is unchanged: only a call that provably never left, or
that the API refused with a status saying so, is retried.

## 3. Webhooks

All kinds share `/hooks/whatsapp/{provider_id}/{secret}`.

- **Qontak**: the URL secret, as before.
- **Meta**: the URL secret, and `X-Hub-Signature-256` (HMAC-SHA256 of the body
  under the app secret). The GET handshake echoes `hub.challenge` when
  `hub.verify_token` is the URL secret. Connecting returns the URL and verify
  token for Meta's console, then subscribe to `messages` and
  `message_template_status_update`. One Meta app can call for several numbers:
  events are routed by `phone_number_id` to the tenant's provider for it.
- **Twilio**: `X-Twilio-Signature` (HMAC-SHA1 under the auth token, over the
  public URL and the sorted form). The last path segment is not checked, so
  status callbacks go to `/hooks/whatsapp/{provider_id}/status`, which Panmail
  names on every message. Connecting returns the URL for the sender's "a
  message comes in" setting.

Meta and Twilio conversations have no room id of their own: Panmail keys them
as `meta:{phone id}:{customer}` and `twilio:{sender}:{customer}`. Meta media
arrives as an id that only the access token can fetch, so the inbox shows the
caption and not the file.

## 4. API and console

- `WhatsAppProviderKind` enum; `WhatsAppProvider.kind` (19) and
  `signing_secret` (20, write-only); `DiscoverWhatsAppNumbersRequest.kind`;
  `ConnectWhatsAppWebhooksResponse.webhook_url`, `verify_token`, `status_url`.
- The console's provider form starts with the API, then shows that API's
  credential names. Twilio takes a typed sender number. The Send tab offers
  "Qontak broadcast" only for Qontak numbers.
