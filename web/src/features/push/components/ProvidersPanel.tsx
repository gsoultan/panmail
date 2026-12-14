import React, { useState } from 'react';
import {
  ActionIcon, Alert, Badge, Button, Card, Divider, FileButton, Group, Input, Modal, NumberInput, SegmentedControl, SimpleGrid,
  Stack, Table, Text, Textarea, TextInput, ThemeIcon, Tooltip,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import { IconBellRinging, IconCheck, IconEdit, IconFileUpload, IconPlugConnected, IconPlus, IconTrash } from '@tabler/icons-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { PushProviderHealth, type PushProvider } from '../../../api/panmail/v1/push_pb';
import { pushService, type ProviderInit } from '../services/push';
import { describeServiceAccount, formatTime } from '../labels';
import { ProviderIdCell, ProviderIdField } from '../../../lib/ProviderId';

const formatTtl = (s: number) =>
  s % 86400 === 0 ? `${s / 86400}d` : s % 3600 === 0 ? `${s / 3600}h` : s % 60 === 0 ? `${s / 60}m` : `${s}s`;

interface FormState {
  id?: string;
  name: string;
  serviceAccountJson: string;
  androidPriority: string;
  ttlSeconds: number;
  rateLimitPerSecond: number;
}

const Section: React.FC<{ title: string; hint: string; children: React.ReactNode }> = ({ title, hint, children }) => (
  <Stack gap="sm">
    <div>
      <Text fw={700} size="sm">{title}</Text>
      <Text size="xs" c="dimmed">{hint}</Text>
    </div>
    {children}
  </Stack>
);

const empty: FormState = { name: '', serviceAccountJson: '', androidPriority: 'high', ttlSeconds: 0, rateLimitPerSecond: 0 };

function toInit(f: FormState): ProviderInit {
  return {
    id: f.id ?? '',
    name: f.name.trim(),
    serviceAccountJson: f.serviceAccountJson.trim(),
    androidPriority: f.androidPriority,
    ttlSeconds: f.ttlSeconds,
    rateLimitPerSecond: f.rateLimitPerSecond,
  };
}

export const ProvidersPanel: React.FC = () => {
  const qc = useQueryClient();
  const { data, isLoading } = useQuery({ queryKey: ['push-providers'], queryFn: () => pushService.listProviders() });
  const [form, setForm] = useState<FormState | null>(null);
  const [verdict, setVerdict] = useState<{ ok: boolean; message: string } | null>(null);

  const fail = (title: string) => (e: Error) =>
    notifications.show({ title, message: e.message, color: 'red' });

  const save = useMutation({
    mutationFn: async (f: FormState) => {
      if (f.id) await pushService.updateProvider(toInit(f));
      else await pushService.createProvider(toInit(f));
    },
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['push-providers'] });
      notifications.show({ title: 'Saved', message: 'Push provider saved.', color: 'green' });
      setForm(null);
    },
    onError: fail('Could not save the provider'),
  });

  const verify = useMutation({
    mutationFn: (arg: { id: string } | { draft: FormState }) =>
      'id' in arg ? pushService.verifyProvider(arg.id) : pushService.verifyProvider('', toInit(arg.draft)),
    onSuccess: (r) => {
      setVerdict({ ok: r.ok, message: `${r.message} (${r.latencyMs} ms)` });
      qc.invalidateQueries({ queryKey: ['push-providers'] });
    },
    onError: fail('Could not check the provider'),
  });

  const remove = useMutation({
    mutationFn: (id: string) => pushService.deleteProvider(id),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['push-providers'] }),
    onError: fail('Could not delete the provider'),
  });

  const providers = data?.providers ?? [];
  const edit = (p: PushProvider) =>
    setForm({
      id: p.id, name: p.name, serviceAccountJson: '', androidPriority: p.androidPriority || 'high',
      ttlSeconds: p.ttlSeconds, rateLimitPerSecond: p.rateLimitPerSecond,
    });

  return (
    <Stack>
      <Group justify="space-between">
        <Text c="dimmed" size="sm">
          A Firebase service account per app. The key is encrypted at rest and never shown again.
        </Text>
        <Button leftSection={<IconPlus size={16} />} onClick={() => { setVerdict(null); setForm({ ...empty }); }}>
          Add FCM provider
        </Button>
      </Group>
      {verdict && (
        <Alert color={verdict.ok ? 'green' : 'red'} withCloseButton onClose={() => setVerdict(null)}>
          {verdict.message}
        </Alert>
      )}
      <Table striped highlightOnHover>
        <Table.Thead>
          <Table.Tr>
            <Table.Th>Name</Table.Th>
            <Table.Th>Provider ID</Table.Th>
            <Table.Th>Firebase project</Table.Th>
            <Table.Th>Service account</Table.Th>
            <Table.Th>Defaults</Table.Th>
            <Table.Th>Health</Table.Th>
            <Table.Th />
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {!isLoading && providers.length === 0 && (
            <Table.Tr>
              <Table.Td colSpan={7}>
                <Stack align="center" gap="xs" py="xl">
                  <ThemeIcon variant="light" color="orange" size={44} radius="xl"><IconBellRinging size={22} /></ThemeIcon>
                  <Text fw={700}>No push providers yet</Text>
                  <Text size="sm" c="dimmed" ta="center" maw={420}>
                    Add a Firebase service account to send to Android, iOS and web apps in that project.
                  </Text>
                  <Button size="xs" mt="xs" leftSection={<IconPlus size={14} />}
                    onClick={() => { setVerdict(null); setForm({ ...empty }); }}>
                    Add FCM provider
                  </Button>
                </Stack>
              </Table.Td>
            </Table.Tr>
          )}
          {providers.map((p) => {
            const healthy = p.health !== PushProviderHealth.UNHEALTHY;
            return (
              <Table.Tr key={p.id}>
                <Table.Td fw={600}>{p.name}</Table.Td>
                <Table.Td><ProviderIdCell id={p.id} /></Table.Td>
                <Table.Td>{p.projectId}</Table.Td>
                <Table.Td><Text size="xs" c="dimmed">{p.clientEmail}</Text></Table.Td>
                <Table.Td>
                  <Text size="xs" c="dimmed">
                    {(p.androidPriority || 'high') === 'high' ? 'High' : 'Normal'} priority
                    {' · '}{p.ttlSeconds ? `TTL ${formatTtl(p.ttlSeconds)}` : 'FCM TTL'}
                    {' · '}{p.rateLimitPerSecond || 500}/s
                  </Text>
                </Table.Td>
                <Table.Td>
                  <Tooltip label={p.healthNote || `Since ${formatTime(p.healthSince)}`} disabled={!p.healthNote && healthy}>
                    <Badge color={healthy ? 'green' : 'red'} variant="light">
                      {healthy ? 'Healthy' : 'Paused'}
                    </Badge>
                  </Tooltip>
                </Table.Td>
                <Table.Td>
                  <Group gap={4} justify="flex-end">
                    <Tooltip label="Check with FCM (sends nothing)">
                      <ActionIcon variant="subtle" aria-label="Check" loading={verify.isPending}
                        onClick={() => verify.mutate({ id: p.id })}>
                        <IconPlugConnected size={16} />
                      </ActionIcon>
                    </Tooltip>
                    <ActionIcon variant="subtle" aria-label="Edit" onClick={() => edit(p)}>
                      <IconEdit size={16} />
                    </ActionIcon>
                    <ActionIcon variant="subtle" color="red" aria-label="Delete"
                      onClick={() => { if (window.confirm(`Delete ${p.name}? Queued pushes for it will fail.`)) remove.mutate(p.id); }}>
                      <IconTrash size={16} />
                    </ActionIcon>
                  </Group>
                </Table.Td>
              </Table.Tr>
            );
          })}
        </Table.Tbody>
      </Table>

      <Modal opened={form !== null} onClose={() => setForm(null)} title={form?.id ? 'Edit FCM provider' : 'Add FCM provider'} size="lg">
        {form && (() => {
          const account = describeServiceAccount(form.serviceAccountJson);
          const pasted = form.serviceAccountJson.trim().length > 0;
          return (
          <Stack gap="lg">
            {form.id && <ProviderIdField id={form.id} />}
            <TextInput label="Name" description="How this provider appears when sending, e.g. the app it reaches."
              placeholder="Mobile app" required data-autofocus value={form.name}
              onChange={(e) => setForm({ ...form, name: e.currentTarget.value })} />

            <Divider />

            <Section title="Firebase credentials"
              hint="Firebase console → Project settings → Service accounts → Generate new private key.">
              <Group justify="space-between" align="center">
                <Text size="sm" c="dimmed">
                  {form.id && !pasted ? 'The stored key is kept unless you add a new one.' : 'Upload the downloaded file or paste its contents.'}
                </Text>
                <FileButton accept="application/json,.json" onChange={async (file) => {
                  if (file) setForm({ ...form, serviceAccountJson: await file.text() });
                }}>
                  {(props) => (
                    <Button {...props} size="xs" variant="light" leftSection={<IconFileUpload size={14} />}>Upload .json</Button>
                  )}
                </FileButton>
              </Group>
              <Textarea
                aria-label="Service account JSON"
                placeholder='{ "type": "service_account", "project_id": "…", … }'
                required={!form.id}
                autosize minRows={4} maxRows={8}
                styles={{ input: { fontFamily: 'monospace', fontSize: 12 } }}
                error={pasted && !account ? 'This is not a service account key: it needs project_id and client_email.' : null}
                value={form.serviceAccountJson}
                onChange={(e) => setForm({ ...form, serviceAccountJson: e.currentTarget.value })}
              />
              {account && (
                <Card withBorder radius="md" padding="sm" bg="light-dark(var(--mantine-color-green-0), var(--mantine-color-dark-6))">
                  <Group gap="xs" wrap="nowrap">
                    <IconCheck size={16} color="var(--mantine-color-green-7)" />
                    <Text size="sm">Project <b>{account.projectId}</b> as <Text span ff="monospace" size="xs">{account.clientEmail}</Text></Text>
                  </Group>
                </Card>
              )}
            </Section>

            <Divider />

            <Section title="Delivery defaults" hint="Used when a send does not set its own. The defaults suit most apps.">
              <SimpleGrid cols={{ base: 1, sm: 3 }} spacing="md">
                <Input.Wrapper label="Android priority" description="High wakes the device.">
                  <SegmentedControl fullWidth mt={4} value={form.androidPriority}
                    onChange={(v) => setForm({ ...form, androidPriority: v })}
                    data={[{ value: 'high', label: 'High' }, { value: 'normal', label: 'Normal' }]} />
                </Input.Wrapper>
                <NumberInput label="Time to live" description="Seconds. 0 is FCM's 4 weeks." min={0} max={2419200}
                  suffix=" s" thousandSeparator="," value={form.ttlSeconds}
                  onChange={(v) => setForm({ ...form, ttlSeconds: Number(v) || 0 })} />
                <NumberInput label="Rate limit" description="Pushes a second. 0 is 500." min={0} max={100000}
                  suffix=" /s" thousandSeparator="," value={form.rateLimitPerSecond}
                  onChange={(v) => setForm({ ...form, rateLimitPerSecond: Number(v) || 0 })} />
              </SimpleGrid>
            </Section>

            {verdict && <Alert color={verdict.ok ? 'green' : 'red'}>{verdict.message}</Alert>}

            <Group justify="space-between">
              <Button variant="default" leftSection={<IconPlugConnected size={16} />}
                disabled={!pasted && !form.id}
                loading={verify.isPending}
                onClick={() => verify.mutate(pasted ? { draft: form } : { id: form.id! })}>
                Check with FCM
              </Button>
              <Group gap="sm">
                <Button variant="subtle" color="gray" onClick={() => setForm(null)}>Cancel</Button>
                <Button loading={save.isPending} disabled={!form.name.trim() || (!form.id && !account)}
                  onClick={() => save.mutate(form)}>
                  {form.id ? 'Save changes' : 'Add provider'}
                </Button>
              </Group>
            </Group>
          </Stack>
          );
        })()}
      </Modal>
    </Stack>
  );
};
