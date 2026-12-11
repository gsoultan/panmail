import React, { useState } from 'react';
import {
  Alert, Badge, Button, Group, SegmentedControl, Select, SimpleGrid, Stack, Table, Text, Textarea, TextInput,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import { IconSend, IconShieldCheck } from '@tabler/icons-react';
import { useMutation, useQuery } from '@tanstack/react-query';
import type { PushDelivery } from '../../../api/panmail/v1/push_pb';
import { pushService, type SendInit } from '../services/push';
import { OUTCOMES, parseData, parseTokens } from '../labels';

type Target = 'devices' | 'topic' | 'condition';

export const SendPushPanel: React.FC<{ onOpenMessage: (id: string) => void }> = ({ onOpenMessage }) => {
  const { data } = useQuery({ queryKey: ['push-providers'], queryFn: () => pushService.listProviders() });
  const providers = data?.providers ?? [];
  const [providerId, setProviderId] = useState<string | null>(null);
  const [target, setTarget] = useState<Target>('devices');
  const [tokens, setTokens] = useState('');
  const [topic, setTopic] = useState('');
  const [title, setTitle] = useState('');
  const [body, setBody] = useState('');
  const [imageUrl, setImageUrl] = useState('');
  const [sound, setSound] = useState('');
  const [dataText, setDataText] = useState('');
  const [result, setResult] = useState<{ messageId?: string; deliveries: PushDelivery[]; dryRun: boolean } | null>(null);

  const build = (): SendInit | string => {
    const pid = providerId ?? providers[0]?.id;
    if (!pid) return 'Add a push provider first.';
    const parsed = parseData(dataText);
    if ('error' in parsed) return parsed.error;
    const req: SendInit = {
      providerId: pid,
      idempotencyKey: `console-${crypto.randomUUID()}`,
      title, body, imageUrl, sound, data: parsed.data,
    };
    if (target === 'devices') {
      const list = parseTokens(tokens);
      if (list.length === 0) return 'Enter at least one device token.';
      req.devices = list.map((token) => ({ token }));
    } else if (target === 'topic') {
      req.topic = topic.trim();
    } else {
      req.condition = topic.trim();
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

  return (
    <SimpleGrid cols={{ base: 1, md: 2 }} spacing="xl">
      <Stack>
        <Select label="Provider" placeholder="Choose a provider" data={providers.map((p) => ({ value: p.id, label: p.name }))}
          value={providerId ?? providers[0]?.id ?? null} onChange={setProviderId} allowDeselect={false} />
        <SegmentedControl value={target} onChange={(v) => setTarget(v as Target)}
          data={[{ value: 'devices', label: 'Devices' }, { value: 'topic', label: 'Topic' }, { value: 'condition', label: 'Condition' }]} />
        {target === 'devices' ? (
          <Textarea label="Device tokens" description="One per line, up to 500." autosize minRows={3} maxRows={8}
            styles={{ input: { fontFamily: 'monospace', fontSize: 12 } }}
            value={tokens} onChange={(e) => setTokens(e.currentTarget.value)} />
        ) : (
          <TextInput label={target === 'topic' ? 'Topic' : 'Condition'}
            placeholder={target === 'topic' ? 'news' : "'news' in topics && 'sports' in topics"}
            value={topic} onChange={(e) => setTopic(e.currentTarget.value)} />
        )}
        <TextInput label="Title" value={title} onChange={(e) => setTitle(e.currentTarget.value)} />
        <Textarea label="Body" autosize minRows={2} value={body} onChange={(e) => setBody(e.currentTarget.value)} />
        <Group grow>
          <TextInput label="Picture URL" description="https only" placeholder="https://…/image.jpg"
            value={imageUrl} onChange={(e) => setImageUrl(e.currentTarget.value)} />
          <TextInput label="Sound" description="A sound bundled in the app, or default" placeholder="default"
            value={sound} onChange={(e) => setSound(e.currentTarget.value)} />
        </Group>
        <Textarea label="Data" description="key=value, one per line" autosize minRows={2}
          styles={{ input: { fontFamily: 'monospace', fontSize: 12 } }}
          value={dataText} onChange={(e) => setDataText(e.currentTarget.value)} />
        <Group>
          <Button variant="default" leftSection={<IconShieldCheck size={16} />} loading={run.isPending && run.variables === true}
            onClick={() => run.mutate(true)}>
            Dry run
          </Button>
          <Button leftSection={<IconSend size={16} />} loading={run.isPending && run.variables === false}
            onClick={() => run.mutate(false)}>
            Send
          </Button>
        </Group>
        <Text size="xs" c="dimmed">
          A dry run asks FCM to check the push for every target without delivering it. Tokens it reports dead are still recorded.
        </Text>
      </Stack>

      <Stack>
        {!result && <Alert color="gray">The outcome for each target appears here.</Alert>}
        {result && (
          <>
            <Group justify="space-between">
              <Text fw={700}>{result.dryRun ? 'Dry run' : 'Queued'}</Text>
              {result.messageId && (
                <Button variant="subtle" size="xs" onClick={() => onOpenMessage(result.messageId!)}>Open message</Button>
              )}
            </Group>
            <Table>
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
          </>
        )}
      </Stack>
    </SimpleGrid>
  );
};
