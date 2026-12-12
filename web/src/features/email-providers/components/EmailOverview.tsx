import React from 'react';
import { Anchor, Card, Group, Paper, SimpleGrid, Stack, Text, Title } from '@mantine/core';
import { Link } from '@tanstack/react-router';
import { useQuery } from '@tanstack/react-query';
import { analyticsService } from '../../analytics/services/analytics';
import { emailTotals, failureReasons } from '../../analytics/channels/summary';
import { FailureReasons } from '../../analytics/channels/ChannelPanels';

const DAY_MS = 24 * 3_600_000;

/** The email channel's last 24 hours, in the same words every channel uses. */
export const EmailOverview: React.FC = () => {
  const { data } = useQuery({
    queryKey: ['email-overview'],
    queryFn: () => {
      const end = new Date();
      return analyticsService.getMetrics(new Date(end.getTime() - DAY_MS), end);
    },
    refetchInterval: 30_000,
  });
  const metrics = data?.metrics ?? {};
  const totals = emailTotals(metrics);
  const reasons = failureReasons(metrics, undefined);

  return (
    <Stack gap="md">
      <Group justify="space-between">
        <Text size="sm" c="dimmed">Last 24 hours. Counts refresh every 30 seconds.</Text>
        <Anchor component={Link} to="/analytics" size="sm" fw={600}>Open analytics</Anchor>
      </Group>
      <SimpleGrid cols={{ base: 2, md: 4 }} spacing="md">
        {totals.details.map(d => (
          <Card key={d.label} withBorder radius="md" padding="md">
            <Text size="xs" c="dimmed" fw={700} tt="uppercase">{d.label}</Text>
            <Text fw={800} size="xl" mt={4}>{d.value}</Text>
          </Card>
        ))}
      </SimpleGrid>
      <Paper withBorder radius="md" p="xl">
        <Title order={4} fw={700} mb="md">Why emails did not go</Title>
        <FailureReasons reasons={reasons} showChannel={false} />
      </Paper>
    </Stack>
  );
};
