import { timestampDate, type Timestamp } from '@bufbuild/protobuf/wkt';
import {
  WhatsAppBulkState,
  WhatsAppOutcome,
  WhatsAppProviderKind,
  WhatsAppSendMode,
  WhatsAppStatus,
  type WhatsAppDelivery,
} from '../../api/panmail/v1/whatsapp_pb';

/** The WhatsApp Business API a provider goes through. UNSPECIFIED is read as
 *  Qontak, which every provider was before there was a choice. */
export const PROVIDER_KINDS: Record<WhatsAppProviderKind, { label: string }> = {
  [WhatsAppProviderKind.UNSPECIFIED]: { label: 'Qontak' },
  [WhatsAppProviderKind.QONTAK]: { label: 'Qontak' },
  [WhatsAppProviderKind.META]: { label: 'Meta Cloud API' },
  [WhatsAppProviderKind.TWILIO]: { label: 'Twilio' },
};

/** A provider's kind with UNSPECIFIED read as Qontak. */
export const kindOf = (k: WhatsAppProviderKind | undefined): WhatsAppProviderKind =>
  k === WhatsAppProviderKind.META || k === WhatsAppProviderKind.TWILIO ? k : WhatsAppProviderKind.QONTAK;

/** Whether the provider's API took a send, as Panmail knows it. One table, so a badge
 *  and a filter cannot disagree. */
export const OUTCOMES: Record<WhatsAppOutcome, { label: string; color: string; hint: string }> = {
  [WhatsAppOutcome.UNSPECIFIED]: { label: 'Unknown', color: 'gray', hint: '' },
  [WhatsAppOutcome.QUEUED]: { label: 'Queued', color: 'gray', hint: 'Waiting to be sent.' },
  [WhatsAppOutcome.ACCEPTED]: { label: 'Accepted', color: 'green', hint: 'The provider took it. The status says how far it got.' },
  [WhatsAppOutcome.RETRYING]: { label: 'Retrying', color: 'yellow', hint: 'The provider was busy or unreachable; it goes again.' },
  [WhatsAppOutcome.FAILED]: { label: 'Failed', color: 'red', hint: 'The provider refused it, or retries ran out.' },
};

/** What WhatsApp reported back for an accepted message. */
export const STATUSES: Record<WhatsAppStatus, { label: string; color: string }> = {
  [WhatsAppStatus.UNSPECIFIED]: { label: '—', color: 'gray' },
  [WhatsAppStatus.PENDING]: { label: 'Pending', color: 'gray' },
  [WhatsAppStatus.SENT]: { label: 'Sent', color: 'blue' },
  [WhatsAppStatus.DELIVERED]: { label: 'Delivered', color: 'teal' },
  [WhatsAppStatus.READ]: { label: 'Read', color: 'green' },
  [WhatsAppStatus.FAILED]: { label: 'Failed', color: 'red' },
};

export const MODES: Record<WhatsAppSendMode, string> = {
  [WhatsAppSendMode.UNSPECIFIED]: '',
  [WhatsAppSendMode.DIRECT]: 'Direct',
  [WhatsAppSendMode.BULK]: 'Broadcast',
};

export const BULK_STATES: Record<WhatsAppBulkState, { label: string; color: string }> = {
  [WhatsAppBulkState.UNSPECIFIED]: { label: '', color: 'gray' },
  [WhatsAppBulkState.UPLOADING]: { label: 'Uploading contacts', color: 'gray' },
  [WhatsAppBulkState.IMPORTING]: { label: 'Qontak is importing', color: 'yellow' },
  [WhatsAppBulkState.SENT]: { label: 'Broadcast sent', color: 'green' },
  [WhatsAppBulkState.FAILED]: { label: 'Broadcast failed', color: 'red' },
};

/** Outcomes a person filters by, in the order a funnel reads. */
export const OUTCOME_FILTERS: WhatsAppOutcome[] = [
  WhatsAppOutcome.ACCEPTED,
  WhatsAppOutcome.QUEUED,
  WhatsAppOutcome.RETRYING,
  WhatsAppOutcome.FAILED,
];

/** Final failures the operator may queue again: only a direct send that
 *  the provider provably never sent is retried by the server. */
export function canRetry(d: Pick<WhatsAppDelivery, 'outcome'>): boolean {
  return d.outcome === WhatsAppOutcome.FAILED;
}

export function formatTime(ts: Timestamp | undefined): string {
  return ts ? timestampDate(ts).toLocaleString() : '';
}

/** Share of a total, as a whole-number percent, or a dash with nothing sent. */
export function percent(part: bigint, total: bigint): string {
  if (total <= 0n) return '—';
  return `${Number((part * 1000n) / total) / 10}%`;
}

export interface Recipient {
  number: string;
  name: string;
  values: string[];
}

/**
 * Pasted or uploaded recipients, one a line: number, then name, then the
 * template's values in order, split by commas, semicolons or tabs. A first
 * line whose number is not digits is taken as a header and skipped. Returns
 * the first problem instead, by line, so the person can find it.
 */
export function parseRecipients(text: string, variables: number): { recipients: Recipient[] } | { error: string } {
  const recipients: Recipient[] = [];
  const seen = new Set<string>();
  const lines = text.split(/\r?\n/);
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim();
    if (!line) continue;
    const cells = line.split(/[,;\t]/).map((c) => c.trim().replace(/^"(.*)"$/, '$1'));
    const digits = cells[0].replace(/[+\s\-().]/g, '');
    if (!/^\d+$/.test(digits)) {
      if (recipients.length === 0 && i === firstFilled(lines)) continue;
      return { error: `Line ${i + 1}: “${cells[0]}” is not a phone number.` };
    }
    if (digits.length < 8 || digits.length > 15 || digits.startsWith('0')) {
      return { error: `Line ${i + 1}: write ${cells[0]} in international form, such as 6281234567890.` };
    }
    if (seen.has(digits)) return { error: `Line ${i + 1}: ${digits} is listed twice.` };
    seen.add(digits);
    const values = cells.slice(2);
    if (values.length !== variables) {
      return { error: `Line ${i + 1}: the template takes ${variables} value(s); this line has ${values.length}.` };
    }
    if (values.some((v) => !v)) return { error: `Line ${i + 1}: a value is empty.` };
    recipients.push({ number: digits, name: cells[1] ?? '', values });
  }
  return { recipients };
}

function firstFilled(lines: string[]): number {
  return lines.findIndex((l) => l.trim() !== '');
}

/** What is left of WhatsApp's 24-hour reply window, for a badge. */
export function windowLeft(closesAt: Timestamp | undefined, now: Date = new Date()): string {
  if (!closesAt) return 'Closed';
  const ms = timestampDate(closesAt).getTime() - now.getTime();
  if (ms <= 0) return 'Closed';
  const h = Math.floor(ms / 3_600_000);
  const m = Math.floor((ms % 3_600_000) / 60_000);
  return h > 0 ? `${h}h ${m}m left` : `${m}m left`;
}

/** The {{n}} placeholders a template body uses, for the create form's
 *  example inputs. */
export function countPlaceholders(body: string): number {
  const found = new Set<number>();
  for (const m of body.matchAll(/\{\{\s*(\d+)\s*\}\}/g)) found.add(Number(m[1]));
  return found.size;
}
