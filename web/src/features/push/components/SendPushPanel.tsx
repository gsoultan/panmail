import React, { useState } from 'react';
import {
  ActionIcon, Alert, Badge, Button, Card, Collapse, Grid, Group, Input, SegmentedControl, Select, SimpleGrid, Stack, Table,
  Text, Textarea, TextInput, Tooltip, UnstyledButton,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import {
  IconChevronDown, IconChevronRight, IconDevices, IconHash, IconInfoCircle, IconMathFunction, IconPlus, IconSend,
  IconShieldCheck, IconTrash,
} from '@tabler/icons-react';
import { useMutation, useQuery } from '@tanstack/react-query';
import type { PushDelivery } from '../../../api/panmail/v1/push_pb';
import { pushService, type SendInit } from '../services/push';
import { OUTCOMES, parseTokens, rowsToData, type DataRow } from '../labels';
import { NotificationPreview } from './NotificationPreview';

type Target = 'devices' | 'topic' | 'condition';

// What FCM shows before it cuts: a guide for the counter, not a hard limit.
const TITLE_HINT = 65;
const BODY_HINT = 240;

const TARGETS = [
  { value: 'devices', label: 'Devices', icon: IconDevices },
  { value: 'topic', label: 'Topic', icon: IconHash },
  { value: 'condition', label: 'Condition', icon: IconMathFunction },
];

const counter = (len: number, hint: number) => (
  <Text size="xs" c={len > hint ? 'orange' : 'dimmed'}>{len}/{hint}</Text>
);

/** A numbered section of the form, so the order of filling it in is plain. */
const Step: React.FC<{ n: number; title: string; hint?: string; children: React.ReactNode }> = ({ n, title, hint, children }) => (
  <Card withBorder radius="md" padding="lg">
    <Group gap="sm" mb="md" wrap="nowrap">
      <Badge size="lg" circle variant="light">{n}</Badge>
      <div>
        <Text fw={700}>{title}</Text>
        {hint && <Text size="xs" c="dimmed">{hint}</Text>}
      </div>
    </Group>
    <Stack gap="md">{children}</Stack>
  </Card>
);

interface SendPushPanelProps {
  onOpenMessage: (id: string) => void;
  /** Opens the Providers tab, from the empty state. */
  onAddProvider?: () => void;
}

export const SendPushPanel: React.FC<SendPushPanelProps> = ({ onOpenMessage, onAddProvider }) => {
  const { data, isLoading } = useQuery({ queryKey: ['push-providers'], queryFn: () => pushService.listProviders() });
  const providers = data?.providers ?? [];
  const [providerId, setProviderId] = useState<string | null>(null);
  const [target, setTarget] = useState<Target>('devices');
  const [tokens, setTokens] = useState('');
  const [topic, setTopic] = useState('');
  const [title, setTitle] = useState('');
  const [body, setBody] = useState('');
  const [imageUrl, setImageUrl] = useState('');
  const [sound, setSound] = useState('');
  const [rows, setRows] = useState<DataRow[]>([]);
  const [advanced, setAdvanced] = useState(false);
  const [result, setResult] = useState<{ messageId?: string; deliveries: PushDelivery[]; dryRun: boolean } | null>(null);

  const selected = providers.find(p => p.id === (providerId ?? providers[0]?.id));
  const tokenCount = parseTokens(tokens).length;
  const imageError = imageUrl && !imageUrl.startsWith('https://') ? 'Use an https:// address' : null;

  const build = (): SendInit | string => {
    const pid = selected?.id;
    if (!pid) return 'Add a push provider first.';
    const parsed = rowsToData(rows);
    if ('error' in parsed) return parsed.error;
    if (imageError) return `Picture: ${imageError.toLowerCase()}.`;
    const req: SendInit = {
      providerId: pid,
      idempotencyKey: `console-${crypto.randomUUID()}`,
      title: title.trim(), body: body.trim(), imageUrl: imageUrl.trim(), sound: sound.trim(), data: parsed.data,
    };
    if (target === 'devices') {
      const list = parseTokens(tokens);
      if (list.length === 0) return 'Enter at least one device token.';
      req.devices = list.map((token) => ({ token }));
    } else {
      const v = topic.trim();
      if (!v) return target === 'topic' ? 'Enter a topic.' : 'Enter a condition.';
      if (target === 'topic') req.topic = v;
      else req.condition = v;
    }
    return req;
  };

  const run = useMutation({
    mutationFn: async (dryRun: boolean) => {
      const req = build();
      if (typeof req === 'string') throw new Error(req);
      if (dryRun) {
        const r = await pushService.validate(req);
        return { deliveries: r.deliveries, dryRun };
      }
      const r = await pushService.send(req);
      return { messageId: r.messageId, deliveries: r.deliveries, dryRun };
    },
    onSuccess: setResult,
    onError: (e: Error) => notifications.show({ title: 'Not sent', message: e.message, color: 'red' }),
  });

  if (!isLoading && providers.length === 0) {
    return (
      <Alert variant="light" color="orange" icon={<IconInfoCircle size={18} />} title="Add a provider to send pushes">
        <Stack gap="sm" align="flex-start">
          <Text size="sm">Pushes go out through a Firebase project. Add its service account once and every app in it can be reached.</Text>
          {onAddProvider && <Button size="xs" onClick={onAddProvider}>Add a provider</Button>}
        </Stack>
      </Alert>
    );
  }

  const setRow = (i: number, patch: Partial<DataRow>) =>
    setRows(rows.map((r, j) => (j === i ? { ...r, ...patch } : r)));

  return (
    <Grid gap="xl">
      <Grid.Col span={{ base: 12, lg: 7 }}>
        <Stack gap="md">
          <Step n={1} title="Who receives it">
            <SimpleGrid cols={{ base: 1, sm: 2 }} spacing="md">
              <Select label="Provider" placeholder="Choose a provider"
                data={providers.map((p) => ({ value: p.id, label: p.name }))}
                value={selected?.id ?? null} onChange={setProviderId} allowDeselect={false}
                description={selected?.projectId ? `Firebase project ${selected.projectId}` : 'The Firebase project to send through.'} />
              <Input.Wrapper label="Send to" description="Test devices, or a topic for an audience.">
                <SegmentedControl mt={4} fullWidth value={target} onChange={(v) => setTarget(v as Target)}
                  data={TARGETS.map(t => ({
                    value: t.value,
                    label: <Group gap={6} justify="center" wrap="nowrap"><t.icon size={14} />{t.label}</Group>,
                  }))} />
              </Input.Wrapper>
            </SimpleGrid>
            {target === 'devices' ? (
              <Textarea label="Device tokens" description="One per line or separated by commas, up to 500."
                autosize minRows={3} maxRows={8}
                styles={{ input: { fontFamily: 'monospace', fontSize: 12 } }}
                rightSectionWidth={80}
                rightSection={tokenCount > 0 ? <Badge variant="light" size="sm">{tokenCount}</Badge> : null}
                value={tokens} onChange={(e) => setTokens(e.currentTarget.value)} />
            ) : (
              <TextInput label={target === 'topic' ? 'Topic' : 'Condition'}
                description={target === 'topic'
                  ? 'Every device subscribed to this topic receives it.'
                  : 'Topics combined with && and ||, up to five.'}
                placeholder={target === 'topic' ? 'news' : "'news' in topics && 'sports' in topics"}
                leftSection={target === 'topic' ? <IconHash size={14} /> : <IconMathFunction size={14} />}
                value={topic} onChange={(e) => setTopic(e.currentTarget.value)} />
            )}
          </Step>

          <Step n={2} title="What it says">
            <TextInput label="Title" placeholder="Your order is on its way"
              rightSectionWidth={64} rightSection={counter(title.length, TITLE_HINT)}
              value={title} onChange={(e) => setTitle(e.currentTarget.value)} />
            <Textarea label="Body" placeholder="Tap to follow it to your door." autosize minRows={3} maxRows={6}
              value={body} onChange={(e) => setBody(e.currentTarget.value)}
              inputWrapperOrder={['label', 'input', 'description']}
              description={<Group justify="flex-end" component="span">{counter(body.length, BODY_HINT)}</Group>} />
            <SimpleGrid cols={{ base: 1, sm: 2 }} spacing="md">
              <TextInput label="Picture" placeholder="https://…/image.jpg" error={imageError}
                description="Optional. Shown large on Android, as a thumbnail on iOS."
                value={imageUrl} onChange={(e) => setImageUrl(e.currentTarget.value)} />
              <TextInput label="Sound" placeholder="default"
                description="Optional. A sound bundled in the app, or default."
                value={sound} onChange={(e) => setSound(e.currentTarget.value)} />
            </SimpleGrid>
          </Step>

          <Card withBorder radius="md" padding="lg">
            <UnstyledButton onClick={() => setAdvanced(o => !o)} aria-expanded={advanced} w="100%">
              <Group justify="space-between">
                <div>
                  <Text fw={700}>Data for the app</Text>
                  <Text size="xs" c="dimmed">Key and value pairs the app reads, such as a screen to open. Optional.</Text>
                </div>
                <Group gap="xs">
                  {rows.length > 0 && <Badge variant="light">{rows.length}</Badge>}
                  {advanced ? <IconChevronDown size={18} /> : <IconChevronRight size={18} />}
                </Group>
              </Group>
            </UnstyledButton>
            <Collapse expanded={advanced}>
              <Stack gap="xs" mt="md">
                {rows.map((r, i) => (
                  <Group key={i} gap="xs" wrap="nowrap" align="flex-start">
                    <TextInput aria-label="Key" placeholder="screen" style={{ flex: 1 }} ff="monospace"
                      value={r.key} onChange={(e) => setRow(i, { key: e.currentTarget.value })} />
                    <TextInput aria-label="Value" placeholder="order/4821" style={{ flex: 2 }} ff="monospace"
                      value={r.value} onChange={(e) => setRow(i, { value: e.currentTarget.value })} />
                    <Tooltip label="Remove">
                      <ActionIcon variant="subtle" color="gray" size="lg" aria-label="Remove field"
                        onClick={() => setRows(rows.filter((_, j) => j !== i))}>
                        <IconTrash size={16} />
                      </ActionIcon>
                    </Tooltip>
                  </Group>
                ))}
                <Button variant="light" size="xs" leftSection={<IconPlus size={14} />} style={{ alignSelf: 'flex-start' }}
                  onClick={() => setRows([...rows, { key: '', value: '' }])}>
                  Add field
                </Button>
              </Stack>
            </Collapse>
          </Card>

          <Group justify="space-between" wrap="wrap">
            <Text size="xs" c="dimmed" maw={360}>
              A dry run has FCM check every target without delivering. Tokens it reports dead are still recorded.
            </Text>
            <Group gap="sm">
              <Button variant="default" leftSection={<IconShieldCheck size={16} />} loading={run.isPending && run.variables === true}
                onClick={() => run.mutate(true)}>
                Dry run
              </Button>
              <Button leftSection={<IconSend size={16} />} loading={run.isPending && run.variables === false}
                onClick={() => run.mutate(false)}>
                Send
              </Button>
            </Group>
          </Group>
        </Stack>
      </Grid.Col>

      <Grid.Col span={{ base: 12, lg: 5 }}>
        <Stack gap="md" style={{ position: 'sticky', top: 80 }}>
          <Card withBorder radius="md" padding="lg">
            <NotificationPreview title={title} body={body} imageUrl={imageError ? '' : imageUrl} appName={selected?.name ?? ''} />
          </Card>
          <Card withBorder radius="md" padding="lg">
            <Group justify="space-between" mb="sm">
              <Text fw={700}>{result ? (result.dryRun ? 'Dry run result' : 'Queued') : 'Result'}</Text>
              {result?.messageId && (
                <Button variant="subtle" size="xs" onClick={() => onOpenMessage(result.messageId!)}>Open message</Button>
              )}
            </Group>
            {!result && <Text size="sm" c="dimmed">The outcome for each target appears here after a dry run or a send.</Text>}
            {result && result.deliveries.length === 0 && <Text size="sm" c="dimmed">No targets were reported.</Text>}
            {result && result.deliveries.length > 0 && (
              <Table.ScrollContainer minWidth={320}>
                <Table verticalSpacing="xs">
                  <Table.Thead>
                    <Table.Tr><Table.Th>Target</Table.Th><Table.Th>Outcome</Table.Th><Table.Th>Reason</Table.Th></Table.Tr>
                  </Table.Thead>
                  <Table.Tbody>
                    {result.deliveries.map((d, i) => (
                      <Table.Tr key={d.id || i}>
                        <Table.Td><Text size="xs" ff="monospace">{d.targetDisplay}</Text></Table.Td>
                        <Table.Td><Badge color={OUTCOMES[d.outcome].color} variant="light">{OUTCOMES[d.outcome].label}</Badge></Table.Td>
                        <Table.Td><Text size="xs">{d.skippedKnownInvalid ? 'Known dead token, FCM not called.' : d.errorMessage}</Text></Table.Td>
                      </Table.Tr>
                    ))}
                  </Table.Tbody>
                </Table>
              </Table.ScrollContainer>
            )}
          </Card>
        </Stack>
      </Grid.Col>
    </Grid>
  );
};
