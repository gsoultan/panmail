import React, { useState } from 'react';
import { ActionIcon, Group, Stack, Table, Text, Tooltip } from '@mantine/core';
import { notifications } from '@mantine/notifications';
import { IconChevronLeft, IconChevronRight, IconTrash } from '@tabler/icons-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { pushService } from '../services/push';
import { formatTime } from '../labels';

export const InvalidTokensPanel: React.FC = () => {
  const qc = useQueryClient();
  const [pageToken, setPageToken] = useState<string | undefined>();
  const [history, setHistory] = useState<string[]>([]);
  const { data, isLoading } = useQuery({
    queryKey: ['push-invalid-tokens', pageToken],
    queryFn: () => pushService.listInvalidTokens(50, pageToken),
  });
  const clear = useMutation({
    mutationFn: (hash: string) => pushService.clearInvalidToken(hash),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['push-invalid-tokens'] }),
    onError: (e: Error) => notifications.show({ title: 'Could not clear', message: e.message, color: 'red' }),
  });
  const tokens = data?.tokens ?? [];

  return (
    <Stack>
      <Text c="dimmed" size="sm">
        Tokens FCM reported as dead. Pushes to them are answered at once without calling FCM, for 30 days after
        they were last reported. Only a hash of each token is kept.
      </Text>
      <Table striped>
        <Table.Thead>
          <Table.Tr><Table.Th>Token hash</Table.Th><Table.Th>Reason</Table.Th><Table.Th>First seen</Table.Th><Table.Th>Expires</Table.Th><Table.Th /></Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {!isLoading && tokens.length === 0 && (
            <Table.Tr><Table.Td colSpan={5}><Text c="dimmed" ta="center" py="md">No invalid tokens.</Text></Table.Td></Table.Tr>
          )}
          {tokens.map((t) => (
            <Table.Tr key={t.tokenHash}>
              <Table.Td><Text size="xs" ff="monospace">{t.tokenHash}</Text></Table.Td>
              <Table.Td><Text size="xs">{t.reason}</Text></Table.Td>
              <Table.Td><Text size="xs">{formatTime(t.firstSeen)}</Text></Table.Td>
              <Table.Td><Text size="xs">{formatTime(t.expiresAt)}</Text></Table.Td>
              <Table.Td>
                <Tooltip label="Forget it, so the next push is sent">
                  <ActionIcon variant="subtle" color="red" aria-label="Clear" onClick={() => clear.mutate(t.tokenHash)}>
                    <IconTrash size={16} />
                  </ActionIcon>
                </Tooltip>
              </Table.Td>
            </Table.Tr>
          ))}
        </Table.Tbody>
      </Table>
      <Group justify="flex-end" gap="xs">
        <ActionIcon variant="default" aria-label="Previous page" disabled={history.length === 0}
          onClick={() => { const h = [...history]; const prev = h.pop(); setHistory(h); setPageToken(prev || undefined); }}>
          <IconChevronLeft size={16} />
        </ActionIcon>
        <ActionIcon variant="default" aria-label="Next page" disabled={!data?.nextPageToken}
          onClick={() => { setHistory([...history, pageToken ?? '']); setPageToken(data?.nextPageToken); }}>
          <IconChevronRight size={16} />
        </ActionIcon>
      </Group>
    </Stack>
  );
};
