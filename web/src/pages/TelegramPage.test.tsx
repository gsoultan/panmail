import { afterEach, describe, expect, mock, test } from 'bun:test';
import React from 'react';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { MantineProvider } from '@mantine/core';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  TelegramBotHealth, TelegramDirection, TelegramFailure, TelegramMediaType, TelegramOutcome,
} from '../api/panmail/v1/telegram_pb';

/**
 * The Telegram page against a stubbed service: the report retries a failed
 * delivery, send checks its input before calling the server, the bots tab
 * connects a webhook, and the inbox replies, but not to a chat that blocked
 * the bot.
 */

const sends: any[] = [];
const retried: string[][] = [];
const replies: any[] = [];
const connected: string[] = [];

mock.module('../features/telegram/services/telegram', () => ({
  telegramService: {
    listBots: async () => ({
      bots: [{
        id: 'b1', name: 'Orders', username: 'acme_orders_bot', firstName: 'Acme Orders', canJoinGroups: true,
        webhookConnected: false, health: TelegramBotHealth.HEALTHY, rateLimitPerSecond: 0,
      }],
    }),
    getReport: async () => ({ report: { total: 10n, queued: 0n, retrying: 0n, sent: 8n, failed: 1n, blocked: 1n, received: 4n } }),
    listDeliveries: async () => ({
      deliveries: [
        { id: 'd1', messageId: 'm1', chatId: '123456789', chatName: 'Ana', outcome: TelegramOutcome.FAILED, failure: TelegramFailure.UNSPECIFIED, attempts: 6, errorMessage: 'Bad Request: message is too long' },
        { id: 'd2', messageId: 'm1', chatId: '-1001234567890', chatName: 'Ops', outcome: TelegramOutcome.SENT, failure: 0, attempts: 1, errorMessage: '' },
      ],
      nextPageToken: '',
    }),
    listMessages: async () => ({ messages: [] }),
    retry: async (ids: string[]) => { retried.push(ids); return { requeued: ids.length }; },
    connectWebhook: async (id: string) => { connected.push(id); return { bot: { id, username: 'acme_orders_bot' } }; },
    send: async (req: unknown) => { sends.push(req); return { message: { id: 'm9', name: '', recipients: 2 }, duplicate: false }; },
    getMessage: async () => ({ message: undefined }),
    listConversations: async () => ({
      conversations: [
        { id: 'c1', botId: 'b1', chatId: '123456789', chatType: 'private', title: 'Ana', username: 'ana', lastPreview: 'Where is my order?', unread: 1, blocked: false },
        { id: 'c2', botId: 'b1', chatId: '555', chatType: 'private', title: 'Budi', username: '', lastPreview: 'bye', unread: 0, blocked: true },
      ],
    }),
    listChat: async (id: string) => ({
      conversation: id === 'c1'
        ? { id: 'c1', botId: 'b1', chatId: '123456789', chatType: 'private', title: 'Ana', username: 'ana', unread: 0, blocked: false }
        : { id: 'c2', botId: 'b1', chatId: '555', chatType: 'private', title: 'Budi', username: '', unread: 0, blocked: true },
      messages: [
        { id: 'x2', direction: TelegramDirection.INBOUND, type: 'callback', text: 'track:A-1042', telegramMessageId: 0n, replyToMessageId: 0n, fileSize: 0n },
        { id: 'x1', direction: TelegramDirection.INBOUND, type: 'text', text: 'Where is my order?', senderName: 'Ana', telegramMessageId: 41n, replyToMessageId: 0n, fileSize: 0n },
      ],
    }),
    search: async () => ({ hits: [] }),
    reply: async (req: unknown) => { replies.push(req); return {}; },
    markRead: async () => ({}),
    uploadMedia: async () => 'media1',
    download: async () => ({ fileName: 'a.txt', contentType: 'text/plain', content: new Uint8Array() }),
  },
}));

const { TelegramPage } = await import('./TelegramPage');

const renderPage = async () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <MantineProvider>
        <TelegramPage />
      </MantineProvider>
    </QueryClientProvider>,
  );
  await act(async () => {});
};

const openTab = async (name: RegExp) => {
  await act(async () => { fireEvent.click(screen.getByRole('tab', { name })); });
  await act(async () => {});
};

afterEach(cleanup);

describe('TelegramPage', () => {
  test('the report shows counts and rows, and retries a failed one', async () => {
    await renderPage();
    expect(screen.getByText('80%')).toBeTruthy();
    expect(screen.getAllByText('123456789').length).toBeGreaterThan(0);
    const boxes = screen.getAllByLabelText('Select for retry');
    expect(boxes.length).toBe(1);
    await act(async () => { fireEvent.click(boxes[0]); });
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /Retry/ })); });
    expect(retried).toEqual([['d1']]);
  });

  test('send checks the message and chats before calling the server', async () => {
    await renderPage();
    await openTab(/^Send$/);
    await act(async () => {});
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /^Send$/ })); });
    expect(sends.length).toBe(0);

    await act(async () => {
      fireEvent.change(screen.getByLabelText(/^Text/), { target: { value: 'Your order shipped' } });
      fireEvent.change(screen.getByLabelText(/^Buttons/), { target: { value: 'Track | https://example.com/t/1' } });
      fireEvent.change(screen.getByLabelText('Chats'), { target: { value: '123456789, Ana\n@acme_news' } });
    });
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /^Send$/ })); });
    await act(async () => {});
    expect(sends).toHaveLength(1);
    expect(sends[0]).toMatchObject({
      botId: 'b1',
      recipients: [{ chatId: '123456789', name: 'Ana' }, { chatId: '@acme_news', name: '' }],
      content: { type: TelegramMediaType.TEXT, text: 'Your order shipped', buttons: [{ buttons: [{ text: 'Track', url: 'https://example.com/t/1' }] }] },
    });
  });

  test('the bots tab connects a webhook', async () => {
    await renderPage();
    await openTab(/Bots/);
    expect(await screen.findByText('@acme_orders_bot')).toBeTruthy();
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /^Connect$/ })); });
    expect(connected).toEqual(['b1']);
  });

  test('the inbox replies to a message, and not to a chat that blocked the bot', async () => {
    await renderPage();
    await openTab(/Inbox/);
    await act(async () => { fireEvent.click(screen.getByText('Ana')); });
    await act(async () => {});
    expect(await screen.findByText('track:A-1042')).toBeTruthy();
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Reply to this message' })); });
    await act(async () => { fireEvent.change(screen.getByLabelText('Reply'), { target: { value: 'On its way!' } }); });
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /^Reply$/ })); });
    await act(async () => {});
    expect(replies).toEqual([{ conversationId: 'c1', replyToMessageId: 41n, content: { type: TelegramMediaType.TEXT, text: 'On its way!', mediaId: '' } }]);

    await act(async () => { fireEvent.click(screen.getByText('Budi')); });
    await act(async () => {});
    expect(await screen.findByText('This person blocked the bot')).toBeTruthy();
    expect(screen.queryByLabelText('Reply')).toBeNull();
  });

  test('the inbox hands a chat to the Send tab', async () => {
    await renderPage();
    await openTab(/Inbox/);
    await act(async () => { fireEvent.click(screen.getByText('Ana')); });
    await act(async () => {});
    await act(async () => { fireEvent.click(await screen.findByRole('button', { name: /New send/ })); });
    await act(async () => {});
    expect((screen.getByLabelText('Chats') as HTMLTextAreaElement).value).toBe('123456789, Ana');
  });
});
