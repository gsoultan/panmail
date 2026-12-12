import { describe, expect, test } from 'bun:test';
import { parseSuppressionFile, WORKER_THRESHOLD_BYTES } from './parseSuppressionFile';

describe('parseSuppressionFile', () => {
  test('parses a small file in place, the same way as parseSuppressionList', async () => {
    const file = new Blob(['email,reason\na@example.com,"bounced, full"\n\nb@example.com\n']);
    expect(file.size).toBeLessThan(WORKER_THRESHOLD_BYTES);
    expect(await parseSuppressionFile(file)).toEqual({
      entries: [
        { email: 'a@example.com', reason: 'bounced, full' },
        { email: 'b@example.com', reason: '' },
      ],
      skipped: [],
    });
  });
});
