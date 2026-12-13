import { describe, expect, it } from 'bun:test';
import { chatLabel, parseButtons, parseChats, percent } from './labels';

describe('parseChats', () => {
  it('reads ids, usernames and names, and skips a header', () => {
    const r = parseChats('chat_id,name\n123456789, Budi\n-1001234567890;Order updates\n@acme_news');
    expect(r).toEqual({
      chats: [
        { chatId: '123456789', name: 'Budi' },
        { chatId: '-1001234567890', name: 'Order updates' },
        { chatId: '@acme_news', name: '' },
      ],
    });
  });

  it('names the line of a problem', () => {
    expect(parseChats('123\nabc12')).toEqual({ error: expect.stringContaining('Line 2') });
    expect(parseChats('123\n123')).toEqual({ error: expect.stringContaining('listed twice') });
    expect(parseChats('@ab')).toEqual({ error: expect.stringContaining('Line 1') });
  });
});

describe('parseButtons', () => {
  it('reads rows of links and data', () => {
    expect(parseButtons('Track | https://example.com/t/1 || Help | help\n\nCancel | cancel:42')).toEqual({
      rows: [
        [{ text: 'Track', url: 'https://example.com/t/1', callbackData: '' }, { text: 'Help', url: '', callbackData: 'help' }],
        [{ text: 'Cancel', url: '', callbackData: 'cancel:42' }],
      ],
    });
  });

  it('refuses a button without a value or with long data', () => {
    expect(parseButtons('Track')).toHaveProperty('error');
    expect(parseButtons(`Go | ${'x'.repeat(65)}`)).toHaveProperty('error');
  });
});

describe('labels', () => {
  it('names a chat by title, username or id', () => {
    expect(chatLabel({ title: '', username: 'budi', chatId: '42' })).toBe('@budi');
    expect(chatLabel({ title: '', username: '', chatId: '42' })).toBe('42');
  });

  it('gives shares', () => {
    expect(percent(1n, 3n)).toBe('33.3%');
    expect(percent(0n, 0n)).toBe('—');
  });
});
