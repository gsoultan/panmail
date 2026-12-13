import React, { useState } from 'react';
import {
  Alert, Badge, Button, Card, Checkbox, FileButton, Grid, Group, Select, SimpleGrid, Stack, Text, Textarea, TextInput,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import { IconFileUpload, IconInfoCircle, IconSend, IconUpload, IconX } from '@tabler/icons-react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { TelegramMediaType, TelegramParseMode, type TelegramMessage } from '../../../api/panmail/v1/telegram_pb';
import { telegramService, type SendInit } from '../services/telegram';
import {
  MAX_CAPTION, MAX_PHOTO, MAX_TEXT, MAX_UPLOAD, MEDIA_TYPES, PARSE_MODES, formatBytes, parseButtons, parseChats,
} from '../labels';
import { BotSelect } from './BotSelect';
import { MessagePreview } from './MessagePreview';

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

interface SendPanelProps {
  /** A chat to start from, handed over by the Inbox. */
  prefill?: { botId: string | null; chatId: string; name: string };
  onOpenMessage: (id: string) => void;
  /** Opens the Bots tab, from the empty state. */
  onAddBot?: () => void;
}

interface Uploaded { mediaId: string; name: string; size: number }

export const SendPanel: React.FC<SendPanelProps> = ({ prefill, onOpenMessage, onAddBot }) => {
  const bots = useQuery({ queryKey: ['telegram-bots'], queryFn: () => telegramService.listBots() });
  const [botId, setBotId] = useState<string | null>(prefill?.botId ?? null);
  const [type, setType] = useState<TelegramMediaType>(TelegramMediaType.TEXT);
  const [text, setText] = useState('');
  const [parseMode, setParseMode] = useState<TelegramParseMode>(TelegramParseMode.UNSPECIFIED);
  const [mediaUrl, setMediaUrl] = useState('');
  const [uploaded, setUploaded] = useState<Uploaded | null>(null);
  const [buttons, setButtons] = useState('');
  const [silent, setSilent] = useState(false);
  const [protect, setProtect] = useState(false);
  const [noPreview, setNoPreview] = useState(false);
  const [chats, setChats] = useState(prefill ? `${prefill.chatId}${prefill.name ? `, ${prefill.name.replace(/[,;\t]/g, ' ')}` : ''}` : '');
  const [name, setName] = useState('');
  const [result, setResult] = useState<{ message?: TelegramMessage; duplicate: boolean } | null>(null);

  const media = MEDIA_TYPES.find((m) => m.value === type) ?? MEDIA_TYPES[0];
  const isText = type === TelegramMediaType.TEXT;
  const limit = isText ? MAX_TEXT : MAX_CAPTION;
  const parsedChats = parseChats(chats);
  const parsedButtons = parseButtons(buttons);
  const rows = 'rows' in parsedButtons ? parsedButtons.rows : [];
  const count = 'chats' in parsedChats ? parsedChats.chats.length : 0;

  const upload = useMutation({
    mutationFn: async (file: File) => {
      if (file.size > MAX_UPLOAD) throw new Error(`The file is ${formatBytes(file.size)}; the console takes up to 35 MB. Give a link instead.`);
      if (type === TelegramMediaType.PHOTO && file.size > MAX_PHOTO) throw new Error('Telegram takes photos up to 10 MB. Send it as a file instead.');
      return { mediaId: await telegramService.uploadMedia(botId!, file), name: file.name, size: file.size };
    },
    onSuccess: (u) => { setUploaded(u); setMediaUrl(''); },
    onError: (e: Error) => notifications.show({ title: 'Not uploaded', message: e.message, color: 'red' }),
  });

  const build = (): SendInit | string => {
    if (!botId) return 'Add a bot first.';
    if (isText && !text.trim()) return 'Write the message.';
    if ([...text].length > limit) return `${isText ? 'A message' : 'A caption'} is at most ${limit} characters.`;
    if (!isText && !uploaded && !mediaUrl.trim().startsWith('https://')) return `Upload the ${media.label.toLowerCase()}, or give an https:// link to it.`;
    if ('error' in parsedButtons) return parsedButtons.error;
    if ('error' in parsedChats) return parsedChats.error;
    if (parsedChats.chats.length === 0) return 'Add at least one chat.';
    return {
      botId, name: name.trim(), idempotencyKey: `console-${crypto.randomUUID()}`,
      recipients: parsedChats.chats,
      content: {
        type, text, parseMode,
        mediaId: isText ? '' : uploaded?.mediaId ?? '',
        mediaUrl: isText || uploaded ? '' : mediaUrl.trim(),
        buttons: rows.map((r) => ({ buttons: r })),
        silent, protectContent: protect, disableLinkPreview: isText && noPreview,
      },
    };
  };

  const send = useMutation({
    mutationFn: async () => {
      const req = build();
      if (typeof req === 'string') throw new Error(req);
      return telegramService.send(req);
    },
    onSuccess: (r) => setResult({ message: r.message, duplicate: r.duplicate }),
    onError: (e: Error) => notifications.show({ title: 'Not sent', message: e.message, color: 'red' }),
  });

  if (!bots.isLoading && (bots.data?.bots ?? []).length === 0) {
    return (
      <Alert variant="light" color="cyan" icon={<IconInfoCircle size={18} />} title="Add a Telegram bot to send">
        <Stack gap="sm" align="flex-start">
          <Text size="sm">Messages go out from a bot you make with @BotFather. Paste its token once.</Text>
          {onAddBot && <Button size="xs" onClick={onAddBot}>Add a bot</Button>}
        </Stack>
      </Alert>
    );
  }

  return (
    <Stack gap="lg">
      <Step n={1} title="Message" hint="Text, or a file with a caption, and buttons under it if you like.">
        <Grid>
          <Grid.Col span={{ base: 12, md: 7 }}>
            <Stack gap="md">
              <SimpleGrid cols={{ base: 1, sm: 2 }}>
                <BotSelect value={botId} onChange={(v) => { setBotId(v); setUploaded(null); }} label="From" />
                <Select label="Kind" allowDeselect={false} value={String(type)}
                  data={MEDIA_TYPES.map((m) => ({ value: String(m.value), label: m.label }))}
                  onChange={(v) => { setType(Number(v) as TelegramMediaType); setUploaded(null); }} />
              </SimpleGrid>
              {!isText && (
                uploaded ? (
                  <Group gap="xs">
                    <Badge size="lg" variant="light" color="cyan" rightSection={
                      <IconX size={12} style={{ cursor: 'pointer' }} aria-label="Remove file" onClick={() => setUploaded(null)} />}>
                      {uploaded.name} · {formatBytes(uploaded.size)}
                    </Badge>
                    <Text size="xs" c="dimmed">Kept for 7 days; Telegram gets it with the first message.</Text>
                  </Group>
                ) : (
                  <TextInput label={media.label} required placeholder="https://…"
                    description="Upload the file, or give a public https:// link for Telegram to fetch."
                    value={mediaUrl} onChange={(e) => setMediaUrl(e.currentTarget.value)}
                    rightSectionWidth={96}
                    rightSection={
                      <FileButton accept={media.accept} onChange={(file) => { if (file && botId) upload.mutate(file); }}>
                        {(props) => (
                          <Button {...props} size="compact-xs" variant="light" loading={upload.isPending}
                            disabled={!botId} leftSection={<IconUpload size={12} />}>Upload</Button>
                        )}
                      </FileButton>
                    } />
                )
              )}
              <Textarea label={isText ? 'Text' : 'Caption'} autosize minRows={4} maxRows={12} required={isText}
                description={`${[...text].length.toLocaleString()} of ${limit.toLocaleString()} characters`}
                error={[...text].length > limit ? `At most ${limit} characters.` : null}
                value={text} onChange={(e) => setText(e.currentTarget.value)} />
              <SimpleGrid cols={{ base: 1, sm: 2 }}>
                <Select label="Formatting" allowDeselect={false} value={String(parseMode)}
                  description={parseMode === TelegramParseMode.HTML ? '<b>, <i>, <a href>, <code>…' : parseMode === TelegramParseMode.MARKDOWN_V2 ? '*bold*, _italic_; escape . - ! ( ) with \\' : 'Sent as written.'}
                  data={PARSE_MODES.map((p) => ({ value: String(p.value), label: p.label }))}
                  onChange={(v) => setParseMode(Number(v) as TelegramParseMode)} />
                <Stack gap={6} pt={24}>
                  <Checkbox size="xs" label="Silent: no sound on arrival" checked={silent} onChange={(e) => setSilent(e.currentTarget.checked)} />
                  <Checkbox size="xs" label="Protect: no forwarding or saving" checked={protect} onChange={(e) => setProtect(e.currentTarget.checked)} />
                  {isText && <Checkbox size="xs" label="No link preview" checked={noPreview} onChange={(e) => setNoPreview(e.currentTarget.checked)} />}
                </Stack>
              </SimpleGrid>
              <Textarea label="Buttons" autosize minRows={2} maxRows={6}
                description="One row a line: “Label | https://link” opens a link, “Label | data” comes back to you as a webhook. Split buttons of a row with ||."
                placeholder={'Track parcel | https://example.com/track/A-1042\nTalk to us | support || Cancel | cancel:A-1042'}
                styles={{ input: { fontFamily: 'monospace', fontSize: 12 } }}
                error={buttons.trim() && 'error' in parsedButtons ? parsedButtons.error : null}
                value={buttons} onChange={(e) => setButtons(e.currentTarget.value)} />
            </Stack>
          </Grid.Col>
          <Grid.Col span={{ base: 12, md: 5 }}>
            <Text size="sm" fw={600} mb={6}>Preview</Text>
            <MessagePreview type={media.name} text={text} file={uploaded?.name || mediaUrl} rows={rows} />
          </Grid.Col>
        </Grid>
      </Step>

      <Step n={2} title="Chats"
        hint="One a line: a chat id, or a public channel’s @username, then a name if you like. A person must have pressed Start on the bot first.">
        <Group justify="space-between">
          <Text size="sm" c="dimmed">{count > 0 ? `${count.toLocaleString()} chat(s)` : 'Paste the list or upload a CSV.'}</Text>
          <FileButton accept="text/csv,.csv,text/plain,.txt" onChange={async (file) => { if (file) setChats(await file.text()); }}>
            {(props) => <Button {...props} size="xs" variant="light" leftSection={<IconFileUpload size={14} />}>Upload CSV</Button>}
          </FileButton>
        </Group>
        <Textarea aria-label="Chats" autosize minRows={4} maxRows={12}
          placeholder={'123456789, Budi\n-1001234567890, Order updates group\n@acme_news'}
          styles={{ input: { fontFamily: 'monospace', fontSize: 12 } }}
          error={chats.trim() && 'error' in parsedChats ? parsedChats.error : null}
          value={chats} onChange={(e) => setChats(e.currentTarget.value)} />
      </Step>

      <Step n={3} title="Name" hint="Panmail sends to each chat within the bot’s rate, retries what Telegram was too busy for, and shows every delivery.">
        <TextInput label="Name" description="For finding this send later." placeholder="December promo" maw={420}
          value={name} onChange={(e) => setName(e.currentTarget.value)} />
      </Step>

      {result?.message && (
        <Alert color={result.duplicate ? 'yellow' : 'green'} withCloseButton onClose={() => setResult(null)}
          title={result.duplicate ? 'Already sent' : 'Queued'}>
          <Group justify="space-between">
            <Text size="sm">Send to {result.message.recipients.toLocaleString()} chat(s).</Text>
            <Button size="xs" variant="light" onClick={() => onOpenMessage(result.message!.id)}>Open</Button>
          </Group>
        </Alert>
      )}

      <Group justify="flex-end">
        <Button leftSection={<IconSend size={16} />} loading={send.isPending} onClick={() => send.mutate()}>Send</Button>
      </Group>
    </Stack>
  );
};
