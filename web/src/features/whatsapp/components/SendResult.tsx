import React from 'react';
import { Alert, Badge, Button, Group, Stack, Text } from '@mantine/core';
import { useQuery, type Query } from '@tanstack/react-query';
import { ProviderResponseKind } from '../../../api/panmail/v1/common_pb';
import { WhatsAppBulkState, WhatsAppOutcome, WhatsAppStatus, type GetWhatsAppMessageResponse, type WhatsAppMessage } from '../../../api/panmail/v1/whatsapp_pb';
import { ProviderResponses } from '../../../lib/ProviderResponses';
import { whatsappService } from '../services/whatsapp';
import { BULK_STATES, MODES, OUTCOMES, STATUSES, responseGroups } from '../labels';

const FINAL = [WhatsAppStatus.DELIVERED, WhatsAppStatus.READ, WhatsAppStatus.FAILED];

/**
 * Whether nothing more is expected about a send. An answer is saved a moment
 * after the outcome it explains, so an outcome without one is not the end.
 */
function settled(m: WhatsAppMessage): boolean {
  if (m.bulkState === WhatsAppBulkState.FAILED) return m.responses.length > 0;
  return m.deliveries.length > 0 && m.deliveries.every((d) =>
    d.outcome === WhatsAppOutcome.FAILED
      ? d.responses.length > 0
      : FINAL.includes(d.status) && d.responses.some((r) => r.kind === ProviderResponseKind.DELIVERY));
}

/**
 * How long until the send is read again: every 2 seconds for the first minute,
 * which is when the provider answers, then every 5 for four more, for what
 * WhatsApp reports next. A phone that is off can take days, so it ends there.
 */
function nextRead(query: Query<GetWhatsAppMessageResponse>): number | false {
  const { data, dataUpdateCount, errorUpdateCount } = query.state;
  if (data?.message && settled(data.message)) return false;
  const reads = dataUpdateCount + errorUpdateCount;
  if (reads < 30) return 2_000;
  return reads < 78 ? 5_000 : false;
}

interface SendResultProps {
  /** The send as it was queued. */
  sent: WhatsAppMessage;
  duplicate: boolean;
  onOpen: (id: string) => void;
  onClose: () => void;
}

/** What became of a send just made, and what the provider's API answered. */
export const SendResult: React.FC<SendResultProps> = ({ sent, duplicate, onOpen, onClose }) => {
  const { data, error } = useQuery({
    queryKey: ['whatsapp-message', sent.id],
    queryFn: () => whatsappService.getMessage(sent.id),
    refetchInterval: nextRead,
  });
  const m = data?.message ?? sent;
  // A test goes to one number, so its outcome is the send's.
  const only = m.recipients === 1 ? m.deliveries[0] : undefined;
  const outcome = only?.outcome ? OUTCOMES[only.outcome] : undefined;
  const label = outcome?.label ?? 'Queued';

  return (
    <Alert variant="outline" color={duplicate ? 'yellow' : outcome?.color ?? 'green'} withCloseButton onClose={onClose}
      title={duplicate ? 'Already sent' : label}>
      <Stack gap="md">
        <Group justify="space-between">
          <Group gap="xs">
            <Text size="sm">
              {MODES[m.mode]} send to {m.recipients.toLocaleString()} recipient(s)
              {m.bulkState ? ` · ${BULK_STATES[m.bulkState].label}` : ''}.
            </Text>
            {only?.status ? <Badge color={STATUSES[only.status].color} variant="dot">{STATUSES[only.status].label}</Badge> : null}
          </Group>
          <Button size="xs" variant="light" onClick={() => onOpen(m.id)}>Open</Button>
        </Group>
        {(only?.errorMessage || m.bulkError) && <Text size="sm" c="red">{only?.errorMessage || m.bulkError}</Text>}
        {error && !data
          ? <Text size="sm" c="red">{(error as Error).message}</Text>
          : <ProviderResponses withResult groupLabel="Number" groups={responseGroups(m)} pending={!settled(m)} />}
      </Stack>
    </Alert>
  );
};
