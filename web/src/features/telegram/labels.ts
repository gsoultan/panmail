import { timestampDate, type Timestamp } from '@bufbuild/protobuf/wkt';
import {
  TelegramFailure,
  TelegramMediaType,
  TelegramOutcome,
  TelegramParseMode,
  type TelegramDelivery,
} from '../../api/panmail/v1/telegram_pb';

/** Where a delivery stands. One table, so a badge and a filter cannot disagree. */
export const OUTCOMES: Record<TelegramOutcome, { label: string; color: string; hint: string }> = {
  [TelegramOutcome.UNSPECIFIED]: { label: 'Unknown', color: 'gray', hint: '' },
  [TelegramOutcome.QUEUED]: { label: 'Queued', color: 'gray', hint: 'Waiting to be sent.' },
  [TelegramOutcome.SENT]: { label: 'Sent', color: 'green', hint: 'Telegram put it in the chat.' },
  [TelegramOutcome.RETRYING]: { label: 'Retrying', color: 'yellow', hint: 'Telegram was busy or unreachable; it goes again.' },
  [TelegramOutcome.FAILED]: { label: 'Failed', color: 'red', hint: 'Telegram refused it, or retries ran out.' },
};

/** Why a delivery failed, in a few words. */
export const FAILURES: Record<TelegramFailure, { label: string; hint: string }> = {
  [TelegramFailure.UNSPECIFIED]: { label: '', hint: '' },
  [TelegramFailure.BLOCKED]: { label: 'Blocked the bot', hint: 'The person blocked the bot. A message from them unblocks it.' },
  [TelegramFailure.CHAT_NOT_FOUND]: { label: 'Chat not found', hint: 'The person never pressed Start on the bot, or the chat id is wrong.' },
  [TelegramFailure.NOT_A_MEMBER]: { label: 'Not in the chat', hint: 'The bot was removed from the group or channel, or may not post there.' },
  [TelegramFailure.DEACTIVATED]: { label: 'Account deleted', hint: 'The Telegram account no longer exists.' },
  [TelegramFailure.BAD_REQUEST]: { label: 'Refused', hint: 'Telegram refused the message as written: see the reason.' },
  [TelegramFailure.UNAUTHORIZED]: { label: 'Token refused', hint: 'Telegram refused the bot token.' },
  [TelegramFailure.UNKNOWN]: { label: 'Unknown', hint: 'The answer never came; it may be in the chat. Check before retrying.' },
  [TelegramFailure.GAVE_UP]: { label: 'Gave up', hint: 'Telegram stayed busy through every retry.' },
};

/** Outcomes a person filters by, in the order a funnel reads. */
export const OUTCOME_FILTERS: TelegramOutcome[] = [
  TelegramOutcome.SENT,
  TelegramOutcome.QUEUED,
  TelegramOutcome.RETRYING,
  TelegramOutcome.FAILED,
];

/** What a message carries, with the file types Telegram takes for each. */
export const MEDIA_TYPES: { value: TelegramMediaType; label: string; accept?: string; name: string }[] = [
  { value: TelegramMediaType.TEXT, label: 'Text', name: 'text' },
  { value: TelegramMediaType.PHOTO, label: 'Photo', accept: 'image/jpeg,image/png,image/webp', name: 'photo' },
  { value: TelegramMediaType.DOCUMENT, label: 'File', name: 'document' },
  { value: TelegramMediaType.VIDEO, label: 'Video', accept: 'video/mp4', name: 'video' },
  { value: TelegramMediaType.AUDIO, label: 'Audio', accept: 'audio/mpeg,audio/mp4,audio/x-m4a', name: 'audio' },
  { value: TelegramMediaType.VOICE, label: 'Voice note', accept: 'audio/ogg', name: 'voice' },
  { value: TelegramMediaType.ANIMATION, label: 'GIF', accept: 'image/gif,video/mp4', name: 'animation' },
];

export const mediaLabel = (name: string): string => MEDIA_TYPES.find((m) => m.name === name)?.label ?? name;

export const PARSE_MODES: { value: TelegramParseMode; label: string }[] = [
  { value: TelegramParseMode.UNSPECIFIED, label: 'Plain text' },
  { value: TelegramParseMode.HTML, label: 'HTML' },
  { value: TelegramParseMode.MARKDOWN_V2, label: 'MarkdownV2' },
];

/** Telegram's bounds on a message. */
export const MAX_TEXT = 4096;
export const MAX_CAPTION = 1024;
/** What the console uploads in one call; Telegram takes up to 10 MB for a photo. */
export const MAX_UPLOAD = 35 * 1024 * 1024;
export const MAX_PHOTO = 10 * 1024 * 1024;

export const CHAT_TYPES: Record<string, string> = {
  private: 'Person', group: 'Group', supergroup: 'Group', channel: 'Channel',
};

/** Final failures the operator may queue again. */
export function canRetry(d: Pick<TelegramDelivery, 'outcome'>): boolean {
  return d.outcome === TelegramOutcome.FAILED;
}

export function formatTime(ts: Timestamp | undefined): string {
  return ts ? timestampDate(ts).toLocaleString() : '';
}

/** Share of a total, to one decimal, or a dash with nothing sent. */
export function percent(part: bigint, total: bigint): string {
  if (total <= 0n) return '—';
  return `${Number((part * 1000n) / total) / 10}%`;
}

export function formatBytes(n: bigint | number): string {
  const v = Number(n);
  if (v < 1024) return `${v} B`;
  if (v < 1024 * 1024) return `${(v / 1024).toFixed(1)} KB`;
  return `${(v / 1024 / 1024).toFixed(1)} MB`;
}

export interface Chat {
  chatId: string;
  name: string;
}

const CHAT_ID = /^-?\d{1,20}$/;
const USERNAME = /^@[A-Za-z0-9_]{4,32}$/;

/**
 * Pasted or uploaded chats, one a line: a chat id (a number, negative for a
 * group or channel) or a public channel's @username, then optionally a name,
 * split by a comma, semicolon or tab. A first line that is not a chat is taken
 * as a header and skipped. Returns the first problem instead, by line.
 */
export function parseChats(text: string): { chats: Chat[] } | { error: string } {
  const chats: Chat[] = [];
  const seen = new Set<string>();
  const lines = text.split(/\r?\n/);
  const first = lines.findIndex((l) => l.trim() !== '');
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim();
    if (!line) continue;
    const cells = line.split(/[,;\t]/).map((c) => c.trim().replace(/^"(.*)"$/, '$1'));
    const id = cells[0];
    if (!CHAT_ID.test(id) && !USERNAME.test(id)) {
      if (chats.length === 0 && i === first && !/\d/.test(id) && !id.startsWith('@')) continue;
      return { error: `Line ${i + 1}: “${id}” is not a chat id (such as 123456789 or -1001234567890) or a channel’s @username.` };
    }
    const key = id.toLowerCase();
    if (seen.has(key)) return { error: `Line ${i + 1}: ${id} is listed twice.` };
    seen.add(key);
    chats.push({ chatId: id, name: cells.slice(1).join(' ').trim() });
  }
  return { chats };
}

export interface Button {
  text: string;
  url: string;
  callbackData: string;
}

/**
 * Inline buttons, one row a line; buttons of a row are split by “||”. Each is
 * “Label | https://link” for a link, or “Label | data” for a button whose
 * press comes back to you as a webhook.
 */
export function parseButtons(text: string): { rows: Button[][] } | { error: string } {
  const rows: Button[][] = [];
  const lines = text.split(/\r?\n/);
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim();
    if (!line) continue;
    const row: Button[] = [];
    for (const cell of line.split('||')) {
      const [label, ...rest] = cell.split('|');
      const value = rest.join('|').trim();
      const t = label.trim();
      if (!t || !value) return { error: `Line ${i + 1}: write each button as “Label | link or data”.` };
      if ([...t].length > 64) return { error: `Line ${i + 1}: a button’s label is at most 64 characters.` };
      if (/^(https?|tg):\/\//i.test(value)) {
        row.push({ text: t, url: value, callbackData: '' });
      } else {
        if (new TextEncoder().encode(value).length > 64) return { error: `Line ${i + 1}: button data is at most 64 bytes.` };
        row.push({ text: t, url: '', callbackData: value });
      }
    }
    if (row.length > 8) return { error: `Line ${i + 1}: a row holds at most 8 buttons.` };
    rows.push(row);
  }
  if (rows.length > 10) return { error: 'At most 10 rows of buttons.' };
  return { rows };
}

/** How a chat is named in a list: its title, else its username, else its id. */
export function chatLabel(c: { title: string; username: string; chatId: string }): string {
  return c.title || (c.username ? `@${c.username}` : c.chatId);
}
