import { timestampDate, type Timestamp } from '@bufbuild/protobuf/wkt';
import {
  PushOutcome,
  PushPlatform,
  PushTargetKind,
  type PushDelivery,
} from '../../api/panmail/v1/push_pb';

/** How each outcome reads, and its colour. One table, so a badge, a filter
 *  and an export cannot disagree. */
export const OUTCOMES: Record<PushOutcome, { label: string; color: string; hint: string }> = {
  [PushOutcome.UNSPECIFIED]: { label: 'Unknown', color: 'gray', hint: '' },
  [PushOutcome.QUEUED]: { label: 'Queued', color: 'gray', hint: 'Waiting to be sent.' },
  [PushOutcome.ACCEPTED]: {
    label: 'Accepted',
    color: 'green',
    hint: 'FCM accepted it. FCM does not confirm the device showed it.',
  },
  [PushOutcome.RETRYING]: { label: 'Retrying', color: 'yellow', hint: 'A temporary failure; it goes again.' },
  [PushOutcome.INVALID_TOKEN]: {
    label: 'Invalid token',
    color: 'orange',
    hint: 'The app was uninstalled or the token rotated. Not sent to again.',
  },
  [PushOutcome.REJECTED]: { label: 'Rejected', color: 'red', hint: 'FCM refused the message itself.' },
  [PushOutcome.FAILED]: { label: 'Failed', color: 'red', hint: 'Retries ran out.' },
  [PushOutcome.PROVIDER_ERROR]: {
    label: 'Provider error',
    color: 'grape',
    hint: 'The provider’s credentials or project are wrong.',
  },
};

/** Outcomes a person filters by, in the order a funnel reads. */
export const OUTCOME_FILTERS: PushOutcome[] = [
  PushOutcome.ACCEPTED,
  PushOutcome.QUEUED,
  PushOutcome.RETRYING,
  PushOutcome.INVALID_TOKEN,
  PushOutcome.REJECTED,
  PushOutcome.FAILED,
  PushOutcome.PROVIDER_ERROR,
];

export const PLATFORMS: Record<PushPlatform, string> = {
  [PushPlatform.UNSPECIFIED]: '—',
  [PushPlatform.ANDROID]: 'Android',
  [PushPlatform.IOS]: 'iOS',
  [PushPlatform.WEB]: 'Web',
};

export const TARGET_KINDS: Record<PushTargetKind, string> = {
  [PushTargetKind.UNSPECIFIED]: '',
  [PushTargetKind.TOKEN]: 'Device',
  [PushTargetKind.TOPIC]: 'Topic',
  [PushTargetKind.CONDITION]: 'Condition',
};

/** Who has to act on an error, as the server's blame says. */
export const BLAME: Record<string, { label: string; color: string }> = {
  token: { label: 'Token', color: 'orange' },
  message: { label: 'Message', color: 'red' },
  fcm: { label: 'FCM', color: 'yellow' },
  provider: { label: 'Provider', color: 'grape' },
};

/** Final failures the operator may queue again. */
export function canRetry(d: Pick<PushDelivery, 'outcome'>): boolean {
  return d.outcome === PushOutcome.FAILED || d.outcome === PushOutcome.PROVIDER_ERROR;
}

export function formatTime(ts: Timestamp | undefined): string {
  return ts ? timestampDate(ts).toLocaleString() : '';
}

/** Share of a total, as a whole-number percent, or a dash with nothing sent. */
export function percent(part: bigint, total: bigint): string {
  if (total <= 0n) return '—';
  return `${Number((part * 1000n) / total) / 10}%`;
}

/** One line per device token: whitespace and blank lines dropped, duplicates
 *  kept once, in the order typed. */
export function parseTokens(text: string): string[] {
  const seen = new Set<string>();
  for (const line of text.split(/[\s,]+/)) {
    const t = line.trim();
    if (t) seen.add(t);
  }
  return [...seen];
}

/** `key=value` lines into a map. Returns the first bad line instead when one
 *  has no `=` or an empty key. */
export function parseData(text: string): { data: Record<string, string> } | { error: string } {
  const data: Record<string, string> = {};
  for (const raw of text.split('\n')) {
    const line = raw.trim();
    if (!line) continue;
    const i = line.indexOf('=');
    if (i <= 0) return { error: `“${line}” is not key=value` };
    data[line.slice(0, i).trim()] = line.slice(i + 1).trim();
  }
  return { data };
}

/** The project and account a pasted key belongs to, so the form can say
 *  which Firebase project it is about to talk to. Null when it does not parse. */
export function describeServiceAccount(json: string): { projectId: string; clientEmail: string } | null {
  try {
    const v = JSON.parse(json) as { project_id?: unknown; client_email?: unknown };
    if (typeof v.project_id !== 'string' || typeof v.client_email !== 'string') return null;
    return { projectId: v.project_id, clientEmail: v.client_email };
  } catch {
    return null;
  }
}

export interface DataRow {
  key: string;
  value: string;
}

/** The data payload from the editor's rows. Blank rows are skipped; a value
 *  without a key, or a key twice, is named so the person can fix it. */
export function rowsToData(rows: DataRow[]): { data: Record<string, string> } | { error: string } {
  const data: Record<string, string> = {};
  for (const r of rows) {
    const key = r.key.trim();
    const value = r.value.trim();
    if (!key && !value) continue;
    if (!key) return { error: `The value “${value}” needs a key.` };
    if (key in data) return { error: `The key “${key}” is used twice.` };
    data[key] = value;
  }
  return { data };
}

const csvCell = (v: string | number | boolean) => {
  const s = String(v);
  return /[",\n\r]/.test(s) || /^[=+\-@]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
};

/** The deliveries as CSV. Cells that a spreadsheet would run as a formula are
 *  quoted, so an exported error message cannot execute. */
export function deliveriesCsv(rows: PushDelivery[]): string {
  const head = [
    'created_at', 'message_id', 'delivery_id', 'target', 'platform', 'recipient_id',
    'outcome', 'attempts', 'error_code', 'error_message', 'http_status', 'fcm_message_id',
  ];
  const lines = rows.map((d) =>
    [
      d.createdAt ? timestampDate(d.createdAt).toISOString() : '',
      d.messageId, d.id, d.targetDisplay, PLATFORMS[d.platform], d.recipientId,
      OUTCOMES[d.outcome].label, d.attempts, d.errorCode, d.errorMessage, d.httpStatus, d.fcmMessageId,
    ].map(csvCell).join(','),
  );
  return [head.join(','), ...lines].join('\n');
}
