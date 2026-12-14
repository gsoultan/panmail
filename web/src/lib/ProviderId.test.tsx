import { describe, expect, test } from 'bun:test';
import React from 'react';
import { render } from '@testing-library/react';
import { MantineProvider } from '@mantine/core';
import { ProviderIdCell, ProviderIdField } from './ProviderId';

const id = '3d2c541c-f466-4949-9af7-490fd4355084';
const wrap = (ui: React.ReactElement) => render(<MantineProvider>{ui}</MantineProvider>);

describe('ProviderId', () => {
  test('the cell shows the id with a copy button', () => {
    const { getByText, getByLabelText } = wrap(<ProviderIdCell id={id} />);
    expect(getByText(id)).toBeTruthy();
    expect(getByLabelText('Copy provider ID')).toBeTruthy();
  });

  test('the cell names what it copies', () => {
    const { getByLabelText } = wrap(<ProviderIdCell id={id} label="bot ID" />);
    expect(getByLabelText('Copy bot ID')).toBeTruthy();
  });

  test('the field is read-only and holds the id', () => {
    const { getByDisplayValue, getByLabelText } = wrap(<ProviderIdField id={id} />);
    const input = getByDisplayValue(id) as HTMLInputElement;
    expect(input.readOnly).toBe(true);
    expect(getByLabelText('Copy provider id')).toBeTruthy();
  });
});
