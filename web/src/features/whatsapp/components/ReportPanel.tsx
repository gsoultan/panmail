import React, { useMemo, useState } from 'react';
import {
  ActionIcon, Badge, Button, Card, Checkbox, Group, MultiSelect, Paper, SegmentedControl, SimpleGrid, Stack, Table, Text,
  TextInput, Title, Tooltip,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import { IconChevronLeft, IconChevronRight, IconRefresh, IconSearch } from '@tabler/icons-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { timestampFromDate } from '@bufbuild/protobuf/wkt';
import type { WhatsAppOutcome } from '../../../api/panmail/v1/whatsapp_pb';
import { whatsappService } from '../services/whatsapp';
import { BULK_STATES, MODES, OUTCOMES, OUTCOME_FILTERS, STATUSES, canRetry, formatTime, percent } from '../labels';
import { ProviderSelect } from './ProviderSelect';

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
  const [providerId, setProviderId] = useState<string | null>(null);
  const [outcomes, setOutcomes] = useState<string[]>([]);
  const [number, setNumber] = useState('');
  const [submitted, setSubmitted] = useState('');
  const [pageToken, setPageToken] = useState<string | undefined>();
  const [history, setHistory] = useState<string[]>([]);
  const [selected, setSelected] = useState<Set<string>>(new Set());

  const window = useMemo(() => {
    const to = new Date();
    const from = new Date(to.getTime() - RANGES[range] * 86_400_000);
    return { from: timestampFromDate(from), to: timestampFromDate(to) };
  }, [range]);
  const pid = providerId ?? '';

  const report = useQuery({
    queryKey: ['whatsapp-report', range, pid],
    queryFn: () => whatsappService.getReport({ ...window, providerId: pid }),
    refetchInterval: 30_000,
  });

  const deliveries = useQuery({
    queryKey: ['whatsapp-deliveries', range, pid, outcomes, submitted, pageToken],
    queryFn: () => whatsappService.listDeliveries({
      ...window,
      providerId: pid,
      outcomes: outcomes.map((o) => Number(o) as WhatsAppOutcome),
      number: submitted,
      pageSize: 50,
      pageToken,
    }),
  });

  const sends = useQuery({
    queryKey: ['whatsapp-messages', pid],
    queryFn: () => whatsappService.listMessages(pid),
    refetchInterval: 30_000,
  });

  const retry = useMutation({
    mutationFn: (ids: string[]) => whatsappService.retry(ids),
    onSuccess: (r) => {
      notifications.show({ title: 'Queued again', message: `${r.requeued} message(s) queued.`, color: 'green' });
      setSelected(new Set());
      qc.invalidateQueries({ queryKey: ['whatsapp-deliveries'] });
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
          <ProviderSelect value={providerId} onChange={(v) => { setProviderId(v); resetPaging(); }} allowAll />
          <SegmentedControl value={range} onChange={(v) => { setRange(v); resetPaging(); }}
            data={[{ value: '24h', label: '24 hours' }, { value: '7d', label: '7 days' }, { value: '30d', label: '30 days' }]} />
        </Group>
        <Text size="xs" c="dimmed">Counts refresh every 30 seconds. {r ? `${(r.queued + r.retrying).toLocaleString()} waiting to send.` : ''}</Text>
      </Group>

      <SimpleGrid cols={{ base: 2, md: 5 }}>
        <Stat label="Messages" value={r?.total ?? 0n} />
        <Stat label="Accepted by provider" value={r?.accepted ?? 0n} of={r?.total} color="green" />
        <Stat label="Delivered" value={(r?.delivered ?? 0n) + (r?.read ?? 0n)} of={r?.total} color="teal" />
        <Stat label="Read" value={r?.read ?? 0n} of={r?.total} color="green" />
        <Stat label="Failed" value={(r?.failed ?? 0n) + (r?.whatsappFailed ?? 0n)} of={r?.total} color="red" />
      </SimpleGrid>

      <Card withBorder radius="md">
        <Text fw={700} mb="sm">Recent sends</Text>
        <Table highlightOnHover>
          <Table.Thead>
            <Table.Tr><Table.Th>When</Table.Th><Table.Th>Name</Table.Th><Table.Th>Template</Table.Th><Table.Th>How</Table.Th><Table.Th>Recipients</Table.Th><Table.Th>State</Table.Th></Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {(sends.data?.messages ?? []).length === 0 && (
              <Table.Tr><Table.Td colSpan={6}><Text c="dimmed" ta="center" py="md">
                {sends.isLoading ? 'Loading…' : 'Nothing sent yet.'}
              </Text></Table.Td></Table.Tr>
            )}
            {(sends.data?.messages ?? []).slice(0, 10).map((m) => (
              <Table.Tr key={m.id} style={{ cursor: 'pointer' }} onClick={() => onOpenMessage(m.id)}>
                <Table.Td><Text size="xs">{formatTime(m.createdAt)}</Text></Table.Td>
                <Table.Td><Text size="sm">{m.name || '—'}</Text></Table.Td>
                <Table.Td><Text size="xs" ff="monospace">{m.templateName}</Text></Table.Td>
                <Table.Td><Text size="xs">{MODES[m.mode]}</Text></Table.Td>
                <Table.Td><Text size="sm">{m.recipients.toLocaleString()}</Text></Table.Td>
                <Table.Td>
                  {m.bulkState ? (
                    <Tooltip label={m.bulkError} disabled={!m.bulkError}>
                      <Badge variant="light" color={BULK_STATES[m.bulkState].color}>{BULK_STATES[m.bulkState].label}</Badge>
                    </Tooltip>
                  ) : null}
                </Table.Td>
              </Table.Tr>
            ))}
          </Table.Tbody>
        </Table>
      </Card>

      <Group justify="space-between" align="flex-end">
        <Group align="flex-end">
          <TextInput label="Search" placeholder="Phone number" w={240}
            leftSection={<IconSearch size={14} />} value={number}
            onChange={(e) => setNumber(e.currentTarget.value)}
            onKeyDown={(e) => { if (e.key === 'Enter') { setSubmitted(number.trim()); resetPaging(); } }} />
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
            <Table.Th>To</Table.Th>
            <Table.Th>Outcome</Table.Th>
            <Table.Th>WhatsApp status</Table.Th>
            <Table.Th>Reason</Table.Th>
            <Table.Th>Tries</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {rows.length === 0 && (
            <Table.Tr><Table.Td colSpan={7}><Text c="dimmed" ta="center" py="md">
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
