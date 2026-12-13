import type { ChannelKey } from '../../channels/channels';

/** What every channel reports, in the same words. */
export interface ChannelTotals {
  key: ChannelKey;
  /** Messages handed to the channel's providers (email sent, push attempts). */
  sent: number;
  /** Messages the receiving side took (email delivered, push accepted by FCM). */
  delivered: number;
  /** Messages that will not arrive: bounces, rejects, invalid tokens, failures. */
  failed: number;
  /** Channel-specific figures for the channel's own card, in display order. */
  details: { label: string; value: string }[];
}

export interface FailureReason {
  channel: ChannelKey;
  reason: string;
  /** Who has to act: the recipient, the message, the provider… */
  blame: string;
  count: number;
}

type EmailMetrics = Record<string, bigint | number | undefined>;

const n = (v: bigint | number | undefined) => Number(v ?? 0);

export const percent = (part: number, whole: number) => (whole > 0 ? (part / whole) * 100 : 0);

const fmtPercent = (v: number) => `${v.toFixed(1)}%`;

export function emailTotals(m: EmailMetrics): ChannelTotals {
  const sent = n(m.SENT);
  const delivered = n(m.DELIVERED);
  const bounced = n(m.BOUNCED) + n(m.HARD_BOUNCE) + n(m.SOFT_BOUNCE);
  const failed = bounced + n(m.DROPPED) + n(m.REJECTED);
  return {
    key: 'email',
    sent,
    delivered,
    failed,
    details: [
      { label: 'Sent', value: sent.toLocaleString() },
      { label: 'Delivered', value: fmtPercent(percent(delivered, sent)) },
      { label: 'Bounced', value: bounced.toLocaleString() },
      { label: 'Opened', value: fmtPercent(percent(n(m.OPENED), delivered)) },
    ],
  };
}

export interface PushReportLike {
  attempts: bigint | number;
  accepted: bigint | number;
  invalidTokens: bigint | number;
  failed: bigint | number;
  retrying: bigint | number;
  errors?: { errorCode: string; blame: string; count: bigint | number }[];
}

export function pushTotals(r: PushReportLike | undefined): ChannelTotals {
  const attempts = n(r?.attempts);
  const accepted = n(r?.accepted);
  const invalid = n(r?.invalidTokens);
  return {
    key: 'push',
    sent: attempts,
    delivered: accepted,
    failed: invalid + n(r?.failed),
    details: [
      { label: 'Attempts', value: attempts.toLocaleString() },
      { label: 'Accepted', value: fmtPercent(percent(accepted, attempts)) },
      { label: 'Invalid tokens', value: invalid.toLocaleString() },
      { label: 'Retrying', value: n(r?.retrying).toLocaleString() },
    ],
  };
}

export interface WhatsAppReportLike {
  total: bigint | number;
  accepted: bigint | number;
  delivered: bigint | number;
  read: bigint | number;
  failed: bigint | number;
  whatsappFailed: bigint | number;
}

export function whatsappTotals(r: WhatsAppReportLike | undefined): ChannelTotals {
  const total = n(r?.total);
  // Read messages were delivered first; WhatsApp reports only the latest.
  const delivered = n(r?.delivered) + n(r?.read);
  return {
    key: 'whatsapp',
    sent: total,
    delivered,
    failed: n(r?.failed) + n(r?.whatsappFailed),
    details: [
      { label: 'Messages', value: total.toLocaleString() },
      { label: 'Accepted', value: fmtPercent(percent(n(r?.accepted), total)) },
      { label: 'Delivered', value: fmtPercent(percent(delivered, total)) },
      { label: 'Read', value: fmtPercent(percent(n(r?.read), total)) },
    ],
  };
}

export interface TelegramReportLike {
  total: bigint | number;
  queued: bigint | number;
  retrying: bigint | number;
  sent: bigint | number;
  failed: bigint | number;
  blocked: bigint | number;
  received: bigint | number;
}

export function telegramTotals(r: TelegramReportLike | undefined): ChannelTotals {
  const total = n(r?.total);
  // Telegram has no delivery receipts for bots: a message it took is in the chat.
  const sent = n(r?.sent);
  return {
    key: 'telegram',
    sent: total,
    delivered: sent,
    failed: n(r?.failed) + n(r?.blocked),
    details: [
      { label: 'Deliveries', value: total.toLocaleString() },
      { label: 'Sent', value: fmtPercent(percent(sent, total)) },
      { label: 'Blocked the bot', value: n(r?.blocked).toLocaleString() },
      { label: 'Received', value: n(r?.received).toLocaleString() },
    ],
  };
}

/** Every channel added together. Details are per channel, so they are left out. */
export function combine(channels: ChannelTotals[]): Omit<ChannelTotals, 'key' | 'details'> {
  return channels.reduce(
    (acc, c) => ({ sent: acc.sent + c.sent, delivered: acc.delivered + c.delivered, failed: acc.failed + c.failed }),
    { sent: 0, delivered: 0, failed: 0 },
  );
}

const PUSH_BLAME: Record<string, string> = {
  token: 'Device token',
  message: 'Message',
  fcm: 'FCM',
  provider: 'Provider',
};

/** Why messages did not go, largest first, across the channels given. */
export function failureReasons(email: EmailMetrics | undefined, push: PushReportLike | undefined): FailureReason[] {
  const out: FailureReason[] = [];
  if (email) {
    const add = (reason: string, blame: string, count: number) => {
      if (count > 0) out.push({ channel: 'email', reason, blame, count });
    };
    add('Hard bounce: the mailbox does not exist', 'Recipient', n(email.HARD_BOUNCE));
    add('Soft bounce: temporarily refused', 'Receiving server', n(email.SOFT_BOUNCE) + n(email.BOUNCED));
    add('Dropped before sending (suppressed or filtered)', 'Sender', n(email.DROPPED));
    add('Rejected by the provider', 'Provider', n(email.REJECTED));
    add('Marked as spam', 'Recipient', n(email.SPAM_REPORT) + n(email.COMPLAINED));
  }
  for (const e of push?.errors ?? []) {
    const count = n(e.count);
    if (count > 0) out.push({ channel: 'push', reason: e.errorCode, blame: PUSH_BLAME[e.blame] ?? e.blame, count });
  }
  return out.sort((a, b) => b.count - a.count);
}
