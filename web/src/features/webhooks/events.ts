import { WebhookTriggerEvent } from './services/webhook';

export const triggerEventOptions = [
  { value: WebhookTriggerEvent.MAIL_SENT.toString(), label: 'Mail Sent' },
  { value: WebhookTriggerEvent.MAIL_DELIVERED.toString(), label: 'Mail Delivered' },
  { value: WebhookTriggerEvent.MAIL_OPENED.toString(), label: 'Mail Opened' },
  { value: WebhookTriggerEvent.MAIL_CLICKED.toString(), label: 'Mail Clicked' },
  { value: WebhookTriggerEvent.MAIL_BOUNCED.toString(), label: 'Mail Bounced' },
  { value: WebhookTriggerEvent.MAIL_REJECTED.toString(), label: 'Mail Rejected' },
  { value: WebhookTriggerEvent.MAIL_INBOUND.toString(), label: 'Mail Inbound' },

  // The quarantine lifecycle. MAIL_HELD existed on the wire from the release
  // that added filtering but never appeared here, so the event fired and
  // nobody could subscribe to it.
  //
  // "Quarantine Rejected" is spelled out because "Mail Rejected" above is a
  // different thing — a provider refusing a send. Two options both reading
  // "Rejected" in one list is how someone subscribes to the wrong one.
  { value: WebhookTriggerEvent.MAIL_HELD.toString(), label: 'Mail Held for Review' },
  { value: WebhookTriggerEvent.MAIL_RELEASED.toString(), label: 'Mail Released by Reviewer' },
  { value: WebhookTriggerEvent.MAIL_QUARANTINE_REJECTED.toString(), label: 'Mail Rejected by Reviewer' },
  { value: WebhookTriggerEvent.MAIL_EXPIRED.toString(), label: 'Mail Expired Unreviewed' },

  // Push (FCM). PUSH_DELIVERED is reserved and never sent, because FCM does
  // not report delivery to the device, so it is not offered.
  { value: WebhookTriggerEvent.PUSH_ACCEPTED.toString(), label: 'Push Accepted by FCM' },
  { value: WebhookTriggerEvent.PUSH_RETRYING.toString(), label: 'Push Retrying' },
  { value: WebhookTriggerEvent.PUSH_FAILED.toString(), label: 'Push Failed' },
  { value: WebhookTriggerEvent.PUSH_TOKEN_INVALID.toString(), label: 'Push Token Invalid' },

  // WhatsApp (Qontak, Meta or Twilio).
  { value: WebhookTriggerEvent.WHATSAPP_ACCEPTED.toString(), label: 'WhatsApp Accepted by provider' },
  { value: WebhookTriggerEvent.WHATSAPP_FAILED.toString(), label: 'WhatsApp Failed' },
  { value: WebhookTriggerEvent.WHATSAPP_STATUS.toString(), label: 'WhatsApp Status (sent, delivered, read)' },
  { value: WebhookTriggerEvent.WHATSAPP_MESSAGE_RECEIVED.toString(), label: 'WhatsApp Message Received' },
  { value: WebhookTriggerEvent.WHATSAPP_TEMPLATE_STATUS.toString(), label: 'WhatsApp Template Reviewed' },

  // Telegram bots.
  { value: WebhookTriggerEvent.TELEGRAM_SENT.toString(), label: 'Telegram Sent' },
  { value: WebhookTriggerEvent.TELEGRAM_FAILED.toString(), label: 'Telegram Failed' },
  { value: WebhookTriggerEvent.TELEGRAM_MESSAGE_RECEIVED.toString(), label: 'Telegram Message Received' },
  { value: WebhookTriggerEvent.TELEGRAM_CHAT_STATUS.toString(), label: 'Telegram Chat Status (blocked, added, removed)' },

  // Push, WhatsApp and Telegram all raise these.
  { value: WebhookTriggerEvent.PROVIDER_UNHEALTHY.toString(), label: 'Provider Unhealthy' },
  { value: WebhookTriggerEvent.PROVIDER_RECOVERED.toString(), label: 'Provider Recovered' },
];

export const triggerEventLabels: Record<number, string> = {
  [WebhookTriggerEvent.UNSPECIFIED]: 'Unspecified',
  [WebhookTriggerEvent.MAIL_SENT]: 'Sent',
  [WebhookTriggerEvent.MAIL_DELIVERED]: 'Delivered',
  [WebhookTriggerEvent.MAIL_OPENED]: 'Opened',
  [WebhookTriggerEvent.MAIL_CLICKED]: 'Clicked',
  [WebhookTriggerEvent.MAIL_BOUNCED]: 'Bounced',
  [WebhookTriggerEvent.MAIL_REJECTED]: 'Rejected',
  [WebhookTriggerEvent.MAIL_INBOUND]: 'Inbound',
  [WebhookTriggerEvent.MAIL_HELD]: 'Held',
  [WebhookTriggerEvent.MAIL_RELEASED]: 'Released',
  [WebhookTriggerEvent.MAIL_QUARANTINE_REJECTED]: 'Rejected by Reviewer',
  [WebhookTriggerEvent.MAIL_EXPIRED]: 'Expired',
  [WebhookTriggerEvent.PUSH_ACCEPTED]: 'Push Accepted',
  [WebhookTriggerEvent.PUSH_DELIVERED]: 'Push Delivered',
  [WebhookTriggerEvent.PUSH_RETRYING]: 'Push Retrying',
  [WebhookTriggerEvent.PUSH_FAILED]: 'Push Failed',
  [WebhookTriggerEvent.PUSH_TOKEN_INVALID]: 'Push Token Invalid',
  [WebhookTriggerEvent.WHATSAPP_ACCEPTED]: 'WhatsApp Accepted',
  [WebhookTriggerEvent.WHATSAPP_FAILED]: 'WhatsApp Failed',
  [WebhookTriggerEvent.WHATSAPP_STATUS]: 'WhatsApp Status',
  [WebhookTriggerEvent.WHATSAPP_MESSAGE_RECEIVED]: 'WhatsApp Received',
  [WebhookTriggerEvent.WHATSAPP_TEMPLATE_STATUS]: 'WhatsApp Template Reviewed',
  [WebhookTriggerEvent.TELEGRAM_SENT]: 'Telegram Sent',
  [WebhookTriggerEvent.TELEGRAM_FAILED]: 'Telegram Failed',
  [WebhookTriggerEvent.TELEGRAM_MESSAGE_RECEIVED]: 'Telegram Received',
  [WebhookTriggerEvent.TELEGRAM_CHAT_STATUS]: 'Telegram Chat Status',
  [WebhookTriggerEvent.PROVIDER_UNHEALTHY]: 'Provider Unhealthy',
  [WebhookTriggerEvent.PROVIDER_RECOVERED]: 'Provider Recovered',
};

/** The trigger events grouped by the channel they come from, for pickers. */
export const groupedTriggerEventOptions = [
  { group: 'Email', items: triggerEventOptions.filter((o) => o.label.startsWith('Mail')) },
  { group: 'Push', items: triggerEventOptions.filter((o) => o.label.startsWith('Push')) },
  { group: 'WhatsApp', items: triggerEventOptions.filter((o) => o.label.startsWith('WhatsApp')) },
  { group: 'Telegram', items: triggerEventOptions.filter((o) => o.label.startsWith('Telegram')) },
  { group: 'Providers, every channel', items: triggerEventOptions.filter((o) => o.label.startsWith('Provider')) },
].filter((g) => g.items.length > 0);
