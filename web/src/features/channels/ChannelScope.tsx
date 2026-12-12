import React from 'react';
import { Badge, Group, Text } from '@mantine/core';
import { channelByKey, type ChannelKey } from './channels';

/**
 * Which channels a shared page covers today, and a word on the others, so a
 * page that only knows email says so rather than looking like it covers push.
 */
export const ChannelScope: React.FC<{ channels: ChannelKey[]; note?: string }> = ({ channels, note }) => (
  <Group gap="xs" wrap="wrap">
    <Text size="xs" fw={700} c="dimmed" tt="uppercase">Channels</Text>
    {channels.map((key) => {
      const c = channelByKey(key);
      return <Badge key={key} variant="light" color={c.color} leftSection={<c.icon size={12} />}>{c.label}</Badge>;
    })}
    {note && <Text size="xs" c="dimmed">{note}</Text>}
  </Group>
);
