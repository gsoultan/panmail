import React from 'react';
import { Badge, Drawer, Group, Stack, Table, Text, Tooltip } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { ProviderResponses } from '../../../lib/ProviderResponses';
import { telegramService } from '../services/telegram';
import { FAILURES, MEDIA_TYPES, OUTCOMES, formatTime } from '../labels';
import { MessagePreview } from './MessagePreview';

export const MessageDrawer: React.FC<{ messageId: string | null; onClose: () => void }> = ({ messageId, onClose }) => {
  const { data, isLoading, error } = useQuery({
    queryKey: ['telegram-message', messageId],
    queryFn: () => telegramService.getMessage(messageId!),
    enabled: !!messageId,
  });
  const m = data?.message;
  const type = MEDIA_TYPES.find((t) => t.value === m?.content?.type)?.name ?? 'text';

  return (
    <Drawer opened={!!messageId} onClose={onClose} position="right" size="xl" title="Telegram send">
      {isLoading && <Text c="dimmed">Loading…</Text>}
      {error && <Text c="red">{(error as Error).message}</Text>}
      {m && (
        <Stack>
          <Group gap="xl">
            <Stack gap={0}><Text size="xs" c="dimmed">Created</Text><Text size="sm">{formatTime(m.createdAt)}</Text></Stack>
            {m.name && <Stack gap={0}><Text size="xs" c="dimmed">Name</Text><Text size="sm">{m.name}</Text></Stack>}
            <Stack gap={0}><Text size="xs" c="dimmed">Chats</Text><Text size="sm">{m.recipients.toLocaleString()}</Text></Stack>
            {m.idempotencyKey && <Stack gap={0}><Text size="xs" c="dimmed">Idempotency key</Text><Text size="sm" ff="monospace">{m.idempotencyKey}</Text></Stack>}
          </Group>
          <MessagePreview type={type} text={m.content?.text ?? ''} file={m.fileName || m.content?.mediaUrl}
            rows={(m.content?.buttons ?? []).map((r) => r.buttons.map((b) => ({ text: b.text, url: b.url, callbackData: b.callbackData })))} />
          {Object.keys(m.metadata).length > 0 && (
            <Group gap={6}>
              {Object.entries(m.metadata).map(([k, v]) => <Badge key={k} variant="outline">{k}: {v}</Badge>)}
            </Group>
          )}
          <Text fw={700}>Deliveries</Text>
          <Table>
            <Table.Thead>
              <Table.Tr><Table.Th>Chat</Table.Th><Table.Th miw={110}>Outcome</Table.Th><Table.Th>Detail</Table.Th></Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {m.deliveries.map((d) => (
                <Table.Tr key={d.id}>
                  <Table.Td>
                    <Text size="xs" ff="monospace">{d.chatId}</Text>
                    {d.chatName && <Text size="xs" c="dimmed">{d.chatName}</Text>}
                  </Table.Td>
                  <Table.Td>
                    <Tooltip label={d.failure ? FAILURES[d.failure].hint : OUTCOMES[d.outcome].hint}>
                      <Badge color={OUTCOMES[d.outcome].color} variant="light">
                        {d.failure ? FAILURES[d.failure].label : OUTCOMES[d.outcome].label}
                      </Badge>
                    </Tooltip>
                  </Table.Td>
                  <Table.Td>
                    <Text size="xs">
                      {d.errorMessage ? `${d.errorMessage} ` : ''}
                      {d.attempts > 0 ? `${d.attempts} attempt(s). ` : ''}
                      {d.nextAttemptAt ? `Next try ${formatTime(d.nextAttemptAt)}.` : ''}
                      {d.sentAt ? `Sent ${formatTime(d.sentAt)}.` : ''}
                    </Text>
                    {d.telegramMessageId > 0n && <Text size="xs" c="dimmed" ff="monospace">message {d.telegramMessageId.toString()}</Text>}
                  </Table.Td>
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
          <ProviderResponses
            key={m.id}
            groupLabel="Chat"
            groups={m.deliveries.map((d) => ({ id: d.id, label: d.chatName ? `${d.chatId} (${d.chatName})` : d.chatId, responses: d.responses }))}
          />
        </Stack>
      )}
    </Drawer>
  );
};
