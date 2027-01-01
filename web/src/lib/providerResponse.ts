import { timestampDate } from '@bufbuild/protobuf/wkt';
import type { ProviderResponse } from '../api/panmail/v1/common_pb';

/** Where an answer came from, its status and when, in one line. */
export function responseNote(r: ProviderResponse): string {
  const from = r.source === 'Webhook' ? 'From a webhook' : `From ${r.source}${r.via ? `'s ${r.via}` : ''}`;
  const status = r.httpStatus ? `${r.source === 'SMTP' ? 'SMTP' : 'HTTP'} ${r.httpStatus}` : '';
  return [from, status, r.at ? timestampDate(r.at).toLocaleString() : ''].filter(Boolean).join(' · ');
}

/**
 * JSON with a line per value, its text otherwise untouched. JSON.stringify
 * over JSON.parse would do for most answers, but it rounds the long ids some
 * providers send as numbers. Anything that is not JSON comes back as it is.
 */
export function prettyJson(text: string): string {
  try {
    const v: unknown = JSON.parse(text);
    if (v === null || typeof v !== 'object') return text;
  } catch {
    return text;
  }
  let out = '';
  let depth = 0;
  const line = () => `\n${'  '.repeat(depth)}`;
  // A string, or one character outside strings.
  const parts = text.match(/"(?:[^"\\]|\\.)*"|[^\s]/g) ?? [];
  parts.forEach((p, i) => {
    if (p === '{' || p === '[') {
      depth += 1;
      const next = parts[i + 1];
      out += next === '}' || next === ']' ? p : p + line();
    } else if (p === '}' || p === ']') {
      depth -= 1;
      const prev = parts[i - 1];
      out += prev === '{' || prev === '[' ? p : line() + p;
    } else if (p === ',') {
      out += p + line();
    } else {
      out += p === ':' ? ': ' : p;
    }
  });
  return out;
}
