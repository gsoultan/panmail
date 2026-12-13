import React, { useMemo, useState } from 'react';
import {
  ActionIcon, Badge, Button, Card, Checkbox, Group, MultiSelect, Paper, SegmentedControl, SimpleGrid, Stack, Table, Text,
  TextInput, Title, Tooltip,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import { IconChevronLeft, IconChevronRight, IconRefresh, IconSearch } from '@tabler/icons-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { timestampFromDate } from '@bufbuild/protobuf/wkt';
import type { TelegramOutcome } from '../../../api/panmail/v1/telegram_pb';
import { telegramService } from '../services/telegram';
import { FAILURES, MEDIA_TYPES, OUTCOMES, OUTCOME_FILTERS, canRetry, formatTime, percent } from '../labels';
import { BotSelect } from './BotSelect';

const RANGES: Record<string, number> = { '24h': 1, '7d': 7, '30d': 30 };

const Stat: React.FC<{ label: string; value: bigint; of?: bigint; color?: string }> = ({ label, value, of, color }) => (
  <Paper withBorder p="md" radius="md">
    <Text size="xs" c="dimmed" tt="uppercase" fw={700}>{label}</Text>
    <Group align="baseline" gap="xs">
      <Title order={3} c={color}>{value.toLocaleString()}</Title>
      {of !== undefined && <Text size="sm" c="dimmed">{percent(value, of)}</Text>}
    </Group>
  </Paper>
);

export const ReportPanel: React.FC<{ onOpenMessage: (id: string) => void }> = ({ onOpenMessage }) => {
  const qc = useQueryClient();
  const [range, setRange] = useState('7d');
  const [botId, setBotId] = useState<string | null>(null);
  const [outcomes, setOutcomes] = useState<string[]>([]);
  const [chat, setChat] = useState('');
  const [submitted, setSubmitted] = useState('');
  const [pageToken, setPageToken] = useState<string | undefined>();
  const [history, setHistory] = useState<string[]>([]);
  const [selected, setSelected] = useState<Set<string>>(new Set());

  const window = useMemo(() => {
    const to = new Date();
    const from = new Date(to.getTime() - RANGES[range] * 86_400_000);
    return { from: timestampFromDate(from), to: timestampFromDate(to) };
  }, [range]);
  const bid = botId ?? '';

  const report = useQuery({
    queryKey: ['telegram-report', range, bid],
    queryFn: () => telegramService.getReport({ ...window, botId: bid }),
    refetchInterval: 30_000,
  });
  const deliveries = useQuery({
    queryKey: ['telegram-deliveries', range, bid, outcomes, submitted, pageToken],
    queryFn: () => telegramService.listDeliveries({
      ...window, botId: bid, outcomes: outcomes.map((o) => Number(o) as TelegramOutcome),
      chatId: submitted, pageSize: 50, pageToken,
    }),
  });
  const sends = useQuery({
    queryKey: ['telegram-messages', bid],
    queryFn: () => telegramService.listMessages(bid),
    refetchInterval: 30_000,
  });

  const retry = useMutation({
    mutationFn: (ids: string[]) => telegramService.retry(ids),
    onSuccess: (r) => {
      notifications.show({ title: 'Queued again', message: `${r.requeued} message(s) queued.`, color: 'green' });
      setSelected(new Set());
      qc.invalidateQueries({ queryKey: ['telegram-deliveries'] });
    },
    onError: (e: Error) => notifications.show({ title: 'Could not retry', message: e.message, color: 'red' }),
  });

  const r = report.data?.report;
  const rows = deliveries.data?.deliveries ?? [];
  const resetPaging = () => { setPageToken(undefined); setHistory([]); };
  const toggle = (id: string) => {
    const next = new Set(selected);
    if (next.has(id)) next.delete(id); else next.add(id);
    setSelected(next);
  };

  return (
    <Stack gap="lg">
      <Group justify="space-between" align="flex-end">
        <Group align="flex-end">
          <BotSelect value={botId} onChange={(v) => { setBotId(v); resetPaging(); }} allowAll />
          <SegmentedControl value={range} onChange={(v) => { setRange(v); resetPaging(); }}
            data={[{ value: '24h', label: '24 hours' }, { value: '7d', label: '7 days' }, { value: '30d', label: '30 days' }]} />
        </Group>
        <Text size="xs" c="dimmed">Counts refresh every 30 seconds. {r ? `${(r.queued + r.retrying).toLocaleString()} waiting to send.` : ''}</Text>
      </Group>

      <SimpleGrid cols={{ base: 2, md: 5 }}>
        <Stat label="Messages" value={r?.total ?? 0n} />
        <Stat label="Sent" value={r?.sent ?? 0n} of={r?.total} color="green" />
        <Stat label="Failed" value={r?.failed ?? 0n} of={r?.total} color="red" />
        <Stat label="Blocked the bot" value={r?.blocked ?? 0n} of={r?.total} color="orange" />
        <Stat label="Received" value={r?.received ?? 0n} color="cyan" />
      </SimpleGrid>

      <Card withBorder radius="md">
        <Text fw={700} mb="sm">Recent sends</Text>
        <Table highlightOnHover>
          <Table.Thead>
            <Table.Tr><Table.Th>When</Table.Th><Table.Th>Name</Table.Th><Table.Th>Kind</Table.Th><Table.Th>Message</Table.Th><Table.Th>Chats</Table.Th></Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {(sends.data?.messages ?? []).length === 0 && (
              <Table.Tr><Table.Td colSpan={5}><Text c="dimmed" ta="center" py="md">
                {sends.isLoading ? 'Loading…' : 'Nothing sent yet.'}
              </Text></Table.Td></Table.Tr>
            )}
            {(sends.data?.messages ?? []).slice(0, 10).map((m) => (
              <Table.Tr key={m.id} style={{ cursor: 'pointer' }} onClick={() => onOpenMessage(m.id)}>
                <Table.Td><Text size="xs">{formatTime(m.createdAt)}</Text></Table.Td>
                <Table.Td><Text size="sm">{m.name || '—'}</Text></Table.Td>
                <Table.Td><Text size="xs">{MEDIA_TYPES.find((t) => t.value === m.content?.type)?.label ?? ''}</Text></Table.Td>
                <Table.Td maw={320}><Text size="xs" truncate>{m.content?.text || m.fileName}</Text></Table.Td>
                <Table.Td><Text size="sm">{m.recipients.toLocaleString()}</Text></Table.Td>
              </Table.Tr>
            ))}
          </Table.Tbody>
        </Table>
      </Card>

      <Group justify="space-between" align="flex-end">
        <Group align="flex-end">
          <TextInput label="Search" placeholder="Chat id or @username" w={240}
            leftSection={<IconSearch size={14} />} value={chat}
            onChange={(e) => setChat(e.currentTarget.value)}
            onKeyDown={(e) => { if (e.key === 'Enter') { setSubmitted(chat.trim()); resetPaging(); } }} />
          <MultiSelect label="Outcome" placeholder="Any" clearable w={280}
            data={OUTCOME_FILTERS.map((o) => ({ value: String(o), label: OUTCOMES[o].label }))}
            value={outcomes} onChange={(v) => { setOutcomes(v); resetPaging(); }} />
        </Group>
        <Button variant="default" leftSection={<IconRefresh size={16} />} disabled={selected.size === 0}
          loading={retry.isPending} onClick={() => retry.mutate([...selected])}>
          Retry {selected.size > 0 ? selected.size : ''}
        </Button>
      </Group>

      <Table striped highlightOnHover>
        <Table.Thead>
          <Table.Tr>
            <Table.Th w={32} />
            <Table.Th>When</Table.Th>
            <Table.Th>Chat</Table.Th>
            <Table.Th>Outcome</Table.Th>
            <Table.Th>Reason</Table.Th>
            <Table.Th>Tries</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {rows.length === 0 && (
            <Table.Tr><Table.Td colSpan={6}><Text c="dimmed" ta="center" py="md">
              {deliveries.isLoading ? 'Loading…' : 'No messages match.'}
            </Text></Table.Td></Table.Tr>
          )}
          {rows.map((d) => (
            <Table.Tr key={d.id} style={{ cursor: 'pointer' }} onClick={() => onOpenMessage(d.messageId)}>
              <Table.Td onClick={(e) => e.stopPropagation()}>
                {canRetry(d) && <Checkbox size="xs" aria-label="Select for retry" checked={selected.has(d.id)} onChange={() => toggle(d.id)} />}
              </Table.Td>
              <Table.Td><Text size="xs">{formatTime(d.createdAt)}</Text></Table.Td>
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
              <Table.Td><Text size="xs" lineClamp={1}>{d.errorMessage}</Text></Table.Td>
              <Table.Td><Text size="xs">{d.attempts}</Text></Table.Td>
            </Table.Tr>
          ))}
        </Table.Tbody>
      </Table>
      <Group justify="flex-end" gap="xs">
        <ActionIcon variant="default" aria-label="Previous page" disabled={history.length === 0}
          onClick={() => { const h = [...history]; const prev = h.pop(); setHistory(h); setPageToken(prev || undefined); }}>
          <IconChevronLeft size={16} />
        </ActionIcon>
        <ActionIcon variant="default" aria-label="Next page" disabled={!deliveries.data?.nextPageToken}
          onClick={() => { setHistory([...history, pageToken ?? '']); setPageToken(deliveries.data?.nextPageToken); }}>
          <IconChevronRight size={16} />
        </ActionIcon>
      </Group>
    </Stack>
  );
};
