import { afterEach, describe, expect, mock, test } from 'bun:test';
import React from 'react';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { MantineProvider } from '@mantine/core';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { PushOutcome, PushProviderHealth } from '../api/panmail/v1/push_pb';

/**
 * The push page against a stubbed service: the report renders its counts and
 * rows, a failed row offers a retry, and the send form refuses to call the
 * server without a target.
 */

const sends: unknown[] = [];
const retried: string[][] = [];

mock.module('../features/push/services/push', () => ({
  pushService: {
    listProviders: async () => ({
      providers: [{ id: 'p1', name: 'Android app', projectId: 'demo-app', clientEmail: 'push@demo', health: PushProviderHealth.UNHEALTHY, healthNote: 'UNAUTHENTICATED: bad key' }],
    }),
    getReport: async () => ({
      report: {
        attempts: 10n, accepted: 7n, invalidTokens: 2n, failed: 1n, retrying: 0n, queuedNow: 3n,
        days: [{ day: '2026-12-11', accepted: 7n, invalidTokens: 2n, failed: 1n, retrying: 0n }],
        errors: [{ errorCode: 'UNREGISTERED', blame: 'token', count: 2n }],
      },
    }),
    listDeliveries: async () => ({
      deliveries: [
        { id: 'd1', messageId: 'm1', targetDisplay: 'abcdefgh…uvwxyz', outcome: PushOutcome.FAILED, platform: 1, attempts: 6, errorCode: 'UNAVAILABLE', errorMessage: 'busy' },
        { id: 'd2', messageId: 'm1', targetDisplay: 'zzzzzzzz…yyyyyy', outcome: PushOutcome.ACCEPTED, platform: 2, attempts: 1, errorCode: '', errorMessage: '' },
      ],
      nextPageToken: '',
    }),
    retry: async (ids: string[]) => { retried.push(ids); return { queued: ids.length }; },
    send: async (req: unknown) => { sends.push(req); return { messageId: 'm2', deliveries: [] }; },
    validate: async () => ({ deliveries: [] }),
    getMessage: async () => ({ message: undefined }),
    listInvalidTokens: async () => ({ tokens: [], nextPageToken: '' }),
  },
}));

const { PushPage } = await import('./PushPage');

const renderPage = async () => {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <MantineProvider>
        <PushPage />
      </MantineProvider>
    </QueryClientProvider>,
  );
  await act(async () => {});
};

afterEach(cleanup);

describe('PushPage', () => {
  test('the report shows counts, reasons and rows, and retries a failed one', async () => {
    await renderPage();
    expect(screen.getByText('70%')).toBeTruthy();
    expect(screen.getAllByText('UNREGISTERED').length).toBeGreaterThan(0);
    expect(screen.getByText('abcdefgh…uvwxyz')).toBeTruthy();

    const boxes = screen.getAllByLabelText('Select for retry');
    expect(boxes.length).toBe(1);
    await act(async () => { fireEvent.click(boxes[0]); });
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /Retry/ })); });
    expect(retried).toEqual([['d1']]);
  });

  test('send refuses an empty device list without calling the server', async () => {
    await renderPage();
    await act(async () => { fireEvent.click(screen.getByRole('tab', { name: /Send/ })); });
    await act(async () => {});
    expect(screen.getByText('Device tokens')).toBeTruthy();
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /^Send$/ })); });
    expect(sends.length).toBe(0);
  });

  test('a paused provider says so', async () => {
    await renderPage();
    await act(async () => { fireEvent.click(screen.getByRole('tab', { name: /Providers/ })); });
    await act(async () => {});
    expect(await screen.findByText('Paused')).toBeTruthy();
  });
});
