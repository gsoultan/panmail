import React from 'react';
import { Anchor, Badge, Box, Card, Group, Paper, SimpleGrid, Stack, Table, Text, ThemeIcon } from '@mantine/core';
import { Link } from '@tanstack/react-router';
import { IconArrowRight, IconPlus } from '@tabler/icons-react';
import { channelByKey } from '../../channels/channels';
import type { ChannelTotals, FailureReason } from './summary';

/** One channel at a glance, linking to its console. */
export const ChannelCard: React.FC<{ totals: ChannelTotals }> = ({ totals }) => {
  const channel = channelByKey(totals.key);
  const Icon = channel.icon;
  return (
    <Card withBorder radius="md" padding="lg">
      <Stack gap="md" h="100%">
        <Group gap="sm" wrap="nowrap">
          <ThemeIcon variant="light" color={channel.color} radius="md" size={36}>
            <Icon size={20} stroke={1.6} />
          </ThemeIcon>
          <Text fw={700} size="lg" style={{ flex: 1 }}>{channel.label}</Text>
          {totals.sent === 0 && <Badge variant="light" color="gray">Idle</Badge>}
        </Group>
        <SimpleGrid cols={2} spacing="sm" verticalSpacing="sm">
          {totals.details.map(d => (
            <Box key={d.label}>
              <Text size="xs" c="dimmed" fw={600}>{d.label}</Text>
              <Text fw={700} size="lg">{d.value}</Text>
            </Box>
          ))}
        </SimpleGrid>
        <Anchor component={Link} to={channel.to} size="sm" fw={600} mt="auto">
          <Group gap={4}>Open {channel.label} <IconArrowRight size={14} /></Group>
        </Anchor>
      </Stack>
    </Card>
  );
};

/** Where the next channel goes once Panmail supports it. */
export const MoreChannelsCard: React.FC = () => (
  <Paper radius="md" p="lg" style={{ border: '2px dashed var(--mantine-color-default-border)', background: 'transparent' }}>
    <Stack gap={6} justify="center" h="100%">
      <Group gap="xs">
        <ThemeIcon variant="light" color="gray" radius="md" size={30}><IconPlus size={16} /></ThemeIcon>
        <Text fw={700}>More channels</Text>
      </Group>
      <Text size="sm" c="dimmed">
        Each new channel gets a card here and a line in every chart as soon as Panmail supports it.
      </Text>
    </Stack>
  </Paper>
);

/** Why messages did not go, across channels. */
export const FailureReasons: React.FC<{ reasons: FailureReason[]; showChannel: boolean }> = ({ reasons, showChannel }) => {
  if (reasons.length === 0) {
    return <Text c="dimmed" size="sm">Nothing failed in this period.</Text>;
  }
  return (
    <Table.ScrollContainer minWidth={420}>
      <Table verticalSpacing="xs" highlightOnHover>
        <Table.Thead>
          <Table.Tr>
            {showChannel && <Table.Th>Channel</Table.Th>}
            <Table.Th>Reason</Table.Th>
            <Table.Th>Who acts</Table.Th>
            <Table.Th ta="right">Count</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {reasons.slice(0, 8).map(r => {
            const channel = channelByKey(r.channel);
            return (
              <Table.Tr key={`${r.channel}:${r.reason}`}>
                {showChannel && (
                  <Table.Td><Badge variant="light" color={channel.color}>{channel.label}</Badge></Table.Td>
                )}
                <Table.Td><Text size="sm" ff={r.channel === 'push' ? 'monospace' : undefined}>{r.reason}</Text></Table.Td>
                <Table.Td><Text size="sm" c="dimmed">{r.blame}</Text></Table.Td>
                <Table.Td ta="right"><Text size="sm" fw={700}>{r.count.toLocaleString()}</Text></Table.Td>
              </Table.Tr>
            );
          })}
        </Table.Tbody>
      </Table>
    </Table.ScrollContainer>
  );
};
