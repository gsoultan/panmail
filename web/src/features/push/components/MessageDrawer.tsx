import React from 'react';
import { Badge, Code, Drawer, Group, Stack, Table, Text } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { ProviderResponses } from '../../../lib/ProviderResponses';
import { pushService } from '../services/push';
import { OUTCOMES, PLATFORMS, TARGET_KINDS, formatTime } from '../labels';

export const MessageDrawer: React.FC<{ messageId: string | null; onClose: () => void }> = ({ messageId, onClose }) => {
  const { data, isLoading, error } = useQuery({
    queryKey: ['push-message', messageId],
    queryFn: () => pushService.getMessage(messageId!),
    enabled: !!messageId,
  });
  const m = data?.message;
  let payload = m?.payloadJson ?? '';
  try { payload = JSON.stringify(JSON.parse(payload), null, 2); } catch { /* shown as stored */ }

  return (
    <Drawer opened={!!messageId} onClose={onClose} position="right" size="xl" title="Push message">
      {isLoading && <Text c="dimmed">Loading…</Text>}
      {error && <Text c="red">{(error as Error).message}</Text>}
      {m && (
        <Stack>
          <Group gap="xl">
            <Stack gap={0}><Text size="xs" c="dimmed">Sent</Text><Text size="sm">{formatTime(m.createdAt)}</Text></Stack>
            <Stack gap={0}><Text size="xs" c="dimmed">To</Text><Text size="sm">{TARGET_KINDS[m.targetKind]}</Text></Stack>
            {m.recipientId && <Stack gap={0}><Text size="xs" c="dimmed">Recipient</Text><Text size="sm">{m.recipientId}</Text></Stack>}
            <Stack gap={0}><Text size="xs" c="dimmed">Idempotency key</Text><Text size="sm" ff="monospace">{m.idempotencyKey}</Text></Stack>
          </Group>
          {Object.keys(m.metadata).length > 0 && (
            <Group gap={6}>
              {Object.entries(m.metadata).map(([k, v]) => <Badge key={k} variant="outline">{k}: {v}</Badge>)}
            </Group>
          )}
          <Text fw={700}>Deliveries</Text>
          <Table>
            <Table.Thead>
              <Table.Tr><Table.Th>Target</Table.Th><Table.Th>Platform</Table.Th><Table.Th miw={110}>Outcome</Table.Th><Table.Th>Detail</Table.Th></Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {m.deliveries.map((d) => (
                <Table.Tr key={d.id}>
                  <Table.Td><Text size="xs" ff="monospace">{d.targetDisplay}</Text></Table.Td>
                  <Table.Td><Text size="xs">{PLATFORMS[d.platform]}</Text></Table.Td>
                  <Table.Td><Badge color={OUTCOMES[d.outcome].color} variant="light">{OUTCOMES[d.outcome].label}</Badge></Table.Td>
                  <Table.Td>
                    <Text size="xs">
                      {d.skippedKnownInvalid ? 'Known dead token, FCM not called. ' : ''}
                      {d.errorCode ? `${d.errorCode}: ${d.errorMessage} ` : ''}
                      {d.httpStatus ? `HTTP ${d.httpStatus}. ` : ''}
                      {d.attempts > 0 ? `${d.attempts} attempt(s). ` : ''}
                      {d.nextAttemptAt ? `Next try ${formatTime(d.nextAttemptAt)}.` : ''}
                    </Text>
                    {d.fcmMessageId && <Text size="xs" c="dimmed" ff="monospace">{d.fcmMessageId}</Text>}
                  </Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
          <Text fw={700}>Payload sent to FCM</Text>
          <Code block>{payload}</Code>
          <ProviderResponses
            key={m.id}
            groupLabel="Target"
            groups={m.deliveries.map((d) => ({ id: d.id, label: d.targetDisplay, responses: d.responses }))}
          />
        </Stack>
      )}
    </Drawer>
  );
};
