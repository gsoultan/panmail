import { afterEach, describe, expect, spyOn, test } from 'bun:test';
import React from 'react';
import { create, type MessageInitShape } from '@bufbuild/protobuf';
import { cleanup, render, waitFor } from '@testing-library/react';
import { MantineProvider } from '@mantine/core';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ProviderResponseKind as Kind } from '../../../api/panmail/v1/common_pb';
import {
  GetWhatsAppMessageResponseSchema, WhatsAppMessageSchema, WhatsAppOutcome as Outcome, WhatsAppSendMode, WhatsAppStatus as Status,
  type WhatsAppDeliverySchema,
} from '../../../api/panmail/v1/whatsapp_pb';
import { whatsappService } from '../services/whatsapp';
import { SendResult } from './SendResult';

const message = (delivery: MessageInitShape<typeof WhatsAppDeliverySchema>) => create(WhatsAppMessageSchema, {
  id: 'm1', mode: WhatsAppSendMode.DIRECT, recipients: 1, deliveries: [{ id: 'd1', toNumber: '6281200000001', ...delivery }],
});
const queued = message({ outcome: Outcome.QUEUED });
const reads = (...ms: ReturnType<typeof message>[]) => {
  let n = 0;
  return spyOn(whatsappService, 'getMessage').mockImplementation(async () =>
    create(GetWhatsAppMessageResponseSchema, { message: ms[Math.min(n++, ms.length - 1)] }));
};
const show = () => render(
  <MantineProvider>
    <QueryClientProvider client={new QueryClient()}>
      <SendResult sent={queued} duplicate={false} onOpen={() => {}} onClose={() => {}} />
    </QueryClientProvider>
  </MantineProvider>,
);

afterEach(cleanup);

describe('SendResult', () => {
  test('shows what the provider answered once it has, and stops asking', async () => {
    const get = reads(queued, message({
      outcome: Outcome.FAILED, errorMessage: 'Template not found',
      responses: [{ kind: Kind.SEND, source: 'Twilio', httpStatus: 400, body: '{"error":"no template"}' }],
    }));
    const { findByText, getByText } = show();
    expect(await findByText('No answer from the provider yet.')).toBeTruthy();
    expect(getByText('Queued')).toBeTruthy();
    expect(await findByText(/"no template"/, {}, { timeout: 4000 })).toBeTruthy();
    expect(getByText('From Twilio · HTTP 400')).toBeTruthy();
    expect(getByText('Failed')).toBeTruthy();
    expect(getByText('Template not found')).toBeTruthy();
    await new Promise((r) => setTimeout(r, 2200));
    expect(get).toHaveBeenCalledTimes(2);
    get.mockRestore();
  }, 10_000);

  test('keeps asking while the outcome is ahead of its answer', async () => {
    const answered = [{ kind: Kind.SEND, source: 'Meta', httpStatus: 200, body: '{}' }];
    const get = reads(message({ outcome: Outcome.FAILED }), message({ outcome: Outcome.ACCEPTED, status: Status.DELIVERED, responses: answered }));
    show();
    await waitFor(() => expect(get.mock.calls.length).toBeGreaterThan(2), { timeout: 6000 });
    get.mockRestore();
  }, 10_000);
});
