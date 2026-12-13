import React, { useState, useMemo, useEffect, useRef } from 'react';
import { Container, Grid, Paper, Text, Group, ThemeIcon, Title, Stack, rem, Box, Tabs, Tooltip, SimpleGrid, RingProgress, ActionIcon, Badge, Select, Modal, Button, SegmentedControl } from '@mantine/core';
import { DatePickerInput } from '@mantine/dates';
import { IconSend, IconMail, IconBan, IconAlertTriangle, IconPercentage, IconBellRinging, IconKeyOff, IconClick, IconEye, IconClock, IconActivity, IconCpu, IconServer, IconInfoCircle, IconCalendar, IconDatabase, IconChartBar, IconDownload, IconChevronDown, IconBrandWhatsapp, IconBrandTelegram, IconHandOff, IconMessages } from '@tabler/icons-react';
import { BarChart } from '@mantine/charts';
import { timestampFromDate } from '@bufbuild/protobuf/wkt';
import { pushService } from '../features/push/services/push';
import { whatsappService } from '../features/whatsapp/services/whatsapp';
import { telegramService } from '../features/telegram/services/telegram';
import { CHANNEL_FILTER_OPTIONS, type ChannelFilter } from '../features/channels/channels';
import { combine, emailTotals, failureReasons, percent, pushTotals, telegramTotals, whatsappTotals } from '../features/analytics/channels/summary';
import { ChannelCard, FailureReasons, MoreChannelsCard } from '../features/analytics/channels/ChannelPanels';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { analyticsService } from '../features/analytics/services/analytics';
import { EmailEventType } from '../api/panmail/v1/event_pb';
import { useAuthStore } from '../store/authStore';
import { accessFor } from '../lib/access';
import { useDashboardStream } from '../features/analytics/live/useDashboardStream';
import { TimeAreaChart } from '../features/analytics/live/TimeAreaChart';
import { fillBuckets, formatInstant, formatTick, type Granularity, type HostSample } from '../features/analytics/live/series';

interface StatCardProps {
  title: string;
  value: number | string;
  icon: React.FC<any>;
  color: string;
  description: string;
}

const StatCard = ({ title, value, icon: Icon, color, description }: StatCardProps) => (
  <Paper p="md" radius="md" withBorder>
    <Group justify="space-between" wrap="nowrap">
      <div>
        <Group gap={4} align="center">
          <Text size="xs" c="dimmed" fw={700} tt="uppercase">
            {title}
          </Text>
          <Tooltip label={description} multiline w={220} withArrow transitionProps={{ transition: 'pop', duration: 300 }}>
            <ActionIcon variant="subtle" color="gray" size="xs">
              <IconInfoCircle size={14} />
            </ActionIcon>
          </Tooltip>
        </Group>
        <Text size="xl" fw={800} mt={4}>
          {value}
        </Text>
      </div>
      <ThemeIcon color={color} variant="light" size={42} radius="md">
        <Icon size={22} stroke={1.5} />
      </ThemeIcon>
    </Group>
  </Paper>
);

interface HostChartProps {
  title: string;
  unit: string;
  data: HostSample[];
  name: 'cpu' | 'load' | 'heapMiB';
  color: string;
  yFloor: number;
  yCap?: number;
  digits: number;
}

/**
 * One measure, one axis. CPU percent, load and megabytes on a shared axis
 * meant whichever was largest flattened the other two; each gets its own
 * chart and its own scale, with the latest value beside the title.
 */
const HostChart = ({ title, unit, data, name, color, yFloor, yCap, digits }: HostChartProps) => {
  const latest = data.length > 0 ? data[data.length - 1][name] : 0;
  const series = useMemo(() => [{ name, color, label: title }], [name, color, title]);
  return (
    <Box>
      <Group justify="space-between" align="baseline" mb={4}>
        <Text size="sm" fw={600}>{title}</Text>
        <Text size="sm" fw={700} c="dimmed">{latest.toFixed(digits)}{unit}</Text>
      </Group>
      <TimeAreaChart
        h={160}
        data={data}
        series={series}
        yFloor={yFloor}
        yCap={yCap}
        unit={unit}
        valueFormatter={(v) => v.toFixed(digits)}
      />
    </Box>
  );
};

const timeRangeOptions = [
  { label: 'Last 30m', value: '30m', minutes: 30, granularity: 'minute' },
  { label: 'Last 1h', value: '1h', minutes: 60, granularity: 'minute' },
  { label: 'Last 3h', value: '3h', minutes: 180, granularity: 'minute' },
  { label: 'Last 6h', value: '6h', minutes: 360, granularity: 'minute' },
  { label: 'Last 24h', value: '24h', minutes: 1440, granularity: 'hour' },
  { label: 'Last 3d', value: '3d', minutes: 4320, granularity: 'hour' },
  { label: 'Last 7d', value: '7d', minutes: 10080, granularity: 'day' },
  { label: 'Last 14d', value: '14d', minutes: 20160, granularity: 'day' },
  { label: 'Last 1mo', value: '1mo', minutes: 43200, granularity: 'day' },
  { label: 'Last 3mo', value: '3mo', minutes: 129600, granularity: 'day' },
  { label: 'Last 6mo', value: '6mo', minutes: 259200, granularity: 'day' },
  { label: 'Last 1y', value: '1y', minutes: 525600, granularity: 'day' },
  { label: 'All Time', value: 'all', minutes: 0, granularity: 'day' },
  { label: 'Custom Range', value: 'custom', minutes: 0, granularity: 'day' },
];

export const DashboardPage: React.FC = () => {
  const [timeRange, setTimeRange] = useState('30m');
  const [activeTab, setActiveTab] = useState<string | null>('delivery');
  const [customRange, setCustomRange] = useState<[Date | null, Date | null]>([null, null]);
  const [customModalOpened, setCustomModalOpened] = useState(false);
  const [hostWindow, setHostWindow] = useState<'live' | 'day'>('live');
  const [channel, setChannel] = useState<ChannelFilter>('all');
  // Performance metrics describe the host and every tenant's send rate, so
  // the server answers them for a super admin only. Nobody else is asked for
  // them, and nobody else is shown the tab or the throughput card.
  const { user } = useAuthStore();
  const viewHostMetrics = accessFor(user?.role).viewHostMetrics;

  const selectedTenantID = useAuthStore((st) => st.selectedTenantID);
  const queryClient = useQueryClient();

  // One stream carries everything that changes: when the tenant's counts
  // move, and for a super admin the host's figures. It replaces three
  // queries that each polled every two seconds whether or not anything had
  // happened, and whether or not their tab was on screen.
  const streamState = useDashboardStream({
    enabled: true,
    includePerformance: viewHostMetrics,
    scope: `${selectedTenantID ?? ''}:${user?.role ?? ''}`,
  });
  const perfData = streamState.host;

  const granularity: Granularity = timeRange === 'custom'
    ? 'day'
    : ((timeRangeOptions.find(o => o.value === timeRange)?.granularity ?? 'day') as Granularity);

  // The window is worked out when a query runs, not when the range was
  // picked: "last 30 minutes" has to mean the last 30 minutes at every
  // refresh, not the 30 minutes before the picker was last touched.
  const windowNow = (): { start?: Date; end?: Date } => {
    if (timeRange === 'custom') {
      return { start: customRange[0] || undefined, end: customRange[1] || undefined };
    }
    const option = timeRangeOptions.find(o => o.value === timeRange);
    if (!option || option.value === 'all') return {};
    const end = new Date();
    return { start: new Date(end.getTime() - option.minutes * 60_000), end };
  };
  const rangeKey = [timeRange, customRange[0]?.getTime(), customRange[1]?.getTime()];

  // Without the stream (reconnecting, or a proxy that will not pass it) the
  // counts fall back to a slow poll rather than freezing.
  const fallbackPoll = streamState.connected ? false : 15_000;

  const { data: metricsData } = useQuery({
    queryKey: ['dashboard', 'metrics', ...rangeKey],
    queryFn: () => { const w = windowNow(); return analyticsService.getMetrics(w.start, w.end); },
    refetchInterval: fallbackPoll,
  });

  const { data: tsData } = useQuery({
    queryKey: ['dashboard', 'timeseries', granularity, ...rangeKey],
    queryFn: async () => {
      const w = windowNow();
      const res = await analyticsService.getTimeSeriesMetrics(w.start, w.end, granularity);
      return { res, start: w.start?.getTime(), end: (w.end ?? new Date()).getTime() };
    },
    refetchInterval: fallbackPoll,
  });

  // Refetch the counts when the stream says they moved: at once, then at
  // most every two seconds while activity continues, and once more after it
  // settles so the last writes are counted.
  const lastRefetch = useRef(0);
  const settleTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const seenVersion = useRef<bigint | null>(null);
  useEffect(() => {
    const v = streamState.activityVersion;
    if (v === null) return;
    const previous = seenVersion.current;
    seenVersion.current = v;
    if (previous === null || previous === v) return;
    const refetch = () => {
      lastRefetch.current = Date.now();
      void queryClient.invalidateQueries({ queryKey: ['dashboard'] });
    };
    const wait = lastRefetch.current + 2_000 - Date.now();
    if (wait <= 0) refetch();
    clearTimeout(settleTimer.current);
    settleTimer.current = setTimeout(refetch, Math.max(wait, 1_500));
  }, [streamState.activityVersion, queryClient]);
  useEffect(() => () => clearTimeout(settleTimer.current), []);

  // A sliding window also has to slide when nothing happens, or a quiet
  // dashboard keeps showing a window that ended long ago.
  useEffect(() => {
    if (timeRange === 'custom' || timeRange === 'all') return;
    const every = granularity === 'minute' ? 60_000 : granularity === 'hour' ? 5 * 60_000 : 30 * 60_000;
    const id = setInterval(() => {
      if (!document.hidden) void queryClient.invalidateQueries({ queryKey: ['dashboard'] });
    }, every);
    return () => clearInterval(id);
  }, [timeRange, granularity, queryClient]);

  // Push keeps its own daily counts. They do not move the stream's activity
  // version, so they refresh on a slow poll like the Push report does.
  const { data: pushReportData } = useQuery({
    queryKey: ['dashboard', 'push', ...rangeKey],
    queryFn: () => {
      const w = windowNow();
      const to = w.end ?? new Date();
      const from = w.start ?? new Date(to.getTime() - 365 * 24 * 3_600_000);
      return pushService.getReport({ from: timestampFromDate(from), to: timestampFromDate(to) });
    },
    refetchInterval: 30_000,
  });
  const pushReport = pushReportData?.report;

  // WhatsApp keeps its own counts too, on the same slow poll.
  const { data: whatsappReportData } = useQuery({
    queryKey: ['dashboard', 'whatsapp', ...rangeKey],
    queryFn: () => {
      const w = windowNow();
      const to = w.end ?? new Date();
      const from = w.start ?? new Date(to.getTime() - 365 * 24 * 3_600_000);
      return whatsappService.getReport({ from: timestampFromDate(from), to: timestampFromDate(to) });
    },
    refetchInterval: 30_000,
  });
  const whatsappReport = whatsappReportData?.report;

  const { data: telegramReportData } = useQuery({
    queryKey: ['dashboard', 'telegram', ...rangeKey],
    queryFn: () => {
      const w = windowNow();
      const to = w.end ?? new Date();
      const from = w.start ?? new Date(to.getTime() - 365 * 24 * 3_600_000);
      return telegramService.getReport({ from: timestampFromDate(from), to: timestampFromDate(to) });
    },
    refetchInterval: 30_000,
  });
  const telegramReport = telegramReportData?.report;

  const metrics = metricsData?.metrics || {};
  const extendedMetrics = metricsData?.extendedMetrics || [];

  const getMetric = (type: EmailEventType) => {
    const key = EmailEventType[type].replace('EMAIL_EVENT_TYPE_', '');
    return Number(metrics[key] || 0);
  };

  const sent = getMetric(EmailEventType.SENT);
  const delivered = getMetric(EmailEventType.DELIVERED);
  const opened = getMetric(EmailEventType.OPENED);
  const clicked = getMetric(EmailEventType.CLICKED);
  const bounced = getMetric(EmailEventType.BOUNCED) + getMetric(EmailEventType.HARD_BOUNCE) + getMetric(EmailEventType.SOFT_BOUNCE);
  const inbound = Number(metrics['INBOUND_RECEIVED'] || 0);

  const deliveryRate = sent > 0 ? (delivered / sent) * 100 : 0;
  const openRate = delivered > 0 ? (opened / delivered) * 100 : 0;
  const clickRate = opened > 0 ? (clicked / opened) * 100 : 0;

  const chartData = useMemo(
    () => (tsData ? fillBuckets(tsData.res.data, granularity, tsData.start, tsData.end) : []),
    [tsData, granularity],
  );
  const hasDelivery = chartData.some(d => d.Sent || d.Delivered || d.Opened);
  const hasInbound = chartData.some(d => d.Inbound);

  const hostSeries = hostWindow === 'live' ? streamState.live : streamState.history;

  const emailSummary = emailTotals(metrics);
  const pushSummary = pushTotals(pushReport);
  const whatsappSummary = whatsappTotals(whatsappReport);
  const telegramSummary = telegramTotals(telegramReport);
  const allSummary = combine([emailSummary, pushSummary, whatsappSummary, telegramSummary]);
  const reasons = failureReasons(
    channel === 'push' ? undefined : metrics,
    channel === 'email' ? undefined : pushReport,
  );
  const liveRate = (perfData?.sentPerSecond ?? 0) + (perfData?.pushPerSecond ?? 0);
  const rateSeries = useMemo(() => [
    { name: 'email', label: 'Email', color: 'blue.6' },
    { name: 'push', label: 'Push', color: 'orange.6' },
  ], []);
  const pushDays = useMemo(() => (pushReport?.days ?? []).map(d => ({
    day: d.day.slice(5),
    Accepted: Number(d.accepted), 'Invalid token': Number(d.invalidTokens),
    Failed: Number(d.failed), Retrying: Number(d.retrying),
  })), [pushReport]);

  const outboundMetrics = extendedMetrics.filter(m => m.category === 'outbound');

  return (
    <Container size="xl" py="md">
      <Stack gap="md">
        <Group justify="space-between" align="flex-end">
          <Box>
            <Title order={2} style={{ fontWeight: 800, letterSpacing: rem(-0.5) }}>Dashboard</Title>
            <Text c="dimmed" size="sm" fw={500}>Every message Panmail handles, on every channel, as it happens.</Text>
          </Box>
          {activeTab !== 'system' && (
          <Group gap="sm" wrap="wrap">
          {activeTab === 'delivery' && (
            <SegmentedControl
              aria-label="Channel"
              radius="md"
              value={channel}
              onChange={(v) => setChannel(v as ChannelFilter)}
              data={CHANNEL_FILTER_OPTIONS}
            />
          )}
          <Paper withBorder p={4} radius="md">
            <Group gap="xs">
              <IconCalendar size={16} color="var(--mantine-color-dimmed)" />
              <Select
                size="xs"
                value={timeRange}
                onChange={(val) => {
                  if (val === 'custom') {
                    setCustomModalOpened(true);
                  }
                  setTimeRange(val || '30m');
                }}
                data={timeRangeOptions}
                rightSection={<IconChevronDown size={14} />}
                variant="unstyled"
                styles={{ input: { fontWeight: 700, width: 140 } }}
              />
            </Group>
          </Paper>
          </Group>
          )}
        </Group>

        <Modal
          opened={customModalOpened}
          onClose={() => setCustomModalOpened(false)}
          title="Select Custom Range"
          centered
        >
          <Stack>
            <DatePickerInput
              type="range"
              label="Time Range"
              placeholder="Pick dates range"
              value={customRange}
              onChange={(val: any) => setCustomRange(val)}
            />
            <Button onClick={() => setCustomModalOpened(false)} fullWidth>Apply Range</Button>
          </Stack>
        </Modal>

        <Tabs value={activeTab} onChange={setActiveTab} variant="pills" radius="md">
          <Tabs.List mb="md">
            <Tabs.Tab value="delivery" leftSection={<IconSend size={16} />}>Outbound</Tabs.Tab>
            <Tabs.Tab value="inbound" leftSection={<IconDownload size={16} />}>Inbound</Tabs.Tab>
            {viewHostMetrics && (
              <Tabs.Tab value="system" leftSection={<IconActivity size={16} />}>System Health</Tabs.Tab>
            )}
          </Tabs.List>

          <Tabs.Panel value="delivery">
            {channel === 'all' && (
            <Stack gap="md">
              <SimpleGrid cols={{ base: 1, sm: 2, md: viewHostMetrics ? 5 : 4 }} spacing="md">
                <StatCard title="Sent" value={allSummary.sent.toLocaleString()} icon={IconSend} color="blue"
                  description="Messages handed to a provider, on every channel." />
                <StatCard title="Delivered" value={allSummary.delivered.toLocaleString()} icon={IconMail} color="green"
                  description="Messages the receiving side accepted: a mailbox for email, FCM for push, a phone for WhatsApp." />
                <StatCard title="Failed" value={allSummary.failed.toLocaleString()} icon={IconAlertTriangle} color="red"
                  description="Bounces, rejects, invalid device tokens, undelivered WhatsApp messages and sends that ran out of retries." />
                <StatCard title="Delivery rate" value={`${percent(allSummary.delivered, allSummary.sent).toFixed(1)}%`} icon={IconPercentage} color="teal"
                  description="Delivered as a share of sent, across every channel." />
                {viewHostMetrics && (
                  <StatCard title="Messages / sec" value={`${liveRate.toFixed(2)} /s`} icon={IconActivity} color="indigo"
                    description="Live send rate of every channel together." />
                )}
              </SimpleGrid>

              <SimpleGrid cols={{ base: 1, sm: 2, md: 3, xl: 5 }} spacing="md">
                <ChannelCard totals={emailSummary} />
                <ChannelCard totals={pushSummary} />
                <ChannelCard totals={whatsappSummary} />
                <ChannelCard totals={telegramSummary} />
                <MoreChannelsCard />
              </SimpleGrid>

              <Grid>
                {viewHostMetrics && (
                <Grid.Col span={{ base: 12, md: 7 }}>
                  <Paper p="xl" radius="md" withBorder h="100%">
                    <Group justify="space-between" mb="md">
                      <Title order={4} fw={700}>Messages per second</Title>
                      <Badge variant="dot" color={streamState.connected ? 'green' : 'gray'} styles={{ root: { textTransform: 'none' } }}>
                        {streamState.connected ? 'Live' : 'Reconnecting…'}
                      </Badge>
                    </Group>
                    {streamState.live.length > 1 ? (
                      <TimeAreaChart h={240} data={streamState.live} series={rateSeries} yFloor={1} unit=" /s"
                        valueFormatter={(v) => v.toFixed(2)} withLegend />
                    ) : (
                      <Box h={240} style={{ display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
                        <Text c="dimmed" size="sm">Collecting live samples…</Text>
                      </Box>
                    )}
                  </Paper>
                </Grid.Col>
                )}
                <Grid.Col span={{ base: 12, md: viewHostMetrics ? 5 : 12 }}>
                  <Paper p="xl" radius="md" withBorder h="100%">
                    <Title order={4} mb="md" fw={700}>Why messages did not go</Title>
                    <FailureReasons reasons={reasons} showChannel />
                  </Paper>
                </Grid.Col>
              </Grid>
            </Stack>
            )}

            {channel === 'email' && (
            <Stack gap="md">
              <SimpleGrid cols={{ base: 1, sm: 2, md: viewHostMetrics ? 5 : 4 }} spacing="md">
                {outboundMetrics.slice(0, 4).map(m => (
                  <StatCard
                    key={m.key}
                    title={m.label}
                    value={m.value.toString()}
                    icon={m.key === 'SENT' ? IconSend : m.key === 'DELIVERED' ? IconMail : m.key === 'OPENED' ? IconEye : IconClick}
                    color={m.key === 'SENT' ? 'blue' : m.key === 'DELIVERED' ? 'green' : m.key === 'OPENED' ? 'grape' : 'cyan'}
                    description={m.description}
                  />
                ))}
                {viewHostMetrics && (
                  <StatCard
                    title="Emails / sec"
                    value={`${perfData?.sentPerSecond?.toFixed(2) || '0.00'} /s`}
                    icon={IconActivity}
                    color="indigo"
                    description="Emails handed to a provider per second, live."
                  />
                )}
              </SimpleGrid>

              <Grid>
                <Grid.Col span={{ base: 12, md: 8 }}>
                  <Paper p="xl" radius="md" withBorder h={400}>
                    <Title order={4} mb="xl" fw={700}>Delivery Trends</Title>
                    {hasDelivery ? (
                      <TimeAreaChart
                        h={300}
                        data={chartData}
                        granularity={granularity}
                        series={[
                          { name: 'Sent', color: 'blue.6' },
                          { name: 'Delivered', color: 'green.6' },
                          { name: 'Opened', color: 'grape.6' },
                        ]}
                        withLegend
                      />
                    ) : (
                      <Box h={300} style={{ display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
                        <Text c="dimmed">No delivery data for this period.</Text>
                      </Box>
                    )}
                  </Paper>
                </Grid.Col>
                <Grid.Col span={{ base: 12, md: 4 }}>
                  <Paper p="xl" radius="md" withBorder h={400}>
                    <Title order={4} mb="xl" fw={700}>Conversion Funnel</Title>
                    <Stack align="center" gap="xl">
                      <Group gap={40}>
                        <Stack align="center" gap={4}>
                          <RingProgress
                            size={100}
                            thickness={8}
                            roundCaps
                            sections={[{ value: deliveryRate, color: 'green' }]}
                            label={<Text size="xs" ta="center" fw={700}>{deliveryRate.toFixed(1)}%</Text>}
                          />
                          <Text size="xs" fw={700}>Delivery</Text>
                        </Stack>
                        <Stack align="center" gap={4}>
                          <RingProgress
                            size={100}
                            thickness={8}
                            roundCaps
                            sections={[{ value: openRate, color: 'grape' }]}
                            label={<Text size="xs" ta="center" fw={700}>{openRate.toFixed(1)}%</Text>}
                          />
                          <Text size="xs" fw={700}>Open Rate</Text>
                        </Stack>
                      </Group>
                      <SimpleGrid cols={2} w="100%">
                         <Paper withBorder p="xs" radius="sm">
                            <Text size="xs" c="dimmed" fw={700}>BOUNCES</Text>
                            <Text fw={700}>{bounced}</Text>
                         </Paper>
                         <Paper withBorder p="xs" radius="sm">
                            <Text size="xs" c="dimmed" fw={700}>CLICK RATE</Text>
                            <Text fw={700}>{clickRate.toFixed(1)}%</Text>
                         </Paper>
                      </SimpleGrid>
                    </Stack>
                  </Paper>
                </Grid.Col>
              </Grid>
            </Stack>
            )}

            {channel === 'push' && (
            <Stack gap="md">
              <SimpleGrid cols={{ base: 1, sm: 2, md: viewHostMetrics ? 5 : 4 }} spacing="md">
                <StatCard title="Attempts" value={pushSummary.sent.toLocaleString()} icon={IconBellRinging} color="orange"
                  description="Every push FCM answered, or that timed out." />
                <StatCard title="Accepted" value={pushSummary.delivered.toLocaleString()} icon={IconMail} color="green"
                  description="FCM accepted it. FCM does not confirm the device showed it." />
                <StatCard title="Invalid tokens" value={Number(pushReport?.invalidTokens ?? 0).toLocaleString()} icon={IconKeyOff} color="yellow"
                  description="The app was uninstalled or the token rotated. Not sent to again." />
                <StatCard title="Failed" value={Number(pushReport?.failed ?? 0).toLocaleString()} icon={IconAlertTriangle} color="red"
                  description="Rejected by FCM, failed after retries, or a provider error." />
                {viewHostMetrics && (
                  <StatCard title="Pushes / sec" value={`${perfData?.pushPerSecond?.toFixed(2) || '0.00'} /s`} icon={IconActivity} color="indigo"
                    description="Push sends per second, live." />
                )}
              </SimpleGrid>
              <Grid>
                <Grid.Col span={{ base: 12, md: 8 }}>
                  <Paper p="xl" radius="md" withBorder h="100%">
                    <Title order={4} mb="md" fw={700}>Pushes per day</Title>
                    {pushDays.length > 0 ? (
                      <BarChart h={280} type="stacked" dataKey="day" data={pushDays} withLegend
                        barProps={{ isAnimationActive: false }}
                        series={[
                          { name: 'Accepted', color: 'green.6' }, { name: 'Invalid token', color: 'orange.6' },
                          { name: 'Failed', color: 'red.6' }, { name: 'Retrying', color: 'yellow.6' },
                        ]} />
                    ) : (
                      <Box h={280} style={{ display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
                        <Text c="dimmed">No pushes in this period.</Text>
                      </Box>
                    )}
                  </Paper>
                </Grid.Col>
                <Grid.Col span={{ base: 12, md: 4 }}>
                  <Paper p="xl" radius="md" withBorder h="100%">
                    <Title order={4} mb="md" fw={700}>Why pushes did not go</Title>
                    <FailureReasons reasons={reasons} showChannel={false} />
                  </Paper>
                </Grid.Col>
              </Grid>
            </Stack>
            )}

            {channel === 'whatsapp' && (
            <SimpleGrid cols={{ base: 1, sm: 2, md: 4 }} spacing="md">
              <StatCard title="Messages" value={whatsappSummary.sent.toLocaleString()} icon={IconBrandWhatsapp} color="green"
                description="Template messages and replies sent through your WhatsApp provider." />
              <StatCard title="Delivered" value={whatsappSummary.delivered.toLocaleString()} icon={IconMail} color="teal"
                description="WhatsApp reported them delivered to the phone, or read." />
              <StatCard title="Read" value={Number(whatsappReport?.read ?? 0).toLocaleString()} icon={IconEye} color="blue"
                description="The customer opened them, where their privacy settings say so." />
              <StatCard title="Failed" value={whatsappSummary.failed.toLocaleString()} icon={IconAlertTriangle} color="red"
                description="Refused by the provider, or reported failed by WhatsApp." />
            </SimpleGrid>
            )}

            {channel === 'telegram' && (
            <SimpleGrid cols={{ base: 1, sm: 2, md: 4 }} spacing="md">
              <StatCard title="Sent" value={telegramSummary.delivered.toLocaleString()} icon={IconBrandTelegram} color="cyan"
                description="Messages Telegram took for a chat. Bots get no delivery or read receipts." />
              <StatCard title="Failed" value={Number(telegramReport?.failed ?? 0).toLocaleString()} icon={IconAlertTriangle} color="red"
                description="Refused by Telegram, or out of retries." />
              <StatCard title="Blocked the bot" value={Number(telegramReport?.blocked ?? 0).toLocaleString()} icon={IconHandOff} color="orange"
                description="The person blocked the bot, or it was removed from the group." />
              <StatCard title="Received" value={Number(telegramReport?.received ?? 0).toLocaleString()} icon={IconMessages} color="blue"
                description="Messages and button presses people sent your bots." />
            </SimpleGrid>
            )}
          </Tabs.Panel>

          <Tabs.Panel value="inbound">
             <Stack gap="md">
                <SimpleGrid cols={{ base: 1, sm: 3 }} spacing="md">
                   <StatCard
                      title="Total Inbound"
                      value={inbound.toString()}
                      icon={IconDownload}
                      color="indigo"
                      description="Total emails received by the gateway."
                   />
                   <StatCard
                      title="Processed"
                      value={inbound.toString()}
                      icon={IconActivity}
                      color="teal"
                      description="Successfully processed inbound messages."
                   />
                   <StatCard
                      title="Spam / Rejected"
                      value="0"
                      icon={IconBan}
                      color="orange"
                      description="Messages rejected by filters (Coming soon)."
                   />
                </SimpleGrid>
                <Paper p="xl" radius="md" withBorder h={400}>
                   <Title order={4} mb="xl" fw={700}>Inbound Activity</Title>
                   {hasInbound ? (
                      <BarChart
                        h={300}
                        data={chartData}
                        dataKey="t"
                        series={[{ name: 'Inbound', color: 'indigo.6' }]}
                        tickLine="none"
                        gridAxis="y"
                        barProps={{ isAnimationActive: false }}
                        xAxisProps={{ tickFormatter: (v: number) => formatTick(v, chartData.length > 1 ? chartData[chartData.length - 1].t - chartData[0].t : 0), minTickGap: 48 }}
                        tooltipProps={{ labelFormatter: (label: unknown) => formatInstant(Number(label), granularity) }}
                        tooltipAnimationDuration={0}
                      />
                   ) : (
                      <Box h={300} style={{ display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
                         <Text c="dimmed">No inbound activity for this period.</Text>
                      </Box>
                   )}
                </Paper>
             </Stack>
          </Tabs.Panel>

          {viewHostMetrics && (
          <Tabs.Panel value="system">
             <Stack gap="md">
                <SimpleGrid cols={{ base: 1, sm: 2, md: 4 }} spacing="md">
                   <StatCard
                     title="CPU Usage"
                     value={`${perfData?.cpuUsage?.toFixed(1) || '0.0'}%`}
                     icon={IconCpu}
                     color="red"
                     description="Current overall CPU utilization across all cores."
                   />
                   <StatCard
                     title="System Load"
                     value={`${perfData?.cpuCores ? ((perfData.systemLoad15 / perfData.cpuCores) * 100).toFixed(1) : '0.0'}%`}
                     icon={IconActivity}
                     color="orange"
                     description="System load average (15m) relative to available CPU cores."
                   />
                   <StatCard
                     title="Heap In Use"
                     value={perfData?.memoryUsage ? `${(perfData.memoryUsage / 1024 / 1024).toFixed(1)} MB` : '0 MB'}
                     icon={IconServer}
                     color="teal"
                     description="Memory held by live objects in the gateway process (Go heap). Total Memory is the host's."
                   />
                   <StatCard
                     title="Total Memory"
                     value={perfData?.totalMemory ? `${(Number(perfData.totalMemory) / 1024 / 1024 / 1024).toFixed(1)} GB` : '0 GB'}
                     icon={IconDatabase}
                     color="violet"
                     description="Total physical memory installed on the host."
                   />
                </SimpleGrid>

                <SimpleGrid cols={{ base: 1, sm: 2, md: 4 }} spacing="md">
                    <StatCard
                      title="Messages / Sec"
                      value={liveRate.toFixed(2)}
                      icon={IconSend}
                      color="indigo"
                      description={`Live outbound rate of every channel: email ${(perfData?.sentPerSecond ?? 0).toFixed(2)}/s, push ${(perfData?.pushPerSecond ?? 0).toFixed(2)}/s.`}
                    />
                    <StatCard
                      title="CPU Cores"
                      value={perfData?.cpuCores || '0'}
                      icon={IconCpu}
                      color="blue"
                      description="Total number of logical CPU cores available."
                    />
                    <StatCard
                      title="Disk Usage"
                      value={perfData?.diskUsage ? `${(Number(perfData.diskUsage) / 1024 / 1024).toFixed(2)} MB` : '0 MB'}
                      icon={IconDatabase}
                      color="yellow"
                      description="Total size of all local Pebble databases."
                    />
                    <StatCard
                      title="Uptime"
                      value={perfData?.uptimeSeconds ? `${Math.floor(Number(perfData.uptimeSeconds) / 3600)}h ${Math.floor((Number(perfData.uptimeSeconds) % 3600) / 60)}m` : '0m'}
                      icon={IconClock}
                      color="gray"
                      description="Time elapsed since the last service restart."
                    />
                </SimpleGrid>
                
                <Paper p="xl" radius="md" withBorder>
                   <Group justify="space-between" mb="lg" wrap="wrap" gap="sm">
                      <Group gap="xs">
                         <Title order={4} fw={700}>Resource Consumption</Title>
                         <Badge variant="dot" color={streamState.connected ? 'green' : 'gray'} styles={{ root: { textTransform: 'none' } }}>
                            {streamState.connected ? 'Live' : 'Reconnecting…'}
                         </Badge>
                      </Group>
                      <SegmentedControl
                        size="xs"
                        value={hostWindow}
                        onChange={(v) => setHostWindow(v as 'live' | 'day')}
                        data={[
                          { label: 'Last 10 min · every 5s', value: 'live' },
                          { label: 'Last 24 h · 5-min average', value: 'day' },
                        ]}
                      />
                   </Group>
                   {hostSeries.length > 1 ? (
                      <SimpleGrid cols={{ base: 1, md: 3 }} spacing="lg">
                         <HostChart title="CPU usage" unit="%" data={hostSeries} name="cpu" color="red.6" yFloor={5} yCap={100} digits={2} />
                         <HostChart title="System load (15m, % of cores)" unit="%" data={hostSeries} name="load" color="orange.6" yFloor={5} digits={1} />
                         <HostChart title="Go heap in use" unit=" MiB" data={hostSeries} name="heapMiB" color="teal.6" yFloor={16} digits={1} />
                      </SimpleGrid>
                   ) : (
                      <Box h={180} style={{ display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
                         <Stack align="center" gap="xs">
                            <ThemeIcon size="xl" radius="xl" color="gray" variant="light">
                               <IconChartBar size={24} />
                            </ThemeIcon>
                            <Text c="dimmed" size="sm">
                               {hostWindow === 'live' ? 'Collecting live samples…' : 'The day’s history fills in one point every five minutes.'}
                            </Text>
                         </Stack>
                      </Box>
                   )}
                </Paper>

                <Grid>
                   <Grid.Col span={{ base: 12, md: 6 }}>
                      <Paper p="xl" radius="md" withBorder h="100%">
                         <Title order={4} mb="lg" fw={700}>Runtime Metrics</Title>
                         <Stack gap="xs">
                            <Group justify="space-between">
                               <Text size="sm" fw={600}>Goroutines</Text>
                               <Badge variant="light" color="blue" radius="xl">{perfData?.goroutines || 0}</Badge>
                            </Group>
                            <Group justify="space-between">
                               <Text size="sm" fw={600}>Open File Handles</Text>
                               <Badge variant="light" color="cyan" radius="xl">{perfData?.openFiles || 0}</Badge>
                            </Group>
                            <Group justify="space-between">
                               <Text size="sm" fw={600}>Heap Allocated</Text>
                               <Badge variant="light" color="teal" radius="xl">{perfData?.memoryUsage ? `${(Number(perfData.memoryUsage) / 1024 / 1024).toFixed(2)} MB` : 'N/A'}</Badge>
                            </Group>
                         </Stack>
                      </Paper>
                   </Grid.Col>
                   <Grid.Col span={{ base: 12, md: 6 }}>
                      <Paper p="xl" radius="md" withBorder h="100%">
                         <Title order={4} mb="lg" fw={700}>System Health</Title>
                         <Group grow>
                            <Stack gap={4} align="center">
                               <ThemeIcon size="xl" radius="xl" color="green" variant="light">
                                  <IconServer size={24} />
                               </ThemeIcon>
                               <Text size="xs" ta="center" fw={700}>API Gateway</Text>
                               <Text size="xs" ta="center" c="green" fw={700}>OPERATIONAL</Text>
                            </Stack>
                            <Stack gap={4} align="center">
                               <ThemeIcon size="xl" radius="xl" color="green" variant="light">
                                  <IconDatabase size={24} />
                               </ThemeIcon>
                               <Text size="xs" ta="center" fw={700}>Database</Text>
                               <Text size="xs" ta="center" c="green" fw={700}>CONNECTED</Text>
                            </Stack>
                            <Stack gap={4} align="center">
                               <ThemeIcon size="xl" radius="xl" color="green" variant="light">
                                  <IconActivity size={24} />
                               </ThemeIcon>
                               <Text size="xs" ta="center" fw={700}>Outbox Worker</Text>
                               <Text size="xs" ta="center" c="green" fw={700}>ACTIVE</Text>
                            </Stack>
                         </Group>
                      </Paper>
                   </Grid.Col>
                </Grid>
             </Stack>
          </Tabs.Panel>
          )}
        </Tabs>
      </Stack>
    </Container>
  );
};
