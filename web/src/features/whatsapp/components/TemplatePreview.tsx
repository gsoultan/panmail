import React from 'react';
import { Badge, Card, Group, Stack, Text } from '@mantine/core';
import { IconExternalLink, IconFile, IconMapPin, IconMovie, IconPhoto, IconPhone } from '@tabler/icons-react';
import type { WhatsAppTemplate } from '../../../api/panmail/v1/whatsapp_pb';
import { templateButtons, templateHeader, templateParts } from '../labels';

const MEDIA_ICONS: Record<string, React.ReactNode> = {
  IMAGE: <IconPhoto size={16} />,
  VIDEO: <IconMovie size={16} />,
  DOCUMENT: <IconFile size={16} />,
  LOCATION: <IconMapPin size={16} />,
};

/** Template text with each {{n}} shown as what will fill it, or as the
 *  placeholder still waiting for a value. */
const Filled: React.FC<{ text: string; values: string[]; fw?: number }> = ({ text, values, fw }) => (
  <Text size="sm" fw={fw} style={{ whiteSpace: 'pre-wrap' }}>
    {templateParts(text).map((p, i) => ('variable' in p
      ? (
        <Badge key={i} variant={values[p.variable - 1]?.trim() ? 'light' : 'outline'} radius="sm" tt="none"
          color={values[p.variable - 1]?.trim() ? 'green' : 'orange'} mx={2}>
          {values[p.variable - 1]?.trim() || `{{${p.variable}}}`}
        </Badge>
      )
      : <React.Fragment key={i}>{p.text}</React.Fragment>))}
  </Text>
);

/** A template as the customer will see it: header, body, footer and buttons,
 *  with the values filled in so far. */
export const TemplatePreview: React.FC<{ template: WhatsAppTemplate; values: string[] }> = ({ template, values }) => {
  const header = templateHeader(template.headerJson);
  const buttons = templateButtons(template.buttonsJson);
  return (
    <Card withBorder radius="md" padding="md" bg="var(--mantine-color-default-hover)">
      <Group justify="space-between" mb="xs" wrap="nowrap">
        <Text fw={700} size="sm">{template.name}</Text>
        <Group gap={6}>
          {template.category && <Badge size="sm" variant="light" color="gray">{template.category}</Badge>}
          <Badge size="sm" variant="light" color="gray">{template.language}</Badge>
          <Badge size="sm" variant="light" color={template.variables ? 'orange' : 'gray'}>
            {template.variables ? `${template.variables} value(s) to fill` : 'No values to fill'}
          </Badge>
        </Group>
      </Group>
      <Stack gap={6}>
        {header && header.format !== 'TEXT' && (
          <Group gap={6} c="dimmed">
            {MEDIA_ICONS[header.format] ?? <IconFile size={16} />}
            <Text size="xs">Header: {header.format.toLowerCase()} (attached below)</Text>
          </Group>
        )}
        {header?.text && <Filled text={header.text} values={[]} fw={700} />}
        <Filled text={template.body} values={values} />
        {template.footer && <Text size="xs" c="dimmed">{template.footer}</Text>}
        {buttons.length > 0 && (
          <Group gap={6} mt={4}>
            {buttons.map((b, i) => (
              <Badge key={i} variant="default" radius="sm" tt="none"
                leftSection={b.type === 'URL' ? <IconExternalLink size={12} /> : b.type === 'PHONE_NUMBER' ? <IconPhone size={12} /> : undefined}>
                {b.text || b.type.toLowerCase()}
              </Badge>
            ))}
          </Group>
        )}
      </Stack>
    </Card>
  );
};
