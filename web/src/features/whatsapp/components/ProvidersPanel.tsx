import React, { useState } from 'react';
import {
  ActionIcon, Alert, Badge, Button, Code, Divider, Group, Input, Modal, NumberInput, PasswordInput, SegmentedControl, Select,
  Stack, Table, Text, TextInput, ThemeIcon, Tooltip,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import {
  IconBrandWhatsapp, IconCheck, IconCopy, IconEdit, IconPlugConnected, IconPlus, IconSearch, IconTrash, IconWebhook,
} from '@tabler/icons-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  WhatsAppProviderHealth, WhatsAppProviderKind, type WhatsAppNumber, type WhatsAppProvider,
} from '../../../api/panmail/v1/whatsapp_pb';
import { CopyButton } from '../../../lib/CopyButton';
import { ProviderIdCell, ProviderIdField } from '../../../lib/ProviderId';
import { whatsappService, type ProviderInit } from '../services/whatsapp';
import { PROVIDER_KINDS, formatTime, kindOf } from '../labels';

interface FormState {
  id?: string;
  kind: WhatsAppProviderKind;
  name: string;
  clientId: string;
  clientSecret: string;
  signingSecret: string;
  channelIntegrationId: string;
  rateLimitPerMinute: number;
}

/** What each API calls its credentials, and where to find them. */
const KIND_FORM: Record<
  WhatsAppProviderKind.QONTAK | WhatsAppProviderKind.META | WhatsAppProviderKind.TWILIO,
  { section: string; hint: string; clientId: string; secret: string; signing?: string; lists: boolean }
> = {
  [WhatsAppProviderKind.QONTAK]: {
    section: 'Qontak API credentials',
    hint: 'Mekari Developer → Applications → your HMAC application’s client ID and secret.',
    clientId: 'Client ID', secret: 'Client secret', lists: true,
  },
  [WhatsAppProviderKind.META]: {
    section: 'Meta Cloud API credentials',
    hint: 'WhatsApp Manager shows the account ID. Use a system user’s access token, and the app secret from App settings → Basic.',
    clientId: 'WhatsApp Business Account ID', secret: 'Access token', signing: 'App secret', lists: true,
  },
  [WhatsAppProviderKind.TWILIO]: {
    section: 'Twilio credentials',
    hint: 'Twilio Console → Account info: the Account SID and auth token.',
    clientId: 'Account SID', secret: 'Auth token', lists: false,
  },
};

/** The webhook address the last connection gave, for Meta and Twilio,
 *  whose consoles it is pasted into. */
interface HookSetup {
  name: string;
  kind: WhatsAppProviderKind;
  url: string;
  verifyToken: string;
  statusUrl: string;
}

const Copyable: React.FC<{ label: string; value: string }> = ({ label, value }) => (
  <Stack gap={2}>
    <Text size="xs" fw={600}>{label}</Text>
    <Group gap="xs" wrap="nowrap">
      <Code style={{ flex: 1, overflowWrap: 'anywhere' }}>{value}</Code>
      <CopyButton value={value} timeout={2000}>
        {({ copied, copy }) => (
          <Tooltip label={copied ? 'Copied' : 'Copy'} withArrow>
            <ActionIcon variant="subtle" color={copied ? 'teal' : 'gray'} aria-label={`Copy ${label.toLowerCase()}`} onClick={copy}>
              {copied ? <IconCheck size={16} /> : <IconCopy size={16} />}
            </ActionIcon>
          </Tooltip>
        )}
      </CopyButton>
    </Group>
  </Stack>
);

const Section: React.FC<{ title: string; hint: string; children: React.ReactNode }> = ({ title, hint, children }) => (
  <Stack gap="sm">
    <div>
      <Text fw={700} size="sm">{title}</Text>
      <Text size="xs" c="dimmed">{hint}</Text>
    </div>
    {children}
  </Stack>
);

const empty: FormState = {
  kind: WhatsAppProviderKind.QONTAK, name: '', clientId: '', clientSecret: '', signingSecret: '',
  channelIntegrationId: '', rateLimitPerMinute: 0,
};

function toInit(f: FormState): ProviderInit {
  return {
    id: f.id ?? '',
    kind: f.kind,
    name: f.name.trim(),
    clientId: f.clientId.trim(),
    clientSecret: f.clientSecret.trim(),
    signingSecret: f.kind === WhatsAppProviderKind.META ? f.signingSecret.trim() : '',
    channelIntegrationId: f.channelIntegrationId.trim(),
    rateLimitPerMinute: f.rateLimitPerMinute,
  };
}

/** Whether the form holds what saving needs: on a new provider, every
 *  secret its kind takes. */
function canSave(f: FormState): boolean {
  if (!f.name.trim() || !f.clientId.trim() || !f.channelIntegrationId.trim()) return false;
  if (f.id) return true;
  return !!f.clientSecret.trim() && (f.kind !== WhatsAppProviderKind.META || !!f.signingSecret.trim());
}

const numberLabel = (n: Pick<WhatsAppNumber, 'phoneNumber' | 'accountName' | 'cloud'>) =>
  `${n.phoneNumber || 'No number'}${n.accountName ? ` · ${n.accountName}` : ''}${n.cloud ? ' · Cloud API' : ''}`;

export const ProvidersPanel: React.FC = () => {
  const qc = useQueryClient();
  const { data, isLoading } = useQuery({ queryKey: ['whatsapp-providers'], queryFn: () => whatsappService.listProviders() });
  const [form, setForm] = useState<FormState | null>(null);
  const [numbers, setNumbers] = useState<WhatsAppNumber[]>([]);
  const [verdict, setVerdict] = useState<{ ok: boolean; message: string } | null>(null);
  const [hook, setHook] = useState<HookSetup | null>(null);

  const fail = (title: string) => (e: Error) => notifications.show({ title, message: e.message, color: 'red' });
  const refresh = () => qc.invalidateQueries({ queryKey: ['whatsapp-providers'] });

  const discover = useMutation({
    mutationFn: (f: FormState) =>
      whatsappService.discover(f.clientSecret.trim()
        ? { kind: f.kind, clientId: f.clientId.trim(), clientSecret: f.clientSecret.trim() }
        : { providerId: f.id ?? '' }),
    onSuccess: (r) => {
      setNumbers(r.numbers);
      if (form && r.numbers.length === 1) setForm({ ...form, channelIntegrationId: r.numbers[0].channelIntegrationId });
      if (r.numbers.length === 0) {
        notifications.show({ title: 'No WhatsApp numbers', message: 'This account has no WhatsApp number.', color: 'orange' });
      }
    },
    onError: fail('Could not reach the provider'),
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
      const api = PROVIDER_KINDS[kindOf(r.provider?.kind)].label;
      setVerdict({ ok: r.ok, message: r.ok ? `${api} accepted the credentials and the number is still there.` : r.errorMessage });
      refresh();
    },
    onError: fail('Could not check the provider'),
  });

  const connect = useMutation({
    mutationFn: (id: string) => whatsappService.connectWebhooks(id),
    onSuccess: (r) => {
      refresh();
      const kind = kindOf(r.provider?.kind);
      if (kind === WhatsAppProviderKind.QONTAK) {
        setHook(null);
        notifications.show({ title: 'Webhooks connected', message: 'Replies and delivery statuses now come to Panmail.', color: 'green' });
        return;
      }
      setHook({ name: r.provider?.name ?? '', kind, url: r.webhookUrl, verifyToken: r.verifyToken, statusUrl: r.statusUrl });
    },
    onError: fail('Could not connect webhooks'),
  });

  const remove = useMutation({
    mutationFn: (id: string) => whatsappService.deleteProvider(id),
    onSuccess: refresh,
    onError: fail('Could not delete the provider'),
  });

  const providers = data?.providers ?? [];
  const kindForm = form ? KIND_FORM[kindOf(form.kind) as keyof typeof KIND_FORM] : null;
  const open = (f: FormState) => { setVerdict(null); setNumbers([]); setForm(f); };
  const edit = (p: WhatsAppProvider) => {
    open({
      id: p.id, kind: kindOf(p.kind), name: p.name, clientId: p.clientId, clientSecret: '', signingSecret: '',
      channelIntegrationId: p.channelIntegrationId, rateLimitPerMinute: p.rateLimitPerMinute,
    });
    setNumbers([{ channelIntegrationId: p.channelIntegrationId, phoneNumber: p.phoneNumber, accountName: p.accountName, cloud: p.cloud } as WhatsAppNumber]);
  };

  return (
    <Stack>
      <Group justify="space-between">
        <Text c="dimmed" size="sm">
          A WhatsApp Business account, through Qontak, Meta or Twilio, and the number it sends from. Secrets are encrypted at
          rest and never shown again.
        </Text>
        <Button leftSection={<IconPlus size={16} />} onClick={() => open({ ...empty })}>Add WhatsApp number</Button>
      </Group>
      {verdict && (
        <Alert color={verdict.ok ? 'green' : 'red'} withCloseButton onClose={() => setVerdict(null)}>{verdict.message}</Alert>
      )}
      {hook && (
        <Alert color="green" withCloseButton onClose={() => setHook(null)}
          title={`Paste this into ${PROVIDER_KINDS[hook.kind].label} for ${hook.name}`}>
          <Stack gap="sm">
            <Text size="sm">
              {hook.kind === WhatsAppProviderKind.META
                ? 'In your Meta app: WhatsApp → Configuration → Webhook. Enter the callback URL and verify token, then subscribe to messages and message_template_status_update.'
                : 'In Twilio: your WhatsApp sender → Messaging configuration. Set “When a message comes in” to this URL, method POST. Statuses come back on their own.'}
              {' '}This address is shown once; connecting again makes a new one and the old one stops working.
            </Text>
            <Copyable label="Callback URL" value={hook.url} />
            {hook.verifyToken && <Copyable label="Verify token" value={hook.verifyToken} />}
          </Stack>
        </Alert>
      )}
      <Table striped highlightOnHover>
        <Table.Thead>
          <Table.Tr>
            <Table.Th>Name</Table.Th>
            <Table.Th>Provider ID</Table.Th>
            <Table.Th>Number</Table.Th>
            <Table.Th>Replies and statuses</Table.Th>
            <Table.Th>Health</Table.Th>
            <Table.Th />
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {!isLoading && providers.length === 0 && (
            <Table.Tr>
              <Table.Td colSpan={6}>
                <Stack align="center" gap="xs" py="xl">
                  <ThemeIcon variant="light" color="green" size={44} radius="xl"><IconBrandWhatsapp size={22} /></ThemeIcon>
                  <Text fw={700}>No WhatsApp numbers yet</Text>
                  <Text size="sm" c="dimmed" ta="center" maw={420}>
                    Add your Qontak, Meta or Twilio credentials and pick the WhatsApp number to send and receive with.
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
                <Table.Td>
                  <Text size="sm" fw={600}>{p.name}</Text>
                  <Text size="xs" c="dimmed">{PROVIDER_KINDS[kindOf(p.kind)].label}</Text>
                </Table.Td>
                <Table.Td><ProviderIdCell id={p.id} /></Table.Td>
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
                    <Tooltip label={`Check with ${PROVIDER_KINDS[kindOf(p.kind)].label} (sends nothing)`}>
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
        {form && kindForm && (
          <Stack gap="lg">
            {form.id && <ProviderIdField id={form.id} />}
            <TextInput label="Name" description="How this number appears when sending, e.g. the team or brand."
              placeholder="Customer care" required data-autofocus value={form.name}
              onChange={(e) => setForm({ ...form, name: e.currentTarget.value })} />

            <Input.Wrapper label="WhatsApp API"
              description={form.id ? 'It cannot change. Add a new number to use another API.' : 'The service your WhatsApp Business account is on.'}>
              <SegmentedControl fullWidth mt={4} value={String(form.kind)} disabled={!!form.id}
                onChange={(v) => { setNumbers([]); setForm({ ...form, kind: Number(v) as WhatsAppProviderKind, channelIntegrationId: '' }); }}
                data={[WhatsAppProviderKind.QONTAK, WhatsAppProviderKind.META, WhatsAppProviderKind.TWILIO].map((k) => (
                  { value: String(k), label: PROVIDER_KINDS[k].label }))} />
            </Input.Wrapper>

            <Divider />

            <Section title={kindForm.section} hint={kindForm.hint}>
              <TextInput label={kindForm.clientId} required value={form.clientId}
                onChange={(e) => setForm({ ...form, clientId: e.currentTarget.value })} />
              <PasswordInput label={kindForm.secret} required={!form.id}
                description={form.id ? 'The stored one is kept unless you enter a new one.' : undefined}
                value={form.clientSecret} onChange={(e) => setForm({ ...form, clientSecret: e.currentTarget.value })} />
              {kindForm.signing && (
                <PasswordInput label={kindForm.signing} required={!form.id}
                  description={form.id ? 'The stored one is kept unless you enter a new one.' : 'Checks that webhooks really come from Meta.'}
                  value={form.signingSecret} onChange={(e) => setForm({ ...form, signingSecret: e.currentTarget.value })} />
              )}
              {kindForm.lists && (
                <Group justify="flex-end">
                  <Button variant="default" leftSection={<IconSearch size={16} />} loading={discover.isPending}
                    disabled={!form.clientId.trim() || (!form.id && !form.clientSecret.trim())}
                    onClick={() => discover.mutate(form)}>
                    Find WhatsApp numbers
                  </Button>
                </Group>
              )}
            </Section>

            <Divider />

            <Section title="Number" hint="Messages go out from this number, and replies to it arrive in the inbox.">
              {kindForm.lists ? (
                <Select aria-label="WhatsApp number" placeholder={numbers.length ? 'Pick a number' : 'Find the account’s numbers first'}
                  disabled={numbers.length === 0} value={form.channelIntegrationId || null}
                  data={numbers.map((n) => ({ value: n.channelIntegrationId, label: numberLabel(n) }))}
                  onChange={(v) => setForm({ ...form, channelIntegrationId: v ?? '' })} />
              ) : (
                <TextInput label="WhatsApp sender" description="The number as Twilio shows it under WhatsApp senders."
                  placeholder="+14155238886" required value={form.channelIntegrationId}
                  onChange={(e) => setForm({ ...form, channelIntegrationId: e.currentTarget.value })} />
              )}
              <NumberInput label="Rate limit" description="Messages a minute. 0 is 100." min={0} max={6000}
                suffix=" /min" value={form.rateLimitPerMinute}
                onChange={(v) => setForm({ ...form, rateLimitPerMinute: Number(v) || 0 })} />
            </Section>

            <Group justify="flex-end" gap="sm">
              <Button variant="subtle" color="gray" onClick={() => setForm(null)}>Cancel</Button>
              <Button loading={save.isPending}
                disabled={!canSave(form)}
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
