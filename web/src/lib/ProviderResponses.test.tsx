import { describe, expect, test } from 'bun:test';
import { create } from '@bufbuild/protobuf';
import { timestampFromDate } from '@bufbuild/protobuf/wkt';
import { fireEvent, render } from '@testing-library/react';
import { MantineProvider } from '@mantine/core';
import { ProviderResponseKind as Kind, ProviderResponseSchema } from '../api/panmail/v1/common_pb';
import { ProviderResponses } from './ProviderResponses';
import { prettyJson, responseNote } from './providerResponse';

const answer = (kind: Kind, body: string, more = {}) =>
  create(ProviderResponseSchema, { kind, source: 'Qontak', body, at: timestampFromDate(new Date(0)), ...more });
const show = (props: React.ComponentProps<typeof ProviderResponses>) =>
  render(<MantineProvider><ProviderResponses {...props} /></MantineProvider>);

describe('prettyJson', () => {
  test('puts each value on its line and keeps long numbers and strings as sent', () => {
    expect(prettyJson('{"id":12345678901234567890,"a":[],"b":[1, {"c":"x, {\\"y\\"}: z"}]}')).toBe(
      '{\n  "id": 12345678901234567890,\n  "a": [],\n  "b": [\n    1,\n    {\n      "c": "x, {\\"y\\"}: z"\n    }\n  ]\n}',
    );
  });

  test('leaves what is not JSON alone', () => {
    for (const text of ['250 2.0.0 Ok: queued as 4XyZ', '{"cut":"of', '42', '']) expect(prettyJson(text)).toBe(text);
  });
});

describe('ProviderResponses', () => {
  const send = answer(Kind.SEND, '{"status":"success"}', { httpStatus: 201 });
  const result = answer(Kind.DELIVERY, '{"status":"failed"}', { via: 'broadcast log' });

  test('opens on the delivery result and switches to the answer to the send', () => {
    const { getByText, getByLabelText, queryByText } = show({ withResult: true, groups: [{ id: '1', label: '628', responses: [send, result] }] });
    expect(getByText(/"failed"/)).toBeTruthy();
    expect(getByText(/^From Qontak's broadcast log · /)).toBeTruthy();
    expect(queryByText('Recipient')).toBeNull();
    fireEvent.click(getByLabelText('Send response'));
    expect(getByText(/"success"/)).toBeTruthy();
    expect(getByText(/^From Qontak · HTTP 201 · /)).toBeTruthy();
  });

  test('opens on the answer to the send while there is no result', () => {
    const { getByText, getByLabelText } = show({ withResult: true, groups: [{ id: '1', label: '628', responses: [send] }] });
    expect(getByText(/"success"/)).toBeTruthy();
    fireEvent.click(getByLabelText('Delivery result'));
    expect(getByText('No response saved.')).toBeTruthy();
  });

  test('a channel with no delivery result has no switch', () => {
    const { queryByText, getByText } = show({ groups: [{ id: '1', label: 'chat', responses: [send] }] });
    expect(queryByText('Delivery result')).toBeNull();
    expect(getByText(/"success"/)).toBeTruthy();
  });

  test('says so when nothing was saved, or the answer was empty', () => {
    expect(show({ groups: [] }).getByText('No response saved.')).toBeTruthy();
    const empty = answer(Kind.SEND, '', { source: 'SendGrid', httpStatus: 202 });
    expect(show({ groups: [{ id: '1', label: 'a', responses: [empty] }] }).getByText('The provider answered with no text.')).toBeTruthy();
  });

  test('several recipients are picked from a list', () => {
    const { getByRole } = show({ groups: [{ id: '1', label: '628', responses: [send] }, { id: '2', label: '629', responses: [] }] });
    expect((getByRole('combobox') as HTMLInputElement).value).toBe('628');
  });

  test('an SMTP reply is named by its own kind of code', () => {
    expect(responseNote(answer(Kind.SEND, 'ok', { source: 'SMTP', httpStatus: 250 }))).toStartWith('From SMTP · SMTP 250 · ');
    expect(responseNote(answer(Kind.DELIVERY, '{}', { source: 'Webhook', via: 'webhook' }))).toStartWith('From a webhook · ');
  });
});
