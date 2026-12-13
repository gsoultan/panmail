import React, { useEffect, useMemo, useState } from 'react';
import {
  Alert, Anchor, Badge, Box, Button, Card, CloseButton, Grid, Group, Paper, ScrollArea, Stack, Text, Textarea, TextInput,
  ThemeIcon, UnstyledButton,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import { IconClockHour4, IconMessages, IconSearch, IconSend, IconTemplate } from '@tabler/icons-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { timestampDate } from '@bufbuild/protobuf/wkt';
import { WhatsAppDirection, WhatsAppOutcome, type WhatsAppConversation } from '../../../api/panmail/v1/whatsapp_pb';
import { whatsappService } from '../services/whatsapp';
import { OUTCOMES, STATUSES, formatTime, windowLeft } from '../labels';
import { ProviderSelect } from './ProviderSelect';

const MAX_REPLY = 4096;

/** Who a template goes to when the Inbox hands over to the Send tab. */
export interface TemplateTarget {
  providerId: string | null;
  number: string;
  name: string;
}

/** A query that is a phone number opens that number's history; anything else
 *  searches the messages. */
const asNumber = (q: string): string | null => {
  const digits = q.replace(/[+\s\-().]/g, '');
  return /^\d{8,15}$/.test(digits) ? digits : null;
};

/** One customer row of the left column: a conversation, or a search hit. */
const Row: React.FC<{
  active: boolean; title: string; number: string; preview: string; at: string; unread?: number; onClick: () => void;
}> = ({ active, title, number, preview, at, unread = 0, onClick }) => (
  <UnstyledButton w="100%" px="md" py="sm" onClick={onClick}
    bg={active ? 'light-dark(var(--mantine-color-green-0), var(--mantine-color-dark-6))' : undefined}
    style={{ borderBottom: '1px solid var(--mantine-color-default-border)' }}>
    <Group justify="space-between" wrap="nowrap" gap="xs">
      <Text fw={unread > 0 ? 700 : 600} size="sm" truncate>{title}</Text>
      {unread > 0 && <Badge size="sm" color="green" circle>{unread}</Badge>}
    </Group>
    {title !== number && <Text size="xs" c="dimmed" ff="monospace">{number}</Text>}
    <Text size="xs" c="dimmed" truncate>{preview}</Text>
    <Text size="xs" c="dimmed">{at}</Text>
  </UnstyledButton>
);

/** Every conversation of a number of yours, and each customer's whole history
 *  with you: their messages, your replies and every template sent, readable
 *  after WhatsApp's 24-hour window closes. Inside the window a reply can be
 *  written here; outside it only a template can be sent. */
export const InboxPanel: React.FC<{ onSendTemplate?: (to: TemplateTarget) => void }> = ({ onSendTemplate }) => {
  const qc = useQueryClient();
  const [providerId, setProviderId] = useState<string | null>(null);
  const [query, setQuery] = useState('');
  const [submitted, setSubmitted] = useState('');
  const [number, setNumber] = useState<string | null>(null);
  const [historyQuery, setHistoryQuery] = useState('');
  const [historySubmitted, setHistorySubmitted] = useState('');
  const [text, setText] = useState('');

  const providers = useQuery({ queryKey: ['whatsapp-providers'], queryFn: () => whatsappService.listProviders() });
  const providerName = useMemo(() => {
    const names = new Map((providers.data?.providers ?? []).map((p) => [p.id, p.name || p.phoneNumber]));
    return (id: string) => names.get(id) ?? '';
  }, [providers.data]);
  const searching = submitted !== '' && asNumber(submitted) === null;

  const conversations = useQuery({
    queryKey: ['whatsapp-conversations', providerId ?? ''],
    queryFn: () => whatsappService.listConversations(providerId ?? '', ''),
    refetchInterval: 15_000,
    enabled: !searching,
  });
  const search = useQuery({
    queryKey: ['whatsapp-search', providerId ?? '', submitted],
    queryFn: () => whatsappService.search(providerId ?? '', submitted),
    enabled: searching,
  });
  const history = useQuery({
    queryKey: ['whatsapp-history', providerId ?? '', number, historySubmitted],
    queryFn: () => whatsappService.history(providerId ?? '', number!, historySubmitted),
    enabled: !!number,
    refetchInterval: 10_000,
  });

  const convs = history.data?.conversations ?? [];
  // The conversation a reply goes into: the newest one whose window is open.
  const open: WhatsAppConversation | undefined = [...convs]
    .filter((c) => c.windowOpen)
    .sort((a, b) => Number((b.lastMessageAt?.seconds ?? 0n) - (a.lastMessageAt?.seconds ?? 0n)))[0];
  const unread = convs.filter((c) => c.unread > 0).map((c) => c.id).join(',');

  const markRead = useMutation({
    mutationFn: (ids: string[]) => Promise.all(ids.map((id) => whatsappService.markRead(id))),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['whatsapp-conversations'] }),
  });
  useEffect(() => {
    if (unread) markRead.mutate(unread.split(','));
    // Only a newly opened or newly unread number triggers it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [unread]);

  const reply = useMutation({
    mutationFn: () => whatsappService.reply({ conversationId: open!.id, type: 'text', text: text.trim() }),
    onSuccess: () => {
      setText('');
      qc.invalidateQueries({ queryKey: ['whatsapp-history'] });
      qc.invalidateQueries({ queryKey: ['whatsapp-conversations'] });
    },
    onError: (e: Error) => notifications.show({ title: 'Not sent', message: e.message, color: 'red' }),
  });

  const openNumber = (n: string) => {
    setNumber(n);
    setHistoryQuery('');
    setHistorySubmitted('');
  };
  const submit = () => {
    const q = query.trim();
    setSubmitted(q);
    const n = asNumber(q);
    if (n) openNumber(n);
  };

  const list = conversations.data?.conversations ?? [];
  const hits = search.data?.hits ?? [];
  // Oldest first, so the thread reads top to bottom.
  const items = [...(history.data?.items ?? [])].reverse();
  const name = history.data?.customerName || '';

  return (
    <Stack>
      <Group align="flex-end">
        <ProviderSelect value={providerId} onChange={(v) => setProviderId(v)} allowAll label="Your number" />
        <TextInput label="Search" placeholder="Words of a message, a name or a number" w={320}
          leftSection={<IconSearch size={14} />}
          rightSection={submitted ? <CloseButton size="sm" aria-label="Clear search" onClick={() => { setQuery(''); setSubmitted(''); }} /> : null}
          value={query} onChange={(e) => setQuery(e.currentTarget.value)}
          onKeyDown={(e) => { if (e.key === 'Enter') submit(); }} />
      </Group>
      <Grid>
        <Grid.Col span={{ base: 12, md: 4 }}>
          <Card withBorder radius="md" padding={0}>
            <ScrollArea h={600}>
              {searching && (
                <Text size="xs" c="dimmed" px="md" py="xs" style={{ borderBottom: '1px solid var(--mantine-color-default-border)' }}>
                  {search.isLoading ? 'Searching…' : `${hits.length} message(s) match “${submitted}”`}
                </Text>
              )}
              {searching && hits.map((h) => (
                <Row key={h.message!.id} active={h.conversation!.customerNumber === number}
                  title={h.conversation!.customerName || h.conversation!.customerNumber}
                  number={h.conversation!.customerNumber} preview={h.message!.text || h.message!.type}
                  at={formatTime(h.message!.createdAt)} onClick={() => openNumber(h.conversation!.customerNumber)} />
              ))}
              {!searching && list.length === 0 && (
                <Stack align="center" gap="xs" py="xl" px="md">
                  <ThemeIcon variant="light" color="green" size={44} radius="xl"><IconMessages size={22} /></ThemeIcon>
                  <Text fw={700}>{conversations.isLoading ? 'Loading…' : 'No conversations yet'}</Text>
                  <Text size="sm" c="dimmed" ta="center">
                    Messages customers send to your WhatsApp number appear here once its webhooks are connected.
                    Search a number to see the templates sent to it.
                  </Text>
                </Stack>
              )}
              {!searching && list.map((c) => (
                <Row key={c.id} active={c.customerNumber === number} title={c.customerName || c.customerNumber}
                  number={c.customerNumber} preview={c.lastPreview} at={formatTime(c.lastMessageAt)} unread={c.unread}
                  onClick={() => openNumber(c.customerNumber)} />
              ))}
            </ScrollArea>
          </Card>
        </Grid.Col>
        <Grid.Col span={{ base: 12, md: 8 }}>
          <Card withBorder radius="md" h="100%">
            {!number && <Text c="dimmed" ta="center" py="xl">Pick a customer, or search a number, to see the whole history.</Text>}
            {number && (
              <Stack gap="sm">
                <Group justify="space-between" align="flex-start">
                  <div>
                    <Text fw={700}>{name || number}</Text>
                    <Text size="xs" c="dimmed" ff="monospace">{number}</Text>
                  </div>
                  <Group gap="xs">
                    <TextInput size="xs" placeholder="Search this history" w={200} leftSection={<IconSearch size={12} />}
                      value={historyQuery} onChange={(e) => setHistoryQuery(e.currentTarget.value)}
                      onKeyDown={(e) => { if (e.key === 'Enter') setHistorySubmitted(historyQuery.trim()); }} />
                    <Badge variant="light" color={open ? 'green' : 'gray'} leftSection={<IconClockHour4 size={12} />}>
                      {open ? windowLeft(open.windowClosesAt) : 'Window closed'}
                    </Badge>
                  </Group>
                </Group>
                <ScrollArea h={400}>
                  <Stack gap="xs" pr="sm">
                    {items.length === 0 && (
                      <Text c="dimmed" ta="center" py="xl" size="sm">
                        {history.isLoading ? 'Loading…' : historySubmitted ? 'Nothing in this history matches.' : 'Nothing exchanged with this number yet.'}
                      </Text>
                    )}
                    {items.map((m) => {
                      const out = m.direction === WhatsAppDirection.OUTBOUND;
                      const failed = m.outcome === WhatsAppOutcome.FAILED || !!m.errorMessage;
                      return (
                        <Box key={m.id} style={{ alignSelf: out ? 'flex-end' : 'flex-start', maxWidth: '75%' }}>
                          <Paper radius="md" px="sm" py={6} withBorder={!out}
                            bg={out ? 'light-dark(var(--mantine-color-green-1), var(--mantine-color-green-9))' : undefined}>
                            {m.type === 'template' && (
                              <Group gap={4} mb={2}>
                                <IconTemplate size={12} />
                                <Text size="xs" fw={700}>Template · {m.templateName}</Text>
                              </Group>
                            )}
                            {m.text && <Text size="sm" style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>{m.text}</Text>}
                            {m.mediaUrl && (
                              <Anchor href={m.mediaUrl} target="_blank" rel="noopener noreferrer" size="sm">Open {m.type}</Anchor>
                            )}
                          </Paper>
                          <Text size="xs" c={failed ? 'red' : 'dimmed'} ta={out ? 'right' : 'left'}>
                            {m.createdAt ? timestampDate(m.createdAt).toLocaleString() : ''}
                            {!providerId && providerName(m.providerId) ? ` · ${providerName(m.providerId)}` : ''}
                            {out && m.status ? ` · ${STATUSES[m.status].label}` : ''}
                            {out && !m.status && m.outcome ? ` · ${OUTCOMES[m.outcome].label}` : ''}
                            {m.errorMessage ? ` · ${m.errorMessage}` : ''}
                          </Text>
                        </Box>
                      );
                    })}
                  </Stack>
                </ScrollArea>
                {open ? (
                  <Stack gap="xs">
                    <Textarea aria-label="Reply" placeholder="Write a reply" autosize minRows={2} maxRows={6}
                      maxLength={MAX_REPLY} value={text} onChange={(e) => setText(e.currentTarget.value)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' && (e.metaKey || e.ctrlKey) && text.trim()) reply.mutate();
                      }} />
                    <Group justify="space-between">
                      <Text size="xs" c="dimmed">
                        Ctrl or ⌘ + Enter sends{!providerId && providerName(open.providerId) ? `, from ${providerName(open.providerId)}` : ''}.
                      </Text>
                      <Group gap="xs">
                        {onSendTemplate && (
                          <Button variant="default" leftSection={<IconTemplate size={16} />}
                            onClick={() => onSendTemplate({ providerId: providerId ?? open.providerId, number, name })}>
                            Send a template
                          </Button>
                        )}
                        <Button leftSection={<IconSend size={16} />} disabled={!text.trim()} loading={reply.isPending}
                          onClick={() => reply.mutate()}>
                          Reply
                        </Button>
                      </Group>
                    </Group>
                  </Stack>
                ) : (
                  <Alert color="gray" title={convs.length ? 'The 24-hour window is closed' : 'This customer has not written to you'}>
                    <Stack gap="xs" align="flex-start">
                      <Text size="sm">
                        WhatsApp lets a business write freely only within 24 hours of the customer’s last message. Send an approved template to reach them; their answer opens a new window.
                      </Text>
                      {onSendTemplate && (
                        <Button size="xs" variant="light" leftSection={<IconTemplate size={14} />}
                          onClick={() => onSendTemplate({ providerId: providerId ?? convs[0]?.providerId ?? null, number, name })}>
                          Send a template to {name || number}
                        </Button>
                      )}
                    </Stack>
                  </Alert>
                )}
              </Stack>
            )}
          </Card>
        </Grid.Col>
      </Grid>
    </Stack>
  );
};
