import React from 'react';
import { Box, Breadcrumbs, Group, Text, ThemeIcon, Title, rem } from '@mantine/core';
import { channelByKey, type ChannelKey } from './channels';

interface ChannelHeaderProps {
  channel: ChannelKey;
  /** One line on what the channel carries and through what. */
  description: string;
  /** The page's main actions, right-aligned. */
  actions?: React.ReactNode;
}

/**
 * The top of every channel's page: where it sits, its name and icon in the
 * channel's colour, and what it is for. Every channel uses it, so moving from
 * Email to Push (or a later channel) looks like the same page.
 */
export const ChannelHeader: React.FC<ChannelHeaderProps> = ({ channel, description, actions }) => {
  const c = channelByKey(channel);
  const Icon = c.icon;
  return (
    <Group justify="space-between" align="flex-end" wrap="nowrap" gap="md">
      <Box style={{ flex: 1, minWidth: 0 }}>
        <Breadcrumbs separatorMargin={6} mb={6}>
          <Text size="xs" fw={600} c="dimmed">Channels</Text>
          <Text size="xs" fw={600} c="dimmed">{c.label}</Text>
        </Breadcrumbs>
        <Group gap="sm" mb={4}>
          <ThemeIcon variant="light" color={c.color} size={36} radius="md">
            <Icon size={20} stroke={1.6} />
          </ThemeIcon>
          <Title order={2} style={{ fontWeight: 800, letterSpacing: rem(-0.5) }}>{c.label}</Title>
        </Group>
        <Text c="light-dark(var(--mantine-color-gray-7), var(--mantine-color-dark-1))" fw={500}>
          {description}
        </Text>
      </Box>
      {actions && <Group gap="sm">{actions}</Group>}
    </Group>
  );
};
