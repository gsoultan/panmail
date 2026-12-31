import { afterEach, describe, expect, spyOn, test } from 'bun:test';
import React from 'react';
import { cleanup, render } from '@testing-library/react';
import { MantineProvider } from '@mantine/core';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { whatsappService } from '../services/whatsapp';
import { TemplatesPanel } from './TemplatesPanel';

afterEach(cleanup);

describe('TemplatesPanel', () => {
  test('lists each template with the id its API knows it by', async () => {
    const id = '131ee1d0-5c27-4ec3-887c-a11ceb66b561';
    const providers = spyOn(whatsappService, 'listProviders').mockResolvedValue({ providers: [{ id: 'p1', name: 'main' }] } as never);
    const templates = spyOn(whatsappService, 'listTemplates').mockResolvedValue({
      templates: [{ id, name: 'greetings', language: 'id', category: 'MARKETING', status: 'APPROVED', variables: 1, body: 'Hi {{1}}' }],
    } as never);
    const { findByText, getByLabelText } = render(
      <MantineProvider>
        <QueryClientProvider client={new QueryClient()}><TemplatesPanel /></QueryClientProvider>
      </MantineProvider>,
    );
    expect(await findByText(id)).toBeTruthy();
    expect(getByLabelText('Copy template ID')).toBeTruthy();
    providers.mockRestore();
    templates.mockRestore();
  });
});
