import React, { useState } from 'react';
import { Box, Group, Image, Paper, SegmentedControl, Stack, Text, ThemeIcon } from '@mantine/core';
import { IconBellRinging } from '@tabler/icons-react';

interface NotificationPreviewProps {
  title: string;
  body: string;
  imageUrl: string;
  /** The provider's name, standing in for the app's. */
  appName: string;
}

type Look = 'android' | 'ios';

/**
 * Roughly how the notification will read on a lock screen, so a title cut
 * short or an image that will not load shows up before it is sent. It is a
 * guide: the device, the app and the OS version decide the real look.
 */
export const NotificationPreview: React.FC<NotificationPreviewProps> = ({ title, body, imageUrl, appName }) => {
  const [look, setLook] = useState<Look>('android');
  const showImage = imageUrl.startsWith('https://');
  return (
    <Stack gap="sm">
      <Group justify="space-between">
        <Text fw={700}>Preview</Text>
        <SegmentedControl size="xs" value={look} onChange={(v) => setLook(v as Look)}
          data={[{ value: 'android', label: 'Android' }, { value: 'ios', label: 'iOS' }]} />
      </Group>
      <Box
        p="lg"
        style={{
          borderRadius: 24,
          background: 'linear-gradient(160deg, var(--mantine-color-dark-5), var(--mantine-color-dark-7))',
          minHeight: 220,
        }}
      >
        <Text ta="center" c="gray.3" fw={300} style={{ fontSize: 40, lineHeight: 1 }} mb="lg" aria-hidden>
          9:41
        </Text>
        <Paper
          radius={look === 'ios' ? 18 : 14}
          p="sm"
          style={{ background: 'light-dark(rgba(255,255,255,0.92), rgba(40,40,44,0.92))' }}
          aria-label="Notification preview"
        >
          <Group gap={8} mb={6} wrap="nowrap">
            <ThemeIcon size={20} radius={look === 'ios' ? 6 : 'xl'} color="orange" variant="filled">
              <IconBellRinging size={12} />
            </ThemeIcon>
            <Text size="xs" fw={600} c="dimmed" tt={look === 'android' ? undefined : 'uppercase'} truncate style={{ flex: 1 }}>
              {appName || 'Your app'}
            </Text>
            <Text size="xs" c="dimmed">now</Text>
          </Group>
          <Text size="sm" fw={700} lineClamp={1}>{title || 'Notification title'}</Text>
          <Text size="sm" c={body ? undefined : 'dimmed'} lineClamp={look === 'ios' ? 4 : 2}>
            {body || 'The body text appears here.'}
          </Text>
          {showImage && (
            <Image src={imageUrl} alt="" radius="md" mt="xs" h={120} fit="cover" />
          )}
        </Paper>
      </Box>
    </Stack>
  );
};
