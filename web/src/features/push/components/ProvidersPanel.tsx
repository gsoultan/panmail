import React, { useState } from 'react';
import {
  ActionIcon, Alert, Badge, Button, Group, Modal, NumberInput, Select, Stack, Table, Text,
  Textarea, TextInput, Tooltip,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import { IconCheck, IconEdit, IconPlugConnected, IconPlus, IconTrash } from '@tabler/icons-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { PushProviderHealth, type PushProvider } from '../../../api/panmail/v1/push_pb';
import { pushService, type ProviderInit } from '../services/push';
import { formatTime } from '../labels';

interface FormState {
  id?: string;
  name: string;
  serviceAccountJson: string;
  androidPriority: string;
  ttlSeconds: number;
  rateLimitPerSecond: number;
}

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
            <Table.Th>Firebase project</Table.Th>
            <Table.Th>Service account</Table.Th>
            <Table.Th>Health</Table.Th>
            <Table.Th />
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {!isLoading && providers.length === 0 && (
            <Table.Tr>
              <Table.Td colSpan={5}>
                <Text c="dimmed" ta="center" py="md">No push providers yet.</Text>
              </Table.Td>
            </Table.Tr>
          )}
          {providers.map((p) => {
            const healthy = p.health !== PushProviderHealth.UNHEALTHY;
            return (
              <Table.Tr key={p.id}>
                <Table.Td fw={600}>{p.name}</Table.Td>
                <Table.Td>{p.projectId}</Table.Td>
                <Table.Td><Text size="xs" c="dimmed">{p.clientEmail}</Text></Table.Td>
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
        {form && (
          <Stack>
            <TextInput label="Name" required value={form.name}
              onChange={(e) => setForm({ ...form, name: e.currentTarget.value })} />
            <Textarea
              label="Service account JSON"
              description={form.id
                ? 'Leave empty to keep the stored key.'
                : 'Firebase console → Project settings → Service accounts → Generate new private key.'}
              required={!form.id}
              autosize minRows={4} maxRows={10}
              styles={{ input: { fontFamily: 'monospace', fontSize: 12 } }}
              value={form.serviceAccountJson}
              onChange={(e) => setForm({ ...form, serviceAccountJson: e.currentTarget.value })}
            />
            <Group grow>
              <Select label="Android priority" data={[{ value: 'high', label: 'High' }, { value: 'normal', label: 'Normal' }]}
                value={form.androidPriority} allowDeselect={false}
                onChange={(v) => setForm({ ...form, androidPriority: v ?? 'high' })} />
              <NumberInput label="Default TTL (seconds)" description="0 = FCM default (4 weeks)" min={0} max={2419200}
                value={form.ttlSeconds} onChange={(v) => setForm({ ...form, ttlSeconds: Number(v) || 0 })} />
              <NumberInput label="Rate limit (per second)" description="0 = 500" min={0} max={100000}
                value={form.rateLimitPerSecond} onChange={(v) => setForm({ ...form, rateLimitPerSecond: Number(v) || 0 })} />
            </Group>
            <Group justify="space-between">
              <Button variant="default" leftSection={<IconCheck size={16} />}
                disabled={!form.serviceAccountJson.trim() && !form.id}
                loading={verify.isPending}
                onClick={() => verify.mutate(form.serviceAccountJson.trim() ? { draft: form } : { id: form.id! })}>
                Check with FCM
              </Button>
              <Button loading={save.isPending} onClick={() => save.mutate(form)}>Save</Button>
            </Group>
            {verdict && <Alert color={verdict.ok ? 'green' : 'red'}>{verdict.message}</Alert>}
          </Stack>
        )}
      </Modal>
    </Stack>
  );
};
