import React, { useState } from 'react';
import {
  ActionIcon, Alert, Anchor, Badge, Button, Group, List, Modal, NumberInput, PasswordInput, Stack, Table, Text, TextInput,
  ThemeIcon, Tooltip,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import {
  IconBrandTelegram, IconEdit, IconPlugConnected, IconPlugConnectedX, IconPlus, IconTrash, IconWebhook,
} from '@tabler/icons-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { TelegramBotHealth, type TelegramBot } from '../../../api/panmail/v1/telegram_pb';
import { telegramService } from '../services/telegram';
import { formatTime } from '../labels';
import { ProviderIdCell, ProviderIdField } from '../../../lib/ProviderId';

interface FormState {
  id?: string;
  name: string;
  token: string;
  rateLimitPerSecond: number;
}

const empty: FormState = { name: '', token: '', rateLimitPerSecond: 0 };

const TOKEN = /^\d{3,20}:[A-Za-z0-9_-]{30,100}$/;

/** Bots, their tokens and whether Telegram sends them their updates. */
export const BotsPanel: React.FC = () => {
  const qc = useQueryClient();
  const { data, isLoading } = useQuery({ queryKey: ['telegram-bots'], queryFn: () => telegramService.listBots() });
  const [form, setForm] = useState<FormState | null>(null);
  const [verdict, setVerdict] = useState<{ ok: boolean; message: string } | null>(null);

  const fail = (title: string) => (e: Error) => notifications.show({ title, message: e.message, color: 'red' });
  const refresh = () => qc.invalidateQueries({ queryKey: ['telegram-bots'] });

  const save = useMutation({
    mutationFn: async (f: FormState) => {
      const bot = { id: f.id ?? '', name: f.name.trim(), token: f.token.trim(), rateLimitPerSecond: f.rateLimitPerSecond };
      return f.id ? (await telegramService.updateBot(bot)).bot : (await telegramService.createBot(bot)).bot;
    },
    onSuccess: (b) => {
      refresh();
      notifications.show({ title: 'Saved', message: `@${b?.username} is ready to send.`, color: 'green' });
      setForm(null);
    },
    onError: fail('Could not save the bot'),
  });

  const verify = useMutation({
    mutationFn: (id: string) => telegramService.verifyBot(id),
    onSuccess: (r) => { setVerdict({ ok: r.ok, message: r.errorMessage }); refresh(); },
    onError: fail('Could not check the bot'),
  });

  const connect = useMutation({
    mutationFn: (id: string) => telegramService.connectWebhook(id),
    onSuccess: (r) => {
      refresh();
      notifications.show({
        title: 'Webhook connected',
        message: `Messages to @${r.bot?.username} now come to the inbox.`,
        color: 'green',
      });
    },
    onError: fail('Could not connect the webhook'),
  });

  const disconnect = useMutation({
    mutationFn: (id: string) => telegramService.disconnectWebhook(id),
    onSuccess: refresh,
    onError: fail('Could not disconnect the webhook'),
  });

  const remove = useMutation({
    mutationFn: (id: string) => telegramService.deleteBot(id),
    onSuccess: refresh,
    onError: fail('Could not delete the bot'),
  });

  const bots = data?.bots ?? [];
  const open = (f: FormState) => { setVerdict(null); setForm(f); };
  const edit = (b: TelegramBot) => open({ id: b.id, name: b.name, token: '', rateLimitPerSecond: b.rateLimitPerSecond });
  const tokenOK = form ? (form.id && !form.token.trim()) || TOKEN.test(form.token.trim()) : false;

  return (
    <Stack>
      <Group justify="space-between">
        <Text c="dimmed" size="sm">
          A Telegram bot made with @BotFather. Its token is encrypted at rest and never shown again.
        </Text>
        <Button leftSection={<IconPlus size={16} />} onClick={() => open({ ...empty })}>Add bot</Button>
      </Group>
      {verdict && (
        <Alert color={verdict.ok ? 'green' : 'red'} withCloseButton onClose={() => setVerdict(null)}>{verdict.message}</Alert>
      )}
      <Table striped highlightOnHover>
        <Table.Thead>
          <Table.Tr>
            <Table.Th>Name</Table.Th>
            <Table.Th>Bot ID</Table.Th>
            <Table.Th>Bot</Table.Th>
            <Table.Th>Incoming messages</Table.Th>
            <Table.Th>Health</Table.Th>
            <Table.Th />
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {!isLoading && bots.length === 0 && (
            <Table.Tr>
              <Table.Td colSpan={6}>
                <Stack align="center" gap="xs" py="xl">
                  <ThemeIcon variant="light" color="cyan" size={44} radius="xl"><IconBrandTelegram size={22} /></ThemeIcon>
                  <Text fw={700}>No Telegram bots yet</Text>
                  <Text size="sm" c="dimmed" ta="center" maw={440}>
                    Make a bot with @BotFather in Telegram, then paste its token here to send and receive messages.
                  </Text>
                  <Button size="xs" mt="xs" leftSection={<IconPlus size={14} />} onClick={() => open({ ...empty })}>Add bot</Button>
                </Stack>
              </Table.Td>
            </Table.Tr>
          )}
          {bots.map((b) => {
            const healthy = b.health !== TelegramBotHealth.UNHEALTHY;
            return (
              <Table.Tr key={b.id}>
                <Table.Td>
                  <Text size="sm" fw={600}>{b.name}</Text>
                  <Text size="xs" c="dimmed">{b.rateLimitPerSecond || 25} messages a second</Text>
                </Table.Td>
                <Table.Td><ProviderIdCell id={b.id} label="bot ID" /></Table.Td>
                <Table.Td>
                  <Anchor size="sm" href={`https://t.me/${b.username}`} target="_blank" rel="noopener noreferrer">@{b.username}</Anchor>
                  <Text size="xs" c="dimmed">
                    {b.firstName}{b.canJoinGroups ? ' · joins groups' : ''}{b.canReadAllGroupMessages ? ' · reads all group messages' : ''}
                  </Text>
                </Table.Td>
                <Table.Td>
                  {b.webhookConnected ? (
                    <Tooltip label={`Connected ${formatTime(b.webhookConnectedAt)} to ${b.webhookBaseUrl}`}>
                      <Badge color="green" variant="light">Connected</Badge>
                    </Tooltip>
                  ) : (
                    <Button size="xs" variant="light" leftSection={<IconWebhook size={14} />}
                      loading={connect.isPending && connect.variables === b.id} onClick={() => connect.mutate(b.id)}>
                      Connect
                    </Button>
                  )}
                </Table.Td>
                <Table.Td>
                  <Tooltip label={b.healthNote || `Since ${formatTime(b.healthSince)}`} disabled={!b.healthNote && healthy}>
                    <Badge color={healthy ? 'green' : 'red'} variant="light">{healthy ? 'Healthy' : 'Paused'}</Badge>
                  </Tooltip>
                </Table.Td>
                <Table.Td>
                  <Group gap={4} justify="flex-end" wrap="nowrap">
                    <Tooltip label="Check with Telegram (sends nothing)">
                      <ActionIcon variant="subtle" aria-label="Check" loading={verify.isPending && verify.variables === b.id}
                        onClick={() => verify.mutate(b.id)}>
                        <IconPlugConnected size={16} />
                      </ActionIcon>
                    </Tooltip>
                    {b.webhookConnected && (
                      <Tooltip label="Stop receiving messages">
                        <ActionIcon variant="subtle" aria-label="Disconnect webhook"
                          onClick={() => { if (window.confirm(`Stop receiving messages for @${b.username}?`)) disconnect.mutate(b.id); }}>
                          <IconPlugConnectedX size={16} />
                        </ActionIcon>
                      </Tooltip>
                    )}
                    <ActionIcon variant="subtle" aria-label="Edit" onClick={() => edit(b)}><IconEdit size={16} /></ActionIcon>
                    <ActionIcon variant="subtle" color="red" aria-label="Delete"
                      onClick={() => { if (window.confirm(`Delete ${b.name}? Its inbox goes with it, and queued messages fail.`)) remove.mutate(b.id); }}>
                      <IconTrash size={16} />
                    </ActionIcon>
                  </Group>
                </Table.Td>
              </Table.Tr>
            );
          })}
        </Table.Tbody>
      </Table>

      <Modal opened={form !== null} onClose={() => setForm(null)} title={form?.id ? 'Edit bot' : 'Add a Telegram bot'} size="lg">
        {form && (
          <Stack gap="lg">
            {form.id && (
              <ProviderIdField id={form.id} label="Bot ID" description="Pass this as bot_id when sending through the API or SDK." />
            )}
            {!form.id && (
              <Alert variant="light" color="cyan" title="Make a bot in Telegram">
                <List size="sm" type="ordered" spacing={2}>
                  <List.Item>Open <Anchor href="https://t.me/BotFather" target="_blank" rel="noopener noreferrer">@BotFather</Anchor> and send /newbot.</List.Item>
                  <List.Item>Pick a name and a username ending in “bot”.</List.Item>
                  <List.Item>Copy the token it gives you and paste it below.</List.Item>
                </List>
              </Alert>
            )}
            <TextInput label="Name" description="How this bot appears in Panmail, e.g. the team or brand."
              placeholder="Order updates" required data-autofocus value={form.name}
              onChange={(e) => setForm({ ...form, name: e.currentTarget.value })} />
            <PasswordInput label="Bot token" required={!form.id} placeholder="123456789:AAE…"
              description={form.id ? 'The stored one is kept unless you paste a new one, such as after /revoke.' : 'Panmail checks it with Telegram before saving.'}
              error={form.token.trim() && !TOKEN.test(form.token.trim()) ? 'This does not look like a bot token.' : null}
              value={form.token} onChange={(e) => setForm({ ...form, token: e.currentTarget.value })} />
            <NumberInput label="Rate limit" description="Messages a second to different chats. 0 is 25, under Telegram’s limit of about 30."
              min={0} max={1000} suffix=" /s" value={form.rateLimitPerSecond}
              onChange={(v) => setForm({ ...form, rateLimitPerSecond: Number(v) || 0 })} />
            <Group justify="flex-end" gap="sm">
              <Button variant="subtle" color="gray" onClick={() => setForm(null)}>Cancel</Button>
              <Button loading={save.isPending} disabled={!form.name.trim() || !tokenOK} onClick={() => save.mutate(form)}>
                {form.id ? 'Save changes' : 'Add bot'}
              </Button>
            </Group>
          </Stack>
        )}
      </Modal>
    </Stack>
  );
};
