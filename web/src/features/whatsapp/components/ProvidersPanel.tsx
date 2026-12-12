import React, { useState } from 'react';
import {
  ActionIcon, Alert, Badge, Button, Divider, Group, Modal, NumberInput, PasswordInput, Select, Stack, Table, Text,
  TextInput, ThemeIcon, Tooltip,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import {
  IconBrandWhatsapp, IconEdit, IconPlugConnected, IconPlus, IconSearch, IconTrash, IconWebhook,
} from '@tabler/icons-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { WhatsAppProviderHealth, type WhatsAppNumber, type WhatsAppProvider } from '../../../api/panmail/v1/whatsapp_pb';
import { whatsappService, type ProviderInit } from '../services/whatsapp';
import { formatTime } from '../labels';

interface FormState {
  id?: string;
  name: string;
  clientId: string;
  clientSecret: string;
  channelIntegrationId: string;
  rateLimitPerMinute: number;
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

const empty: FormState = { name: '', clientId: '', clientSecret: '', channelIntegrationId: '', rateLimitPerMinute: 0 };

function toInit(f: FormState): ProviderInit {
  return {
    id: f.id ?? '',
    name: f.name.trim(),
    clientId: f.clientId.trim(),
    clientSecret: f.clientSecret.trim(),
    channelIntegrationId: f.channelIntegrationId,
    rateLimitPerMinute: f.rateLimitPerMinute,
  };
}

const numberLabel = (n: Pick<WhatsAppNumber, 'phoneNumber' | 'accountName' | 'cloud'>) =>
  `${n.phoneNumber || 'No number'}${n.accountName ? ` · ${n.accountName}` : ''}${n.cloud ? ' · Cloud API' : ''}`;

export const ProvidersPanel: React.FC = () => {
  const qc = useQueryClient();
  const { data, isLoading } = useQuery({ queryKey: ['whatsapp-providers'], queryFn: () => whatsappService.listProviders() });
  const [form, setForm] = useState<FormState | null>(null);
  const [numbers, setNumbers] = useState<WhatsAppNumber[]>([]);
  const [verdict, setVerdict] = useState<{ ok: boolean; message: string } | null>(null);

  const fail = (title: string) => (e: Error) => notifications.show({ title, message: e.message, color: 'red' });
  const refresh = () => qc.invalidateQueries({ queryKey: ['whatsapp-providers'] });

  const discover = useMutation({
    mutationFn: (f: FormState) =>
      whatsappService.discover(f.clientSecret.trim()
        ? { clientId: f.clientId.trim(), clientSecret: f.clientSecret.trim() }
        : { providerId: f.id ?? '' }),
    onSuccess: (r) => {
      setNumbers(r.numbers);
      if (form && r.numbers.length === 1) setForm({ ...form, channelIntegrationId: r.numbers[0].channelIntegrationId });
      if (r.numbers.length === 0) {
        notifications.show({ title: 'No WhatsApp numbers', message: 'This Qontak account has no WhatsApp channel.', color: 'orange' });
      }
    },
    onError: fail('Could not reach Qontak'),
  });

  const save = useMutation({
    mutationFn: async (f: FormState) => {
      if (f.id) await whatsappService.updateProvider(toInit(f));
      else await whatsappService.createProvider(toInit(f));
    },
    onSuccess: () => {
      refresh();
      notifications.show({ title: 'Saved', message: 'WhatsApp provider saved.', color: 'green' });
      setForm(null);
    },
    onError: fail('Could not save the provider'),
  });

  const verify = useMutation({
    mutationFn: (id: string) => whatsappService.verifyProvider(id),
    onSuccess: (r) => {
      setVerdict({ ok: r.ok, message: r.ok ? 'Qontak accepted the credentials and the number is still there.' : r.errorMessage });
      refresh();
    },
    onError: fail('Could not check the provider'),
  });

  const connect = useMutation({
    mutationFn: (id: string) => whatsappService.connectWebhooks(id),
    onSuccess: () => {
      refresh();
      notifications.show({ title: 'Webhooks connected', message: 'Replies and delivery statuses now come to Panmail.', color: 'green' });
    },
    onError: fail('Could not connect webhooks'),
  });

  const remove = useMutation({
    mutationFn: (id: string) => whatsappService.deleteProvider(id),
    onSuccess: refresh,
    onError: fail('Could not delete the provider'),
  });

  const providers = data?.providers ?? [];
  const open = (f: FormState) => { setVerdict(null); setNumbers([]); setForm(f); };
  const edit = (p: WhatsAppProvider) => {
    open({ id: p.id, name: p.name, clientId: p.clientId, clientSecret: '', channelIntegrationId: p.channelIntegrationId, rateLimitPerMinute: p.rateLimitPerMinute });
    setNumbers([{ channelIntegrationId: p.channelIntegrationId, phoneNumber: p.phoneNumber, accountName: p.accountName, cloud: p.cloud } as WhatsAppNumber]);
  };

  return (
    <Stack>
      <Group justify="space-between">
        <Text c="dimmed" size="sm">
          A Qontak account and the WhatsApp number it sends from. The client secret is encrypted at rest and never shown again.
        </Text>
        <Button leftSection={<IconPlus size={16} />} onClick={() => open({ ...empty })}>Add WhatsApp number</Button>
      </Group>
      {verdict && (
        <Alert color={verdict.ok ? 'green' : 'red'} withCloseButton onClose={() => setVerdict(null)}>{verdict.message}</Alert>
      )}
      <Table striped highlightOnHover>
        <Table.Thead>
          <Table.Tr>
            <Table.Th>Name</Table.Th>
            <Table.Th>Number</Table.Th>
            <Table.Th>Replies and statuses</Table.Th>
            <Table.Th>Health</Table.Th>
            <Table.Th />
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {!isLoading && providers.length === 0 && (
            <Table.Tr>
              <Table.Td colSpan={5}>
                <Stack align="center" gap="xs" py="xl">
                  <ThemeIcon variant="light" color="green" size={44} radius="xl"><IconBrandWhatsapp size={22} /></ThemeIcon>
                  <Text fw={700}>No WhatsApp numbers yet</Text>
                  <Text size="sm" c="dimmed" ta="center" maw={420}>
                    Add your Qontak API credentials and pick the WhatsApp number to send and receive with.
                  </Text>
                  <Button size="xs" mt="xs" leftSection={<IconPlus size={14} />} onClick={() => open({ ...empty })}>
                    Add WhatsApp number
                  </Button>
                </Stack>
              </Table.Td>
            </Table.Tr>
          )}
          {providers.map((p) => {
            const healthy = p.health !== WhatsAppProviderHealth.UNHEALTHY;
            return (
              <Table.Tr key={p.id}>
                <Table.Td fw={600}>{p.name}</Table.Td>
                <Table.Td>
                  <Text size="sm">{p.phoneNumber}</Text>
                  <Text size="xs" c="dimmed">{p.accountName}{p.cloud ? ' · Cloud API' : ''}</Text>
                </Table.Td>
                <Table.Td>
                  {p.webhookConnected ? (
                    <Tooltip label={`Connected ${formatTime(p.webhookConnectedAt)}`}>
                      <Badge color="green" variant="light">Connected</Badge>
                    </Tooltip>
                  ) : (
                    <Button size="xs" variant="light" leftSection={<IconWebhook size={14} />}
                      loading={connect.isPending && connect.variables === p.id} onClick={() => connect.mutate(p.id)}>
                      Connect
                    </Button>
                  )}
                </Table.Td>
                <Table.Td>
                  <Tooltip label={p.healthNote || `Since ${formatTime(p.healthSince)}`} disabled={!p.healthNote && healthy}>
                    <Badge color={healthy ? 'green' : 'red'} variant="light">{healthy ? 'Healthy' : 'Paused'}</Badge>
                  </Tooltip>
                </Table.Td>
                <Table.Td>
                  <Group gap={4} justify="flex-end">
                    <Tooltip label="Check with Qontak (sends nothing)">
                      <ActionIcon variant="subtle" aria-label="Check" loading={verify.isPending && verify.variables === p.id}
                        onClick={() => verify.mutate(p.id)}>
                        <IconPlugConnected size={16} />
                      </ActionIcon>
                    </Tooltip>
                    {p.webhookConnected && (
                      <Tooltip label="Connect webhooks again">
                        <ActionIcon variant="subtle" aria-label="Connect webhooks again" onClick={() => connect.mutate(p.id)}>
                          <IconWebhook size={16} />
                        </ActionIcon>
                      </Tooltip>
                    )}
                    <ActionIcon variant="subtle" aria-label="Edit" onClick={() => edit(p)}><IconEdit size={16} /></ActionIcon>
                    <ActionIcon variant="subtle" color="red" aria-label="Delete"
                      onClick={() => { if (window.confirm(`Delete ${p.name}? Queued messages for it will fail.`)) remove.mutate(p.id); }}>
                      <IconTrash size={16} />
                    </ActionIcon>
                  </Group>
                </Table.Td>
              </Table.Tr>
            );
          })}
        </Table.Tbody>
      </Table>

      <Modal opened={form !== null} onClose={() => setForm(null)} title={form?.id ? 'Edit WhatsApp number' : 'Add WhatsApp number'} size="lg">
        {form && (
          <Stack gap="lg">
            <TextInput label="Name" description="How this number appears when sending, e.g. the team or brand."
              placeholder="Customer care" required data-autofocus value={form.name}
              onChange={(e) => setForm({ ...form, name: e.currentTarget.value })} />

            <Divider />

            <Section title="Qontak API credentials" hint="Mekari Developer → Applications → your HMAC application's client ID and secret.">
              <TextInput label="Client ID" required value={form.clientId}
                onChange={(e) => setForm({ ...form, clientId: e.currentTarget.value })} />
              <PasswordInput label="Client secret" required={!form.id}
                description={form.id ? 'The stored secret is kept unless you enter a new one.' : undefined}
                value={form.clientSecret} onChange={(e) => setForm({ ...form, clientSecret: e.currentTarget.value })} />
              <Group justify="flex-end">
                <Button variant="default" leftSection={<IconSearch size={16} />} loading={discover.isPending}
                  disabled={!form.clientId.trim() || (!form.id && !form.clientSecret.trim())}
                  onClick={() => discover.mutate(form)}>
                  Find WhatsApp numbers
                </Button>
              </Group>
            </Section>

            <Divider />

            <Section title="Number" hint="Messages go out from this number, and replies to it arrive in the inbox.">
              <Select aria-label="WhatsApp number" placeholder={numbers.length ? 'Pick a number' : 'Find the account’s numbers first'}
                disabled={numbers.length === 0} value={form.channelIntegrationId || null}
                data={numbers.map((n) => ({ value: n.channelIntegrationId, label: numberLabel(n) }))}
                onChange={(v) => setForm({ ...form, channelIntegrationId: v ?? '' })} />
              <NumberInput label="Rate limit" description="Messages a minute. 0 is Qontak’s 100." min={0} max={6000}
                suffix=" /min" value={form.rateLimitPerMinute}
                onChange={(v) => setForm({ ...form, rateLimitPerMinute: Number(v) || 0 })} />
            </Section>

            <Group justify="flex-end" gap="sm">
              <Button variant="subtle" color="gray" onClick={() => setForm(null)}>Cancel</Button>
              <Button loading={save.isPending}
                disabled={!form.name.trim() || !form.clientId.trim() || !form.channelIntegrationId || (!form.id && !form.clientSecret.trim())}
                onClick={() => save.mutate(form)}>
                {form.id ? 'Save changes' : 'Add number'}
              </Button>
            </Group>
          </Stack>
        )}
      </Modal>
    </Stack>
  );
};
