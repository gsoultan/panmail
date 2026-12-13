import { describe, expect, test } from 'bun:test';
import { combine, emailTotals, failureReasons, pushTotals, telegramTotals, whatsappTotals } from './summary';

const email = { SENT: 100n, DELIVERED: 90n, OPENED: 45n, HARD_BOUNCE: 3n, SOFT_BOUNCE: 2n, DROPPED: 1n };
const push = {
  attempts: 50n, accepted: 40n, invalidTokens: 6n, failed: 2n, retrying: 2n,
  errors: [{ errorCode: 'UNREGISTERED', blame: 'token', count: 6n }],
};

describe('channel summary', () => {
  test('reads email and push in the same words', () => {
    expect(emailTotals(email)).toMatchObject({ key: 'email', sent: 100, delivered: 90, failed: 6 });
    expect(pushTotals(push)).toMatchObject({ key: 'push', sent: 50, delivered: 40, failed: 8 });
  });

  test('adds the channels together', () => {
    expect(combine([emailTotals(email), pushTotals(push)])).toEqual({ sent: 150, delivered: 130, failed: 14 });
  });

  test('reads Telegram in the same words, counting blocked as failed', () => {
    const tg = { total: 12n, queued: 1n, retrying: 1n, sent: 8n, failed: 1n, blocked: 1n, received: 30n };
    expect(telegramTotals(tg)).toMatchObject({ key: 'telegram', sent: 12, delivered: 8, failed: 2 });
    expect(telegramTotals(undefined)).toMatchObject({ sent: 0, delivered: 0, failed: 0 });
  });

  test('reads WhatsApp in the same words, counting read as delivered', () => {
    const wa = { total: 20n, accepted: 18n, delivered: 10n, read: 5n, failed: 1n, whatsappFailed: 2n };
    expect(whatsappTotals(wa)).toMatchObject({ key: 'whatsapp', sent: 20, delivered: 15, failed: 3 });
    expect(whatsappTotals(undefined)).toMatchObject({ sent: 0, delivered: 0, failed: 0 });
  });

  test('treats a missing push report as nothing sent', () => {
    expect(pushTotals(undefined)).toMatchObject({ sent: 0, delivered: 0, failed: 0 });
  });

  test('lists failure reasons from every channel, largest first', () => {
    const reasons = failureReasons(email, push);
    expect(reasons.map(r => [r.channel, r.count])).toEqual([['push', 6], ['email', 3], ['email', 2], ['email', 1]]);
    expect(reasons[0].blame).toBe('Device token');
  });
});
