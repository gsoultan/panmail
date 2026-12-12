import React, { useEffect, useState } from 'react';
import {
  Alert, Anchor, Badge, Box, Button, Card, Grid, Group, Paper, ScrollArea, Stack, Text, Textarea, TextInput, ThemeIcon,
  UnstyledButton,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import { IconClockHour4, IconMessages, IconSearch, IconSend } from '@tabler/icons-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { WhatsAppDirection } from '../../../api/panmail/v1/whatsapp_pb';
import { whatsappService } from '../services/whatsapp';
import { STATUSES, formatTime, windowLeft } from '../labels';
import { ProviderSelect } from './ProviderSelect';

const MAX_REPLY = 4096;

/** Conversations with customers who wrote to a number, and replies within
 *  WhatsApp's 24-hour window. Outside it only a template can be sent. */
export const InboxPanel: React.FC<{ onSendTemplate?: () => void }> = ({ onSendTemplate }) => {
  const qc = useQueryClient();
  const [providerId, setProviderId] = useState<string | null>(null);
  const [query, setQuery] = useState('');
  const [submitted, setSubmitted] = useState('');
  const [openId, setOpenId] = useState<string | null>(null);
  const [text, setText] = useState('');

  const conversations = useQuery({
    queryKey: ['whatsapp-conversations', providerId ?? '', submitted],
    queryFn: () => whatsappService.listConversations(providerId ?? '', submitted),
    refetchInterval: 15_000,
  });
  const chat = useQuery({
    queryKey: ['whatsapp-chat', openId],
    queryFn: () => whatsappService.listChat(openId!),
    enabled: !!openId,
    refetchInterval: 10_000,
  });

  const markRead = useMutation({
    mutationFn: (id: string) => whatsappService.markRead(id),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['whatsapp-conversations'] }),
  });
  const unread = conversations.data?.conversations.find((c) => c.id === openId)?.unread ?? 0;
  useEffect(() => {
    if (openId && unread > 0) markRead.mutate(openId);
    // markRead is stable enough; only a newly opened or newly unread thread triggers it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [openId, unread]);

  const reply = useMutation({
    mutationFn: () => whatsappService.reply({ conversationId: openId!, type: 'text', text: text.trim() }),
    onSuccess: () => {
      setText('');
      qc.invalidateQueries({ queryKey: ['whatsapp-chat', openId] });
      qc.invalidateQueries({ queryKey: ['whatsapp-conversations'] });
    },
    onError: (e: Error) => notifications.show({ title: 'Not sent', message: e.message, color: 'red' }),
  });

  const list = conversations.data?.conversations ?? [];
  const conv = chat.data?.conversation;
  // Oldest first, so the thread reads top to bottom.
  const messages = [...(chat.data?.messages ?? [])].reverse();

  return (
    <Stack>
      <Group align="flex-end">
        <ProviderSelect value={providerId} onChange={(v) => { setProviderId(v); setOpenId(null); }} allowAll />
        <TextInput label="Search" placeholder="Name or number" w={260} leftSection={<IconSearch size={14} />}
          value={query} onChange={(e) => setQuery(e.currentTarget.value)}
          onKeyDown={(e) => { if (e.key === 'Enter') setSubmitted(query.trim()); }} />
      </Group>
      <Grid>
        <Grid.Col span={{ base: 12, md: 4 }}>
          <Card withBorder radius="md" padding={0}>
            <ScrollArea h={560}>
              {list.length === 0 && (
                <Stack align="center" gap="xs" py="xl" px="md">
                  <ThemeIcon variant="light" color="green" size={44} radius="xl"><IconMessages size={22} /></ThemeIcon>
                  <Text fw={700}>{conversations.isLoading ? 'Loading…' : 'No conversations yet'}</Text>
                  <Text size="sm" c="dimmed" ta="center">
                    Messages customers send to your WhatsApp number appear here once its webhooks are connected.
                  </Text>
                </Stack>
              )}
              {list.map((c) => (
                <UnstyledButton key={c.id} w="100%" px="md" py="sm" onClick={() => setOpenId(c.id)}
                  bg={c.id === openId ? 'light-dark(var(--mantine-color-green-0), var(--mantine-color-dark-6))' : undefined}
                  style={{ borderBottom: '1px solid var(--mantine-color-default-border)' }}>
                  <Group justify="space-between" wrap="nowrap" gap="xs">
                    <Text fw={c.unread > 0 ? 700 : 600} size="sm" truncate>{c.customerName || c.customerNumber}</Text>
                    {c.unread > 0 && <Badge size="sm" color="green" circle>{c.unread}</Badge>}
                  </Group>
                  <Text size="xs" c="dimmed" truncate>{c.lastPreview}</Text>
                  <Text size="xs" c="dimmed">{formatTime(c.lastMessageAt)}</Text>
                </UnstyledButton>
              ))}
            </ScrollArea>
          </Card>
        </Grid.Col>
        <Grid.Col span={{ base: 12, md: 8 }}>
          <Card withBorder radius="md" h="100%">
            {!openId && <Text c="dimmed" ta="center" py="xl">Pick a conversation to read and reply.</Text>}
            {openId && conv && (
              <Stack gap="sm">
                <Group justify="space-between">
                  <div>
                    <Text fw={700}>{conv.customerName || conv.customerNumber}</Text>
                    <Text size="xs" c="dimmed" ff="monospace">{conv.customerNumber}</Text>
                  </div>
                  <Badge variant="light" color={conv.windowOpen ? 'green' : 'gray'} leftSection={<IconClockHour4 size={12} />}>
                    {conv.windowOpen ? windowLeft(conv.windowClosesAt) : 'Window closed'}
                  </Badge>
                </Group>
                <ScrollArea h={380}>
                  <Stack gap="xs" pr="sm">
                    {messages.map((m) => {
                      const out = m.direction === WhatsAppDirection.OUTBOUND;
                      return (
                        <Box key={m.id} style={{ alignSelf: out ? 'flex-end' : 'flex-start', maxWidth: '75%' }}>
                          <Paper radius="md" px="sm" py={6} withBorder={!out}
                            bg={out ? 'light-dark(var(--mantine-color-green-1), var(--mantine-color-green-9))' : undefined}>
                            {m.text && <Text size="sm" style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>{m.text}</Text>}
                            {m.mediaUrl && (
                              <Anchor href={m.mediaUrl} target="_blank" rel="noopener noreferrer" size="sm">Open {m.type}</Anchor>
                            )}
                          </Paper>
                          <Text size="xs" c="dimmed" ta={out ? 'right' : 'left'}>
                            {formatTime(m.createdAt)}
                            {out && m.status ? ` · ${STATUSES[m.status].label}` : ''}
                            {m.errorMessage ? ` · ${m.errorMessage}` : ''}
                          </Text>
                        </Box>
                      );
                    })}
                  </Stack>
                </ScrollArea>
                {conv.windowOpen ? (
                  <Stack gap="xs">
                    <Textarea aria-label="Reply" placeholder="Write a reply" autosize minRows={2} maxRows={6}
                      maxLength={MAX_REPLY} value={text} onChange={(e) => setText(e.currentTarget.value)}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' && (e.metaKey || e.ctrlKey) && text.trim()) reply.mutate();
                      }} />
                    <Group justify="space-between">
                      <Text size="xs" c="dimmed">Ctrl or ⌘ + Enter sends.</Text>
                      <Button leftSection={<IconSend size={16} />} disabled={!text.trim()} loading={reply.isPending}
                        onClick={() => reply.mutate()}>
                        Reply
                      </Button>
                    </Group>
                  </Stack>
                ) : (
                  <Alert color="gray" title="The 24-hour window is closed">
                    <Stack gap="xs" align="flex-start">
                      <Text size="sm">
                        WhatsApp lets a business reply freely only within 24 hours of the customer’s last message. Send an approved template to start again.
                      </Text>
                      {onSendTemplate && <Button size="xs" variant="light" onClick={onSendTemplate}>Send a template</Button>}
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
