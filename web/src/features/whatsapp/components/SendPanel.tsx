import React, { useState } from 'react';
import {
  Alert, Badge, Button, Card, FileButton, Group, SegmentedControl, Select, SimpleGrid, Stack, Text, Textarea, TextInput,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import { IconFileUpload, IconInfoCircle, IconSend, IconUpload } from '@tabler/icons-react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { timestampFromDate } from '@bufbuild/protobuf/wkt';
import {
  WhatsAppProviderKind, WhatsAppSendMode, type WhatsAppMessage, type WhatsAppTemplate,
} from '../../../api/panmail/v1/whatsapp_pb';
import { whatsappService, type SendInit } from '../services/whatsapp';
import { BULK_STATES, MODES, kindOf, parseRecipients, variableContext } from '../labels';
import { ProviderSelect } from './ProviderSelect';
import { TemplatePreview } from './TemplatePreview';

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

/** The media a template's header needs, if any: IMAGE, VIDEO or DOCUMENT. */
function headerFormat(t: WhatsAppTemplate | undefined): string {
  if (!t?.headerJson) return '';
  try {
    const f = String((JSON.parse(t.headerJson) as { format?: unknown }).format ?? '').toUpperCase();
    return ['IMAGE', 'VIDEO', 'DOCUMENT'].includes(f) ? f : '';
  } catch {
    return '';
  }
}

interface SendPanelProps {
  /** A customer to start from, handed over by the Inbox. */
  prefill?: { providerId: string | null; number: string; name: string };
  onOpenMessage: (id: string) => void;
  /** Opens the Providers tab, from the empty state. */
  onAddProvider?: () => void;
}

export const SendPanel: React.FC<SendPanelProps> = ({ prefill, onOpenMessage, onAddProvider }) => {
  const providers = useQuery({ queryKey: ['whatsapp-providers'], queryFn: () => whatsappService.listProviders() });
  const [providerId, setProviderId] = useState<string | null>(prefill?.providerId ?? null);
  const [templateId, setTemplateId] = useState<string | null>(null);
  const [recipients, setRecipients] = useState(
    prefill ? `${prefill.number}${prefill.name ? `, ${prefill.name.replace(/[,;\t]/g, ' ')}` : ''}` : '',
  );
  const [mode, setMode] = useState<'direct' | 'bulk'>('direct');
  const [name, setName] = useState('');
  const [sendAt, setSendAt] = useState('');
  const [mediaUrl, setMediaUrl] = useState('');
  const [fileName, setFileName] = useState('');
  // The values for {{1}}, {{2}}…, used for every recipient whose line gives none.
  const [values, setValues] = useState<string[]>([]);
  const [result, setResult] = useState<{ message?: WhatsAppMessage; duplicate: boolean } | null>(null);

  const templates = useQuery({
    queryKey: ['whatsapp-templates', providerId],
    queryFn: () => whatsappService.listTemplates(providerId!),
    enabled: !!providerId,
  });
  const approved = (templates.data?.templates ?? []).filter((t) => t.status === 'APPROVED');
  const template = approved.find((t) => t.id === templateId);
  const format = headerFormat(template);
  // Broadcasts to a contact list are Qontak's; the other APIs send one by one.
  const provider = providers.data?.providers.find((p) => p.id === providerId);
  const canBroadcast = kindOf(provider?.kind) === WhatsAppProviderKind.QONTAK;
  const pickTemplate = (id: string | null) => {
    setTemplateId(id);
    const t = approved.find((x) => x.id === id);
    setValues(Array.from({ length: t?.variables ?? 0 }, () => ''));
  };
  const sendMode = canBroadcast ? mode : 'direct';
  const isQontak = kindOf(provider?.kind) === WhatsAppProviderKind.QONTAK;
  const parsed = template ? parseRecipients(recipients, template.variables, values) : null;
  const upload = useMutation({
    mutationFn: (file: File) => whatsappService.uploadMedia(providerId!, file),
    onSuccess: (url, file) => {
      setMediaUrl(url);
      if (!fileName.trim()) setFileName(file.name);
    },
    onError: (e: Error) => notifications.show({ title: 'Not uploaded', message: e.message, color: 'red' }),
  });
  const count = parsed && 'recipients' in parsed ? parsed.recipients.length : 0;

  const build = (): SendInit | string => {
    if (!providerId) return 'Add a WhatsApp number first.';
    if (!template) return 'Pick an approved template.';
    if (!parsed || 'error' in parsed) return parsed?.error ?? 'Add recipients.';
    if (parsed.recipients.length === 0) return 'Add at least one recipient.';
    const req: SendInit = {
      providerId, templateId: template.id, language: template.language,
      mode: sendMode === 'bulk' ? WhatsAppSendMode.BULK : WhatsAppSendMode.DIRECT,
      recipients: parsed.recipients, name: name.trim(),
      idempotencyKey: `console-${crypto.randomUUID()}`,
    };
    if (format) {
      if (!mediaUrl.trim().startsWith('https://')) {
        return isQontak
          ? 'The template’s header needs a file: upload one or give an https:// link.'
          : 'The template’s header needs an https:// link to the file.';
      }
      req.headerFormat = format;
      req.headerParams = [{ key: 'url', value: mediaUrl.trim() }];
      if (format === 'DOCUMENT' && fileName.trim()) req.headerParams.push({ key: 'filename', value: fileName.trim() });
    }
    if (sendMode === 'bulk' && sendAt) {
      const at = new Date(sendAt);
      if (Number.isNaN(at.getTime()) || at.getTime() < Date.now()) return 'Schedule a time in the future.';
      req.sendAt = timestampFromDate(at);
    }
    return req;
  };

  const send = useMutation({
    mutationFn: async () => {
      const req = build();
      if (typeof req === 'string') throw new Error(req);
      return whatsappService.send(req);
    },
    onSuccess: (r) => setResult({ message: r.message, duplicate: r.duplicate }),
    onError: (e: Error) => notifications.show({ title: 'Not sent', message: e.message, color: 'red' }),
  });

  if (!providers.isLoading && (providers.data?.providers ?? []).length === 0) {
    return (
      <Alert variant="light" color="green" icon={<IconInfoCircle size={18} />} title="Add a WhatsApp number to send">
        <Stack gap="sm" align="flex-start">
          <Text size="sm">Messages go out through your Qontak, Meta or Twilio account. Add its credentials and pick the number once.</Text>
          {onAddProvider && <Button size="xs" onClick={onAddProvider}>Add a number</Button>}
        </Stack>
      </Alert>
    );
  }

  return (
    <Stack gap="lg">
      <Step n={1} title="Template" hint="A business can only start a WhatsApp conversation with a template WhatsApp approved.">
        <SimpleGrid cols={{ base: 1, sm: 2 }}>
          <ProviderSelect value={providerId} onChange={(v) => { setProviderId(v); pickTemplate(null); }} label="From" />
          <Select label="Template" placeholder={approved.length ? 'Pick a template' : 'No approved templates; sync them first'}
            disabled={approved.length === 0} searchable value={templateId}
            data={approved.map((t) => ({ value: t.id, label: `${t.name} (${t.language})` }))}
            onChange={pickTemplate} />
        </SimpleGrid>
        {template && <TemplatePreview template={template} values={values} />}
        {template && template.variables > 0 && (
          <Stack gap="xs">
            <Text size="sm" fw={600}>Values</Text>
            <Text size="xs" c="dimmed">
              Fill each one to use it for every recipient, or give each recipient its own values on their line below.
            </Text>
            <SimpleGrid cols={{ base: 1, sm: 2 }}>
              {values.map((v, i) => (
                <TextInput key={i} label={`{{${i + 1}}}`} description={variableContext(template.body, i + 1)}
                  placeholder={`Value for {{${i + 1}}}`} value={v}
                  onChange={(e) => {
                    const next = [...values];
                    next[i] = e.currentTarget.value;
                    setValues(next);
                  }} />
              ))}
            </SimpleGrid>
          </Stack>
        )}
        {format && (
          <SimpleGrid cols={{ base: 1, sm: 2 }}>
            <TextInput label={`Header ${format.toLowerCase()}`} required
              description={isQontak
                ? 'Upload the file, or give a public https:// link: Panmail stores it on Qontak before sending.'
                : 'A public https:// link.'}
              value={mediaUrl} onChange={(e) => setMediaUrl(e.currentTarget.value)}
              rightSectionWidth={isQontak ? 96 : undefined}
              rightSection={isQontak ? (
                <FileButton onChange={(file) => { if (file) upload.mutate(file); }}
                  accept={format === 'IMAGE' ? 'image/jpeg,image/png' : format === 'VIDEO' ? 'video/mp4,video/3gpp' : undefined}>
                  {(props) => (
                    <Button {...props} size="compact-xs" variant="light" loading={upload.isPending}
                      leftSection={<IconUpload size={12} />}>Upload</Button>
                  )}
                </FileButton>
              ) : undefined} />
            {format === 'DOCUMENT' && (
              <TextInput label="File name" description="What the customer sees." value={fileName}
                onChange={(e) => setFileName(e.currentTarget.value)} />
            )}
          </SimpleGrid>
        )}
      </Step>

      <Step n={2} title="Recipients"
        hint={template
          ? `One a line: number, name${template.variables ? `, then ${template.variables} value(s) for {{1}}… unless the values above are filled` : ''}. Commas, semicolons or tabs.`
          : 'Pick a template first: it sets how many values each line needs.'}>
        <Group justify="space-between">
          <Text size="sm" c="dimmed">{count > 0 ? `${count.toLocaleString()} recipient(s)` : 'Paste the list or upload a CSV.'}</Text>
          <FileButton accept="text/csv,.csv,text/plain,.txt" onChange={async (file) => { if (file) setRecipients(await file.text()); }}>
            {(props) => <Button {...props} size="xs" variant="light" leftSection={<IconFileUpload size={14} />}>Upload CSV</Button>}
          </FileButton>
        </Group>
        <Textarea aria-label="Recipients" autosize minRows={4} maxRows={12} disabled={!template}
          placeholder={'6281234567890, Ana, INV-001\n6289876543210, Budi, INV-002'}
          styles={{ input: { fontFamily: 'monospace', fontSize: 12 } }}
          error={recipients.trim() && parsed && 'error' in parsed ? parsed.error : null}
          value={recipients} onChange={(e) => setRecipients(e.currentTarget.value)} />
      </Step>

      <Step n={3} title="How to send">
        {canBroadcast && (
          <SegmentedControl value={mode} onChange={(v) => setMode(v as 'direct' | 'bulk')}
            data={[{ value: 'direct', label: 'One by one' }, { value: 'bulk', label: 'Qontak broadcast' }]} />
        )}
        <Text size="xs" c="dimmed">
          {sendMode === 'direct'
            ? 'Panmail sends each message itself, within the number’s rate limit, and shows every delivery.'
            : 'Panmail uploads the list to Qontak as one broadcast. Best for thousands of numbers; Qontak takes one broadcast every 5 minutes.'}
        </Text>
        <SimpleGrid cols={{ base: 1, sm: 2 }}>
          <TextInput label="Name" description="For finding this send later." placeholder="December invoices"
            value={name} onChange={(e) => setName(e.currentTarget.value)} />
          {sendMode === 'bulk' && (
            <TextInput type="datetime-local" label="Send at" description="Empty sends now." value={sendAt}
              onChange={(e) => setSendAt(e.currentTarget.value)} />
          )}
        </SimpleGrid>
      </Step>

      {result?.message && (
        <Alert color={result.duplicate ? 'yellow' : 'green'} withCloseButton onClose={() => setResult(null)}
          title={result.duplicate ? 'Already sent' : 'Queued'}>
          <Group justify="space-between">
            <Text size="sm">
              {MODES[result.message.mode]} send to {result.message.recipients.toLocaleString()} recipient(s)
              {result.message.bulkState ? ` · ${BULK_STATES[result.message.bulkState].label}` : ''}.
            </Text>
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
