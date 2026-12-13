import React from 'react';
import { Box, Button, Group, Paper, Stack, Text } from '@mantine/core';
import { IconFile, IconLink, IconPhoto } from '@tabler/icons-react';
import type { Button as TgButton } from '../labels';
import { mediaLabel } from '../labels';

interface MessagePreviewProps {
  type: string;
  text: string;
  /** What the file is called, or its link. */
  file?: string;
  rows: TgButton[][];
}

/** Roughly how the message looks in a Telegram chat: the file, the words and
 *  the buttons under it. Formatting marks show as written. */
export const MessagePreview: React.FC<MessagePreviewProps> = ({ type, text, file, rows }) => (
  <Box maw={420}>
    <Paper radius="lg" p="sm" withBorder
      bg="light-dark(var(--mantine-color-cyan-0), var(--mantine-color-dark-6))">
      <Stack gap={6}>
        {type !== 'text' && (
          <Group gap={6} wrap="nowrap">
            {type === 'photo' ? <IconPhoto size={16} /> : <IconFile size={16} />}
            <Text size="sm" fw={600} truncate>{file || `No ${mediaLabel(type).toLowerCase()} yet`}</Text>
          </Group>
        )}
        <Text size="sm" style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word' }} c={text ? undefined : 'dimmed'}>
          {text || (type === 'text' ? 'Your message' : 'No caption')}
        </Text>
      </Stack>
    </Paper>
    {rows.length > 0 && (
      <Stack gap={4} mt={4}>
        {rows.map((row, i) => (
          <Group key={i} gap={4} grow wrap="nowrap">
            {row.map((b, j) => (
              <Button key={j} size="xs" variant="light" color="cyan" radius="md"
                rightSection={b.url ? <IconLink size={12} /> : undefined}>
                {b.text}
              </Button>
            ))}
          </Group>
        ))}
      </Stack>
    )}
  </Box>
);
