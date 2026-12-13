import { afterEach, describe, expect, mock, test } from 'bun:test';
import React from 'react';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { MantineProvider } from '@mantine/core';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { timestampFromDate } from '@bufbuild/protobuf/wkt';
import {
  WhatsAppDirection, WhatsAppOutcome, WhatsAppProviderHealth, WhatsAppProviderKind, WhatsAppSendMode, WhatsAppStatus,
} from '../api/panmail/v1/whatsapp_pb';

/**
 * The WhatsApp page against a stubbed service: the report shows counts and
 * retries a failed delivery, send refuses a bad recipient list without
 * calling the server, and the inbox only offers a reply inside the window.
 */

const sends: unknown[] = [];
const retried: string[][] = [];
const replies: unknown[] = [];
const histories: Array<{ number: string; query: string }> = [];
const created: Array<Record<string, unknown>> = [];
const hour = 3_600_000;

mock.module('../features/whatsapp/services/whatsapp', () => ({
  whatsappService: {
    listProviders: async () => ({
      providers: [{
        id: 'p1', name: 'Care', phoneNumber: '6281100000000', accountName: 'Acme', clientId: 'cid',
        channelIntegrationId: 'ci1', webhookConnected: false, health: WhatsAppProviderHealth.UNHEALTHY, healthNote: 'unauthorized',
      }],
    }),
    getReport: async () => ({ report: { total: 10n, queued: 0n, retrying: 0n, accepted: 8n, failed: 2n, sent: 1n, delivered: 4n, read: 3n, whatsappFailed: 0n } }),
    listDeliveries: async () => ({
      deliveries: [
        { id: 'd1', messageId: 'm1', toNumber: '6281234567890', toName: 'Ana', outcome: WhatsAppOutcome.FAILED, status: 0, attempts: 6, errorMessage: 'busy' },
        { id: 'd2', messageId: 'm1', toNumber: '6289876543210', toName: '', outcome: WhatsAppOutcome.ACCEPTED, status: WhatsAppStatus.READ, attempts: 1, errorMessage: '' },
      ],
      nextPageToken: '',
    }),
    listMessages: async () => ({ messages: [{ id: 'm1', name: 'December', templateName: 'invoice_ready', mode: WhatsAppSendMode.DIRECT, recipients: 2, bulkState: 0 }] }),
    createProvider: async (p: Record<string, unknown>) => { created.push(p); return {}; },
    connectWebhooks: async () => ({
      provider: { id: 'p1', name: 'Care', kind: WhatsAppProviderKind.META },
      webhookUrl: 'https://panmail.example/hooks/whatsapp/p1/s3cret', verifyToken: 's3cret', statusUrl: '',
    }),
    retry: async (ids: string[]) => { retried.push(ids); return { requeued: ids.length }; },
    listTemplates: async () => ({
      templates: [{ id: 't1', name: 'invoice_ready', language: 'id', category: 'UTILITY', status: 'APPROVED', body: 'Hi {{1}}, invoice {{2}}', variables: 2 }],
    }),
    send: async (req: unknown) => { sends.push(req); return { message: undefined, duplicate: false }; },
    getMessage: async () => ({ message: undefined }),
    listConversations: async () => ({
      conversations: [
        { id: 'c1', customerName: 'Ana', customerNumber: '6281234567890', lastPreview: 'Hello', unread: 0, windowOpen: true },
        { id: 'c2', customerName: 'Budi', customerNumber: '6289876543210', lastPreview: 'Old', unread: 0, windowOpen: false },
      ],
    }),
    listChat: async (id: string) => ({
      conversation: id === 'c1'
        ? { id: 'c1', customerName: 'Ana', customerNumber: '6281234567890', windowOpen: true, windowClosesAt: timestampFromDate(new Date(Date.now() + 5 * hour)) }
        : { id: 'c2', customerName: 'Budi', customerNumber: '6289876543210', windowOpen: false },
      messages: [{ id: 'x1', direction: WhatsAppDirection.INBOUND, text: id === 'c1' ? 'Hello' : 'Old', type: 'text', status: 0 }],
    }),
    history: async (_p: string, number: string, query: string) => {
      const ana = number === '6281234567890';
      const items = ana
        ? [
          { id: 'h3', providerId: 'p1', conversationId: 'c1', direction: WhatsAppDirection.INBOUND, type: 'text', text: 'Hello', status: 0, outcome: 0 },
          { id: 'h1', providerId: 'p1', messageId: 'm1', direction: WhatsAppDirection.OUTBOUND, type: 'template', templateName: 'invoice_ready', text: 'Hi {{1}}, invoice {{2}}', status: WhatsAppStatus.READ, outcome: WhatsAppOutcome.ACCEPTED },
        ]
        : [
          { id: 'h2', providerId: 'p1', messageId: 'm1', direction: WhatsAppDirection.OUTBOUND, type: 'template', templateName: 'invoice_ready', text: 'Hi {{1}}', status: WhatsAppStatus.FAILED, outcome: WhatsAppOutcome.ACCEPTED, errorMessage: 'Not on WhatsApp: this number cannot receive WhatsApp messages (code 131026)' },
        ];
      histories.push({ number, query });
      return {
        number, customerName: ana ? 'Ana' : 'Budi',
        conversations: ana
          ? [{ id: 'c1', providerId: 'p1', customerName: 'Ana', customerNumber: number, windowOpen: true, unread: 0, windowClosesAt: timestampFromDate(new Date(Date.now() + 5 * hour)) }]
          : [{ id: 'c2', providerId: 'p1', customerName: 'Budi', customerNumber: number, windowOpen: false, unread: 0 }],
        items: query ? items.filter((i) => i.text.toLowerCase().includes(query.toLowerCase())) : items,
      };
    },
    search: async (_p: string, query: string) => ({
      hits: query === 'hello' ? [{
        message: { id: 'x1', conversationId: 'c1', text: 'Hello', type: 'text' },
        conversation: { id: 'c1', customerName: 'Ana', customerNumber: '6281234567890' },
      }] : [],
    }),
    reply: async (req: unknown) => { replies.push(req); return {}; },
    markRead: async () => ({}),
  },
}));

const { WhatsAppPage } = await import('./WhatsAppPage');

const renderPage = async () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <MantineProvider>
        <WhatsAppPage />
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

describe('WhatsAppPage', () => {
  test('the report shows counts and rows, and retries a failed one', async () => {
    await renderPage();
    expect(screen.getByText('80%')).toBeTruthy();
    expect(screen.getAllByText('6281234567890').length).toBeGreaterThan(0);
    const boxes = screen.getAllByLabelText('Select for retry');
    expect(boxes.length).toBe(1);
    await act(async () => { fireEvent.click(boxes[0]); });
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /Retry/ })); });
    expect(retried).toEqual([['d1']]);
  });

  test('send refuses a list without a template’s values', async () => {
    await renderPage();
    await openTab(/^Send$/);
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /^Send$/ })); });
    expect(sends.length).toBe(0);
  });

  test('a paused number with no webhooks says so', async () => {
    await renderPage();
    await openTab(/Providers/);
    expect(await screen.findByText('Paused')).toBeTruthy();
    expect(screen.getByRole('button', { name: /Connect/ })).toBeTruthy();
  });

  test('a provider is added for the API it uses, with that API’s fields', async () => {
    await renderPage();
    await openTab(/Providers/);
    expect(screen.getByText('Qontak')).toBeTruthy();
    await act(async () => { fireEvent.click(screen.getAllByRole('button', { name: /Add WhatsApp number/ })[0]); });
    expect(await screen.findByText('Qontak API credentials')).toBeTruthy();

    await act(async () => { fireEvent.click(screen.getByLabelText('Meta Cloud API')); });
    expect(screen.getByText('Meta Cloud API credentials')).toBeTruthy();
    expect(screen.getByLabelText(/App secret/)).toBeTruthy();
    expect(screen.getByRole('button', { name: /Find WhatsApp numbers/ })).toBeTruthy();

    await act(async () => { fireEvent.click(screen.getByLabelText('Twilio')); });
    expect(screen.queryByLabelText(/App secret/)).toBeNull();
    expect(screen.queryByRole('button', { name: /Find WhatsApp numbers/ })).toBeNull();
    const add = screen.getByRole('button', { name: /^Add number$/ });
    expect((add as HTMLButtonElement).disabled).toBe(true);
    await act(async () => {
      fireEvent.change(screen.getByLabelText(/^Name/), { target: { value: 'Sales' } });
      fireEvent.change(screen.getByLabelText(/Account SID/), { target: { value: 'AC123' } });
      fireEvent.change(screen.getByLabelText(/Auth token/), { target: { value: 'tok' } });
      fireEvent.change(screen.getByLabelText(/WhatsApp sender/), { target: { value: '+14155238886' } });
    });
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /^Add number$/ })); });
    expect(created).toHaveLength(1);
    expect(created[0]).toMatchObject({
      kind: WhatsAppProviderKind.TWILIO, name: 'Sales', clientId: 'AC123', clientSecret: 'tok',
      signingSecret: '', channelIntegrationId: '+14155238886',
    });
  });

  test('connecting a Meta number shows the URL and verify token to paste', async () => {
    await renderPage();
    await openTab(/Providers/);
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /^Connect$/ })); });
    expect(await screen.findByText(/Paste this into Meta Cloud API/)).toBeTruthy();
    expect(screen.getByText('https://panmail.example/hooks/whatsapp/p1/s3cret')).toBeTruthy();
    expect(screen.getByText('s3cret')).toBeTruthy();
  });

  test('the inbox replies inside the window and explains a closed one', async () => {
    await renderPage();
    await openTab(/Inbox/);
    await act(async () => { fireEvent.click(screen.getByText('Ana')); });
    await act(async () => {});
    expect(await screen.findByText(/left$/)).toBeTruthy();
    expect(screen.getByText(/Template · invoice_ready/)).toBeTruthy();
    await act(async () => { fireEvent.change(await screen.findByLabelText('Reply'), { target: { value: 'Thanks!' } }); });
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /^Reply$/ })); });
    expect(replies).toEqual([{ conversationId: 'c1', type: 'text', text: 'Thanks!' }]);

    await act(async () => { fireEvent.click(screen.getByText('Budi')); });
    await act(async () => {});
    expect(await screen.findByText('The 24-hour window is closed')).toBeTruthy();
    expect(screen.queryByLabelText('Reply')).toBeNull();
    expect(screen.getByText(/Not on WhatsApp/)).toBeTruthy();
  });

  test('the inbox searches messages and opens a number history', async () => {
    await renderPage();
    await openTab(/Inbox/);
    const box = screen.getByPlaceholderText('Words of a message, a name or a number');
    await act(async () => { fireEvent.change(box, { target: { value: 'hello' } }); });
    await act(async () => { fireEvent.keyDown(box, { key: 'Enter' }); });
    await act(async () => {});
    expect(await screen.findByText(/1 message\(s\) match/)).toBeTruthy();

    // A number opens its history even with no conversation.
    await act(async () => { fireEvent.change(box, { target: { value: '+62 899 0000 1111' } }); });
    await act(async () => { fireEvent.keyDown(box, { key: 'Enter' }); });
    await act(async () => {});
    expect(histories.at(-1)).toEqual({ number: '6289900001111', query: '' });
  });

  test('a closed window hands the customer to the Send tab', async () => {
    await renderPage();
    await openTab(/Inbox/);
    await act(async () => { fireEvent.click(screen.getByText('Budi')); });
    await act(async () => {});
    await act(async () => { fireEvent.click(await screen.findByRole('button', { name: /Send a template to Budi/ })); });
    await act(async () => {});
    expect((screen.getByLabelText('Recipients') as HTMLTextAreaElement).value).toBe('6289876543210, Budi');
  });
});
