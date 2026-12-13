import React, { useEffect, useState } from 'react';
import {
  ActionIcon, Alert, Badge, Box, Button, Card, CloseButton, FileButton, Grid, Group, Paper, ScrollArea, Stack, Text,
  Textarea, TextInput, ThemeIcon, Tooltip, UnstyledButton,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import {
  IconArrowBackUp, IconDownload, IconHandFinger, IconMessages, IconPaperclip, IconSearch, IconSend, IconX,
} from '@tabler/icons-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  TelegramDirection, TelegramMediaType, TelegramOutcome, type TelegramChatMessage,
} from '../../../api/panmail/v1/telegram_pb';
import { telegramService } from '../services/telegram';
import { CHAT_TYPES, MAX_TEXT, MAX_UPLOAD, OUTCOMES, chatLabel, formatBytes, formatTime, mediaLabel } from '../labels';
import { BotSelect } from './BotSelect';

/** Who a send goes to when the Inbox hands over to the Send tab. */
export interface ChatTarget {
  botId: string | null;
  chatId: string;
  name: string;
}

/** One chat of the left column: a conversation, or a search hit. */
const Row: React.FC<{
  active: boolean; title: string; sub: string; preview: string; at: string; unread?: number; blocked?: boolean;
  onClick: () => void;
}> = ({ active, title, sub, preview, at, unread = 0, blocked, onClick }) => (
  <UnstyledButton w="100%" px="md" py="sm" onClick={onClick}
    bg={active ? 'light-dark(var(--mantine-color-cyan-0), var(--mantine-color-dark-6))' : undefined}
    style={{ borderBottom: '1px solid var(--mantine-color-default-border)' }}>
    <Group justify="space-between" wrap="nowrap" gap="xs">
      <Text fw={unread > 0 ? 700 : 600} size="sm" truncate>{title}</Text>
      {unread > 0 && <Badge size="sm" color="cyan" circle>{unread}</Badge>}
      {blocked && <Badge size="xs" color="red" variant="light">Blocked</Badge>}
    </Group>
    <Text size="xs" c="dimmed">{sub}</Text>
    <Text size="xs" c="dimmed" truncate>{preview}</Text>
    <Text size="xs" c="dimmed">{at}</Text>
  </UnstyledButton>
);

const saveFile = (name: string, type: string, content: Uint8Array) => {
  const url = URL.createObjectURL(new Blob([content as BlobPart], { type }));
  const a = document.createElement('a');
  a.href = url;
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
};

const Bubble: React.FC<{ m: TelegramChatMessage; onReply: () => void; onDownload: () => void; downloading: boolean }> = ({
  m, onReply, onDownload, downloading,
}) => {
  const out = m.direction === TelegramDirection.OUTBOUND;
  const failed = m.outcome === TelegramOutcome.FAILED || !!m.errorMessage;
  return (
    <Box style={{ alignSelf: out ? 'flex-end' : 'flex-start', maxWidth: '75%' }}>
      <Paper radius="md" px="sm" py={6} withBorder={!out}
        bg={out ? 'light-dark(var(--mantine-color-cyan-1), var(--mantine-color-cyan-9))' : undefined}>
        {!out && m.senderName && <Text size="xs" fw={700} c="cyan">{m.senderName}{m.senderUsername ? ` · @${m.senderUsername}` : ''}</Text>}
        {m.replyToMessageId > 0n && m.type !== 'callback' && <Text size="xs" c="dimmed">↪ in reply to #{m.replyToMessageId.toString()}</Text>}
        {m.type === 'callback' ? (
          <Group gap={4}>
            <IconHandFinger size={14} />
            <Text size="sm">Pressed a button: <Text span ff="monospace" size="sm">{m.text}</Text></Text>
          </Group>
        ) : (
          <>
            {m.hasFile && (
              <Group gap={6} wrap="nowrap" mb={m.text ? 4 : 0}>
                <Text size="sm" fw={600} truncate>{m.fileName || mediaLabel(m.type)}</Text>
                {m.fileSize > 0n && <Text size="xs" c="dimmed">{formatBytes(m.fileSize)}</Text>}
                <Tooltip label="Download">
                  <ActionIcon size="sm" variant="subtle" aria-label="Download file" loading={downloading} onClick={onDownload}>
                    <IconDownload size={14} />
                  </ActionIcon>
                </Tooltip>
              </Group>
            )}
            {m.text && <Text size="sm" style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>{m.text}</Text>}
            {!m.text && !m.hasFile && <Text size="sm" c="dimmed">[{mediaLabel(m.type)}]</Text>}
          </>
        )}
      </Paper>
      <Group gap={4} justify={out ? 'flex-end' : 'flex-start'}>
        <Text size="xs" c={failed ? 'red' : 'dimmed'}>
          {formatTime(m.createdAt)}
          {m.edited ? ' · edited' : ''}
          {out && m.outcome ? ` · ${OUTCOMES[m.outcome].label}` : ''}
          {m.errorMessage ? ` · ${m.errorMessage}` : ''}
        </Text>
        {m.telegramMessageId > 0n && (
          <Tooltip label="Reply to this message">
            <ActionIcon size="xs" variant="subtle" color="gray" aria-label="Reply to this message" onClick={onReply}>
              <IconArrowBackUp size={12} />
            </ActionIcon>
          </Tooltip>
        )}
      </Group>
    </Box>
  );
};

/** Every chat of a bot, and each chat's whole history: what people wrote, the
 *  buttons they pressed, your sends and your replies. */
export const InboxPanel: React.FC<{ onSendTo?: (to: ChatTarget) => void }> = ({ onSendTo }) => {
  const qc = useQueryClient();
  const [botId, setBotId] = useState<string | null>(null);
  const [query, setQuery] = useState('');
  const [submitted, setSubmitted] = useState('');
  const [conversationId, setConversationId] = useState<string | null>(null);
  const [historyQuery, setHistoryQuery] = useState('');
  const [historySubmitted, setHistorySubmitted] = useState('');
  const [text, setText] = useState('');
  const [file, setFile] = useState<File | null>(null);
  const [replyTo, setReplyTo] = useState<TelegramChatMessage | null>(null);

  const conversations = useQuery({
    queryKey: ['telegram-conversations', botId ?? ''],
    queryFn: () => telegramService.listConversations(botId ?? '', ''),
    refetchInterval: 15_000,
    enabled: !submitted,
  });
  const search = useQuery({
    queryKey: ['telegram-search', botId ?? '', submitted],
    queryFn: () => telegramService.search(botId ?? '', submitted),
    enabled: !!submitted,
  });
  const chat = useQuery({
    queryKey: ['telegram-chat', conversationId, historySubmitted],
    queryFn: () => telegramService.listChat(conversationId!, historySubmitted),
    enabled: !!conversationId,
    refetchInterval: 10_000,
  });

  const conv = chat.data?.conversation;
  const markRead = useMutation({
    mutationFn: (id: string) => telegramService.markRead(id),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['telegram-conversations'] }),
  });
  useEffect(() => {
    if (conv && conv.unread > 0) markRead.mutate(conv.id);
    // Only a newly opened or newly unread chat triggers it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [conv?.id, conv?.unread]);

  const reply = useMutation({
    mutationFn: async () => {
      let mediaId = '';
      if (file) {
        if (file.size > MAX_UPLOAD) throw new Error(`The file is ${formatBytes(file.size)}; the console takes up to 35 MB.`);
        mediaId = await telegramService.uploadMedia(conv!.botId, file);
      }
      const type = !file ? TelegramMediaType.TEXT
        : file.type.startsWith('image/') && file.type !== 'image/gif' ? TelegramMediaType.PHOTO : TelegramMediaType.DOCUMENT;
      return telegramService.reply({
        conversationId: conv!.id, replyToMessageId: replyTo?.telegramMessageId ?? 0n,
        content: { type, text: text.trim(), mediaId },
      });
    },
    onSuccess: () => {
      setText('');
      setFile(null);
      setReplyTo(null);
      qc.invalidateQueries({ queryKey: ['telegram-chat'] });
      qc.invalidateQueries({ queryKey: ['telegram-conversations'] });
    },
    onError: (e: Error) => notifications.show({ title: 'Not sent', message: e.message, color: 'red' }),
  });
  const download = useMutation({
    mutationFn: (id: string) => telegramService.download(id),
    onSuccess: (f) => saveFile(f.fileName, f.contentType, f.content),
    onError: (e: Error) => notifications.show({ title: 'Could not download', message: e.message, color: 'red' }),
  });

  const openChat = (id: string) => {
    setConversationId(id);
    setHistoryQuery('');
    setHistorySubmitted('');
    setReplyTo(null);
  };
  const list = conversations.data?.conversations ?? [];
  const hits = search.data?.hits ?? [];
  // Oldest first, so the chat reads top to bottom.
  const items = [...(chat.data?.messages ?? [])].reverse();
  const canSend = (text.trim() !== '' || file !== null) && !reply.isPending;

  return (
    <Stack>
      <Group align="flex-end">
        <BotSelect value={botId} onChange={(v) => setBotId(v)} allowAll />
        <TextInput label="Search" placeholder="Words, a chat’s name or @username" w={340}
          leftSection={<IconSearch size={14} />}
          rightSection={submitted ? <CloseButton size="sm" aria-label="Clear search" onClick={() => { setQuery(''); setSubmitted(''); }} /> : null}
          value={query} onChange={(e) => setQuery(e.currentTarget.value)}
          onKeyDown={(e) => { if (e.key === 'Enter') setSubmitted(query.trim()); }} />
      </Group>
      <Grid>
        <Grid.Col span={{ base: 12, md: 4 }}>
          <Card withBorder radius="md" padding={0}>
            <ScrollArea h={600}>
              {submitted && (
                <Text size="xs" c="dimmed" px="md" py="xs" style={{ borderBottom: '1px solid var(--mantine-color-default-border)' }}>
                  {search.isLoading ? 'Searching…' : `${hits.length} message(s) match “${submitted}”`}
                </Text>
              )}
              {submitted && hits.map((h) => (
                <Row key={h.message!.id} active={h.conversation!.id === conversationId}
                  title={chatLabel(h.conversation!)} sub={CHAT_TYPES[h.conversation!.chatType] ?? h.conversation!.chatType}
                  preview={h.message!.text || mediaLabel(h.message!.type)} at={formatTime(h.message!.createdAt)}
                  onClick={() => openChat(h.conversation!.id)} />
              ))}
              {!submitted && list.length === 0 && (
                <Stack align="center" gap="xs" py="xl" px="md">
                  <ThemeIcon variant="light" color="cyan" size={44} radius="xl"><IconMessages size={22} /></ThemeIcon>
                  <Text fw={700}>{conversations.isLoading ? 'Loading…' : 'No chats yet'}</Text>
                  <Text size="sm" c="dimmed" ta="center">
                    Messages people send your bot appear here once its webhook is connected. Chats you send to appear too.
                  </Text>
                </Stack>
              )}
              {!submitted && list.map((c) => (
                <Row key={c.id} active={c.id === conversationId} title={chatLabel(c)}
                  sub={`${CHAT_TYPES[c.chatType] ?? c.chatType}${c.username && c.title ? ` · @${c.username}` : ''}`}
                  preview={c.lastPreview} at={formatTime(c.lastMessageAt)} unread={c.unread} blocked={c.blocked}
                  onClick={() => openChat(c.id)} />
              ))}
            </ScrollArea>
          </Card>
        </Grid.Col>
        <Grid.Col span={{ base: 12, md: 8 }}>
          <Card withBorder radius="md" h="100%">
            {!conversationId && <Text c="dimmed" ta="center" py="xl">Pick a chat to see its whole history.</Text>}
            {conversationId && conv && (
              <Stack gap="sm">
                <Group justify="space-between" align="flex-start">
                  <div>
                    <Text fw={700}>{chatLabel(conv)}</Text>
                    <Text size="xs" c="dimmed">
                      {CHAT_TYPES[conv.chatType] ?? conv.chatType} · <Text span ff="monospace" size="xs">{conv.chatId}</Text>
                      {conv.username ? ` · @${conv.username}` : ''}
                    </Text>
                  </div>
                  <Group gap="xs">
                    <TextInput size="xs" placeholder="Search this chat" w={200} leftSection={<IconSearch size={12} />}
                      value={historyQuery} onChange={(e) => setHistoryQuery(e.currentTarget.value)}
                      onKeyDown={(e) => { if (e.key === 'Enter') setHistorySubmitted(historyQuery.trim()); }} />
                    {onSendTo && (
                      <Button size="xs" variant="default"
                        onClick={() => onSendTo({ botId: conv.botId, chatId: conv.chatId, name: chatLabel(conv) })}>
                        New send
                      </Button>
                    )}
                  </Group>
                </Group>
                <ScrollArea h={400}>
                  <Stack gap="xs" pr="sm">
                    {items.length === 0 && (
                      <Text c="dimmed" ta="center" py="xl" size="sm">
                        {chat.isLoading ? 'Loading…' : historySubmitted ? 'Nothing in this chat matches.' : 'Nothing in this chat yet.'}
                      </Text>
                    )}
                    {items.map((m) => (
                      <Bubble key={m.id} m={m} onReply={() => setReplyTo(m)}
                        onDownload={() => download.mutate(m.id)} downloading={download.isPending && download.variables === m.id} />
                    ))}
                  </Stack>
                </ScrollArea>
                {conv.blocked ? (
                  <Alert color="red" title={conv.chatType === 'private' ? 'This person blocked the bot' : 'The bot is no longer in this chat'}>
                    <Text size="sm">
                      {conv.chatType === 'private'
                        ? 'Telegram lets the bot write again once they unblock it or press Start.'
                        : 'Add the bot to the group or channel again to write here.'}
                    </Text>
                  </Alert>
                ) : (
                  <Stack gap="xs">
                    {(replyTo || file) && (
                      <Group gap="xs">
                        {replyTo && (
                          <Badge variant="light" color="gray" rightSection={<IconX size={10} style={{ cursor: 'pointer' }} onClick={() => setReplyTo(null)} />}>
                            Replying to: {(replyTo.text || mediaLabel(replyTo.type)).slice(0, 40)}
                          </Badge>
                        )}
                        {file && (
                          <Badge variant="light" color="cyan" rightSection={<IconX size={10} style={{ cursor: 'pointer' }} onClick={() => setFile(null)} />}>
                            {file.name} · {formatBytes(file.size)}
                          </Badge>
                        )}
                      </Group>
                    )}
                    <Textarea aria-label="Reply" placeholder={file ? 'Add a caption' : 'Write a reply'} autosize minRows={2} maxRows={6}
                      maxLength={MAX_TEXT} value={text} onChange={(e) => setText(e.currentTarget.value)}
                      onKeyDown={(e) => { if (e.key === 'Enter' && (e.metaKey || e.ctrlKey) && canSend) reply.mutate(); }} />
                    <Group justify="space-between">
                      <Text size="xs" c="dimmed">Ctrl or ⌘ + Enter sends. Telegram has no reply window: a bot may write any time.</Text>
                      <Group gap="xs">
                        <FileButton onChange={setFile}>
                          {(props) => (
                            <Tooltip label="Attach a file">
                              <ActionIcon {...props} size="lg" variant="default" aria-label="Attach a file"><IconPaperclip size={16} /></ActionIcon>
                            </Tooltip>
                          )}
                        </FileButton>
                        <Button leftSection={<IconSend size={16} />} disabled={!canSend} loading={reply.isPending}
                          onClick={() => reply.mutate()}>
                          Reply
                        </Button>
                      </Group>
                    </Group>
                  </Stack>
                )}
              </Stack>
            )}
          </Card>
        </Grid.Col>
      </Grid>
    </Stack>
  );
};
