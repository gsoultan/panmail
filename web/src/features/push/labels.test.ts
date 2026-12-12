import { describe, expect, test } from 'bun:test';
import { create } from '@bufbuild/protobuf';
import { PushDeliverySchema, PushOutcome } from '../../api/panmail/v1/push_pb';
import { canRetry, deliveriesCsv, OUTCOMES, parseData, parseTokens, percent, rowsToData, describeServiceAccount } from './labels';

describe('push labels', () => {
  test('every outcome has a label', () => {
    for (const v of Object.values(PushOutcome).filter((x) => typeof x === 'number')) {
      expect(OUTCOMES[v as PushOutcome].label).toBeTruthy();
    }
  });

  test('parseTokens drops blanks and duplicates', () => {
    expect(parseTokens('a\n\n b \na,c')).toEqual(['a', 'b', 'c']);
  });

  test('describeServiceAccount names the project of a key, and nothing for anything else', () => {
    expect(describeServiceAccount('{"project_id":"demo","client_email":"push@demo.iam"}')).toEqual({ projectId: 'demo', clientEmail: 'push@demo.iam' });
    expect(describeServiceAccount('{"project_id":"demo"}')).toBeNull();
    expect(describeServiceAccount('not json')).toBeNull();
  });

  test('rowsToData skips blank rows and names a bad one', () => {
    expect(rowsToData([{ key: ' order ', value: '42' }, { key: '', value: '' }])).toEqual({ data: { order: '42' } });
    expect(rowsToData([{ key: '', value: 'x' }])).toEqual({ error: 'The value “x” needs a key.' });
    expect(rowsToData([{ key: 'a', value: '1' }, { key: 'a', value: '2' }])).toEqual({ error: 'The key “a” is used twice.' });
  });

  test('parseData reads key=value lines and names a bad one', () => {
    expect(parseData('order=42\n\nscreen = cart ')).toEqual({ data: { order: '42', screen: 'cart' } });
    expect(parseData('nope')).toEqual({ error: '“nope” is not key=value' });
  });

  test('percent', () => {
    expect(percent(1n, 3n)).toBe('33.3%');
    expect(percent(0n, 0n)).toBe('—');
  });

  test('only final failures can be retried', () => {
    expect(canRetry({ outcome: PushOutcome.FAILED })).toBe(true);
    expect(canRetry({ outcome: PushOutcome.INVALID_TOKEN })).toBe(false);
  });

  test('CSV quotes commas and defuses formulas', () => {
    const csv = deliveriesCsv([
      create(PushDeliverySchema, { id: 'd1', outcome: PushOutcome.REJECTED, errorMessage: '=HYPERLINK("x"), bad' }),
    ]);
    const row = csv.split('\n')[1];
    expect(row).toContain('"=HYPERLINK(""x""), bad"');
    expect(row).toContain('Rejected');
  });
});
