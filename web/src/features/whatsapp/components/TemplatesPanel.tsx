import React, { useState } from 'react';
import {
  Badge, Button, Group, Modal, Select, SimpleGrid, Stack, Table, Text, Textarea, TextInput, Tooltip,
} from '@mantine/core';
import { notifications } from '@mantine/notifications';
import { IconPlus, IconRefresh } from '@tabler/icons-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { whatsappService } from '../services/whatsapp';
import { ProviderIdCell } from '../../../lib/ProviderId';
import { countPlaceholders, formatTime } from '../labels';
import { ProviderSelect } from './ProviderSelect';

const STATUS_COLORS: Record<string, string> = { APPROVED: 'green', PENDING: 'yellow', SUBMITTED: 'yellow', REJECTED: 'red' };

interface Draft {
  name: string;
  category: string;
  language: string;
  headerText: string;
  body: string;
  examples: string[];
  footer: string;
}

const emptyDraft: Draft = { name: '', category: 'UTILITY', language: 'id', headerText: '', body: '', examples: [], footer: '' };

export const TemplatesPanel: React.FC = () => {
  const qc = useQueryClient();
  const [providerId, setProviderId] = useState<string | null>(null);
  const [draft, setDraft] = useState<Draft | null>(null);
  const { data, isLoading } = useQuery({
    queryKey: ['whatsapp-templates', providerId],
    queryFn: () => whatsappService.listTemplates(providerId!),
    enabled: !!providerId,
  });
  const fail = (title: string) => (e: Error) => notifications.show({ title, message: e.message, color: 'red' });

  const sync = useMutation({
    mutationFn: () => whatsappService.syncTemplates(providerId!),
    onSuccess: (r) => {
      qc.invalidateQueries({ queryKey: ['whatsapp-templates'] });
      notifications.show({ title: 'Templates synced', message: `${r.templates.length} template(s) from the provider.`, color: 'green' });
    },
    onError: fail('Could not sync templates'),
  });

  const create = useMutation({
    mutationFn: (d: Draft) => whatsappService.createTemplate({
      providerId: providerId!, name: d.name.trim(), category: d.category, language: d.language.trim(),
      body: d.body, bodyExamples: d.examples.map((e) => e.trim()), headerText: d.headerText.trim(), footer: d.footer.trim(),
    }),
    onSuccess: () => {
      setDraft(null);
      notifications.show({
        title: 'Sent for review',
        message: 'WhatsApp reviews new templates, usually within a day. Sync to see the result.',
        color: 'green',
      });
      sync.mutate();
    },
    onError: fail('Could not create the template'),
  });

  const templates = data?.templates ?? [];
  const vars = draft ? countPlaceholders(draft.body) : 0;
  const examples = draft ? Array.from({ length: vars }, (_, i) => draft.examples[i] ?? '') : [];
  const nameOk = draft ? /^[a-z0-9_]+$/.test(draft.name) : false;

  return (
    <Stack>
      <Group justify="space-between" align="flex-end">
        <ProviderSelect value={providerId} onChange={setProviderId} />
        <Group>
          <Button variant="default" leftSection={<IconRefresh size={16} />} disabled={!providerId}
            loading={sync.isPending} onClick={() => sync.mutate()}>
            Sync from provider
          </Button>
          <Button leftSection={<IconPlus size={16} />} disabled={!providerId} onClick={() => setDraft({ ...emptyDraft })}>
            New template
          </Button>
        </Group>
      </Group>
      <Text c="dimmed" size="sm">
        WhatsApp only lets a business start a conversation with an approved template. Values such as a name or an amount fill its {'{{1}}'}, {'{{2}}'}… places.
      </Text>
      <Table striped highlightOnHover>
        <Table.Thead>
          <Table.Tr>
            <Table.Th>Name</Table.Th>
            <Table.Th>Template ID</Table.Th>
            <Table.Th>Language</Table.Th>
            <Table.Th>Category</Table.Th>
            <Table.Th>Status</Table.Th>
            <Table.Th>Values</Table.Th>
            <Table.Th>Body</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {templates.length === 0 && (
            <Table.Tr><Table.Td colSpan={7}><Text c="dimmed" ta="center" py="md">
              {isLoading ? 'Loading…' : 'No templates yet. Sync to fetch the ones made with your provider.'}
            </Text></Table.Td></Table.Tr>
          )}
          {templates.map((t) => (
            <Table.Tr key={t.id}>
              <Table.Td><Text size="sm" ff="monospace">{t.name}</Text></Table.Td>
              <Table.Td><ProviderIdCell id={t.id} label="template ID" /></Table.Td>
              <Table.Td><Text size="sm">{t.language}</Text></Table.Td>
              <Table.Td><Text size="xs">{t.category}</Text></Table.Td>
              <Table.Td>
                <Tooltip label={`Updated ${formatTime(t.updatedAt)}`}>
                  <Badge variant="light" color={STATUS_COLORS[t.status] ?? 'gray'}>{t.status || 'Unknown'}</Badge>
                </Tooltip>
              </Table.Td>
              <Table.Td><Text size="sm">{t.variables}</Text></Table.Td>
              <Table.Td maw={420}><Text size="xs" lineClamp={2}>{t.body}</Text></Table.Td>
            </Table.Tr>
          ))}
        </Table.Tbody>
      </Table>

      <Modal opened={draft !== null} onClose={() => setDraft(null)} title="New WhatsApp template" size="lg">
        {draft && (
          <Stack gap="md">
            <SimpleGrid cols={{ base: 1, sm: 3 }}>
              <TextInput label="Name" description="Lower case, digits and _." required data-autofocus value={draft.name}
                error={draft.name && !nameOk ? 'Only a–z, 0–9 and _' : null}
                onChange={(e) => setDraft({ ...draft, name: e.currentTarget.value })} />
              <Select label="Category" allowDeselect={false} value={draft.category}
                data={[{ value: 'UTILITY', label: 'Utility' }, { value: 'MARKETING', label: 'Marketing' }, { value: 'AUTHENTICATION', label: 'Authentication' }]}
                onChange={(v) => setDraft({ ...draft, category: v ?? 'UTILITY' })} />
              <TextInput label="Language" description="Such as id or en." required value={draft.language}
                onChange={(e) => setDraft({ ...draft, language: e.currentTarget.value })} />
            </SimpleGrid>
            <TextInput label="Header" description="Optional, plain text." value={draft.headerText}
              onChange={(e) => setDraft({ ...draft, headerText: e.currentTarget.value })} />
            <Textarea label="Body" required autosize minRows={4}
              description="Number the values {{1}}, {{2}}… in order."
              placeholder="Hi {{1}}, your invoice {{2}} is ready." value={draft.body}
              onChange={(e) => setDraft({ ...draft, body: e.currentTarget.value })} />
            {vars > 0 && (
              <SimpleGrid cols={{ base: 1, sm: 2 }}>
                {examples.map((v, i) => (
                  <TextInput key={i} label={`Example for {{${i + 1}}}`} required value={v}
                    onChange={(e) => {
                      const next = [...examples];
                      next[i] = e.currentTarget.value;
                      setDraft({ ...draft, examples: next });
                    }} />
                ))}
              </SimpleGrid>
            )}
            <TextInput label="Footer" description="Optional." value={draft.footer}
              onChange={(e) => setDraft({ ...draft, footer: e.currentTarget.value })} />
            <Group justify="flex-end" gap="sm">
              <Button variant="subtle" color="gray" onClick={() => setDraft(null)}>Cancel</Button>
              <Button loading={create.isPending}
                disabled={!nameOk || !draft.language.trim() || !draft.body.trim() || examples.some((e) => !e.trim())}
                onClick={() => create.mutate({ ...draft, examples })}>
                Send for review
              </Button>
            </Group>
          </Stack>
        )}
      </Modal>
    </Stack>
  );
};
