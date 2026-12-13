import { describe, expect, test } from 'bun:test';
import { timestampFromDate } from '@bufbuild/protobuf/wkt';
import { WhatsAppOutcome, WhatsAppStatus } from '../../api/panmail/v1/whatsapp_pb';
import {
  OUTCOMES, STATUSES, canRetry, countPlaceholders, parseRecipients, percent, templateButtons, templateHeader, templateParts,
  variableContext, windowLeft,
} from './labels';

describe('whatsapp labels', () => {
  test('every outcome and status has a label', () => {
    for (const v of Object.values(WhatsAppOutcome).filter((x) => typeof x === 'number')) {
      expect(OUTCOMES[v as WhatsAppOutcome].label).toBeTruthy();
    }
    for (const v of Object.values(WhatsAppStatus).filter((x) => typeof x === 'number')) {
      expect(STATUSES[v as WhatsAppStatus].label).toBeTruthy();
    }
  });

  test('only a failed delivery can be retried', () => {
    expect(canRetry({ outcome: WhatsAppOutcome.FAILED })).toBe(true);
    expect(canRetry({ outcome: WhatsAppOutcome.ACCEPTED })).toBe(false);
  });

  test('percent', () => {
    expect(percent(1n, 4n)).toBe('25%');
    expect(percent(0n, 0n)).toBe('—');
  });

  test.each([
    ['one number', '6281234567890', 0, { recipients: [{ number: '6281234567890', name: '', values: [] }] }],
    ['header, name and values', 'number,name,amount\n+62 812-3456-7890, Ana, 100\n\n6289900000000;Budi;200', 1, {
      recipients: [
        { number: '6281234567890', name: 'Ana', values: ['100'] },
        { number: '6289900000000', name: 'Budi', values: ['200'] },
      ],
    }],
    ['local form', '081234567890', 0, { error: 'Line 1: write 081234567890 in international form, such as 6281234567890.' }],
    ['wrong value count', '6281234567890,Ana', 1, {
      error: 'Line 1: the template takes 1 value(s); this line has 0. Fill the values above to use them for every line.',
    }],
    ['duplicate', '6281234567890\n6281234567890', 0, { error: 'Line 2: 6281234567890 is listed twice.' }],
    ['text after the first line', '6281234567890\nhello', 0, { error: 'Line 2: “hello” is not a phone number.' }],
  ])('parseRecipients: %s', (_name, text, vars, want) => {
    expect(parseRecipients(text as string, vars as number)).toEqual(want as never);
  });

  test('windowLeft', () => {
    const now = new Date('2026-12-12T10:00:00Z');
    expect(windowLeft(timestampFromDate(new Date('2026-12-12T12:30:00Z')), now)).toBe('2h 30m left');
    expect(windowLeft(timestampFromDate(new Date('2026-12-12T10:05:00Z')), now)).toBe('5m left');
    expect(windowLeft(timestampFromDate(new Date('2026-12-12T09:00:00Z')), now)).toBe('Closed');
    expect(windowLeft(undefined, now)).toBe('Closed');
  });

  test('countPlaceholders counts distinct values', () => {
    expect(countPlaceholders('Hi {{1}}, invoice {{2}} is {{ 2 }}')).toBe(2);
    expect(countPlaceholders('No values')).toBe(0);
  });
});

describe('template details', () => {
  test('templateHeader reads a media or text header', () => {
    expect(templateHeader('{"format":"DOCUMENT"}')).toEqual({ format: 'DOCUMENT', text: '' });
    expect(templateHeader('{"format":"TEXT","text":"Order {{1}}"}')).toEqual({ format: 'TEXT', text: 'Order {{1}}' });
    expect(templateHeader('')).toBeNull();
    expect(templateHeader('not json')).toBeNull();
  });

  test('templateButtons reads each button', () => {
    expect(templateButtons('[{"type":"url","text":"Track","url":"https://x.example/{{1}}"},{"type":"QUICK_REPLY","text":"Stop"}]'))
      .toEqual([{ type: 'URL', text: 'Track', url: 'https://x.example/{{1}}' }, { type: 'QUICK_REPLY', text: 'Stop', url: '' }]);
    expect(templateButtons('{}')).toEqual([]);
  });

  test('templateParts cuts out each placeholder', () => {
    expect(templateParts('Hi {{1}}, invoice {{ 2 }}.')).toEqual([
      { text: 'Hi ' }, { variable: 1 }, { text: ', invoice ' }, { variable: 2 }, { text: '.' },
    ]);
  });

  test('variableContext shows the words around a value', () => {
    expect(variableContext('Hi {{1}}, your invoice {{2}} is due', 2, 8)).toBe('…invoice {{2}} is due');
    expect(variableContext('Hi', 1)).toBe('');
  });

  test('parseRecipients takes shared values for a line without its own', () => {
    expect(parseRecipients('6281234567890, Ana\n6289900000000, Budi, INV-2', 1, ['INV-1'])).toEqual({
      recipients: [
        { number: '6281234567890', name: 'Ana', values: ['INV-1'] },
        { number: '6289900000000', name: 'Budi', values: ['INV-2'] },
      ],
    });
    expect(parseRecipients('6281234567890, Ana', 1, [''])).toEqual({
      error: 'Line 1: the template takes 1 value(s); this line has 0. Fill the values above to use them for every line.',
    });
  });
});
