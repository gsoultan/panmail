import React from 'react';
import { Badge, Drawer, Group, Stack, Table, Text, Tooltip } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { whatsappService } from '../services/whatsapp';
import { ProviderIdCell } from '../../../lib/ProviderId';
import { ProviderResponses } from '../../../lib/ProviderResponses';
import { BULK_STATES, MODES, OUTCOMES, STATUSES, formatTime } from '../labels';

export const MessageDrawer: React.FC<{ messageId: string | null; onClose: () => void }> = ({ messageId, onClose }) => {
  const { data, isLoading, error } = useQuery({
    queryKey: ['whatsapp-message', messageId],
    queryFn: () => whatsappService.getMessage(messageId!),
    enabled: !!messageId,
  });
  const m = data?.message;

  return (
    <Drawer opened={!!messageId} onClose={onClose} position="right" size="xl" title="WhatsApp send">
      {isLoading && <Text c="dimmed">Loading…</Text>}
      {error && <Text c="red">{(error as Error).message}</Text>}
      {m && (
        <Stack>
          <Group gap="xl">
            <Stack gap={0}><Text size="xs" c="dimmed">Created</Text><Text size="sm">{formatTime(m.createdAt)}</Text></Stack>
            <Stack gap={0}><Text size="xs" c="dimmed">Template</Text><Text size="sm" ff="monospace">{m.templateName} ({m.language})</Text></Stack>
            {m.templateId && <Stack gap={0}><Text size="xs" c="dimmed">Template ID</Text><ProviderIdCell id={m.templateId} label="template ID" /></Stack>}
            <Stack gap={0}><Text size="xs" c="dimmed">How</Text><Text size="sm">{MODES[m.mode]}</Text></Stack>
            <Stack gap={0}><Text size="xs" c="dimmed">Recipients</Text><Text size="sm">{m.recipients.toLocaleString()}</Text></Stack>
            {m.sendAt && <Stack gap={0}><Text size="xs" c="dimmed">Send at</Text><Text size="sm">{formatTime(m.sendAt)}</Text></Stack>}
            {m.idempotencyKey && <Stack gap={0}><Text size="xs" c="dimmed">Idempotency key</Text><Text size="sm" ff="monospace">{m.idempotencyKey}</Text></Stack>}
          </Group>
          {m.bulkState ? (
            <Group gap="xs">
              <Badge variant="light" color={BULK_STATES[m.bulkState].color}>{BULK_STATES[m.bulkState].label}</Badge>
              {m.broadcastId && <Text size="xs" c="dimmed" ff="monospace">{m.broadcastId}</Text>}
              {m.bulkError && <Text size="sm" c="red">{m.bulkError}</Text>}
            </Group>
          ) : null}
          {Object.keys(m.metadata).length > 0 && (
            <Group gap={6}>
              {Object.entries(m.metadata).map(([k, v]) => <Badge key={k} variant="outline">{k}: {v}</Badge>)}
            </Group>
          )}
          <Text fw={700}>Deliveries</Text>
          <Table>
            <Table.Thead>
              <Table.Tr><Table.Th>To</Table.Th><Table.Th miw={110}>Outcome</Table.Th><Table.Th miw={130}>WhatsApp status</Table.Th><Table.Th>Detail</Table.Th></Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {m.deliveries.map((d) => (
                <Table.Tr key={d.id}>
                  <Table.Td>
                    <Text size="xs" ff="monospace">{d.toNumber}</Text>
                    {d.toName && <Text size="xs" c="dimmed">{d.toName}</Text>}
                  </Table.Td>
                  <Table.Td>
                    <Tooltip label={OUTCOMES[d.outcome].hint}>
                      <Badge color={OUTCOMES[d.outcome].color} variant="light">{OUTCOMES[d.outcome].label}</Badge>
                    </Tooltip>
                  </Table.Td>
                  <Table.Td>
                    {d.status ? <Badge color={STATUSES[d.status].color} variant="dot">{STATUSES[d.status].label}</Badge> : null}
                    {d.statusAt && <Text size="xs" c="dimmed">{formatTime(d.statusAt)}</Text>}
                  </Table.Td>
                  <Table.Td>
                    <Text size="xs">
                      {d.errorMessage ? `${d.errorMessage} ` : ''}
                      {d.httpStatus ? `HTTP ${d.httpStatus}. ` : ''}
                      {d.attempts > 0 ? `${d.attempts} attempt(s). ` : ''}
                      {d.nextAttemptAt ? `Next try ${formatTime(d.nextAttemptAt)}.` : ''}
                    </Text>
                    {d.whatsappMessageId && <Text size="xs" c="dimmed" ff="monospace">{d.whatsappMessageId}</Text>}
                  </Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
          <ProviderResponses
            key={m.id}
            withResult
            groupLabel="Number"
            groups={m.deliveries.map((d) => ({
              id: d.id,
              label: d.toName ? `${d.toNumber} (${d.toName})` : d.toNumber,
              // A broadcast to a contact list is one call for all its numbers.
              responses: [...d.responses, ...m.responses],
            }))}
          />
        </Stack>
      )}
    </Drawer>
  );
};
