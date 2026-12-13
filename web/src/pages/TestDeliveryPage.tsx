import React, { useState } from 'react';
import { Container, Title, Text, Group, Stack, rem, ThemeIcon, Box, Paper, SegmentedControl } from '@mantine/core';
import { IconSend } from '@tabler/icons-react';
import { notifications } from '@mantine/notifications';
import { useMutation } from '@tanstack/react-query';
import { SendEmailForm } from '../features/email-providers/components/SendEmailForm';
import { emailProviderService } from '../features/email-providers/services/emailProvider';
import { SendPushPanel } from '../features/push/components/SendPushPanel';
import { MessageDrawer } from '../features/push/components/MessageDrawer';
import { SendPanel as SendWhatsAppPanel } from '../features/whatsapp/components/SendPanel';
import { MessageDrawer as WhatsAppMessageDrawer } from '../features/whatsapp/components/MessageDrawer';
import { SendPanel as SendTelegramPanel } from '../features/telegram/components/SendPanel';
import { MessageDrawer as TelegramMessageDrawer } from '../features/telegram/components/MessageDrawer';
import { CHANNELS, type ChannelKey } from '../features/channels/channels';
import { useNavigate } from '@tanstack/react-router';

/** A real message on any channel, to check a setup end to end. */
export const TestDeliveryPage: React.FC = () => {
  const [channel, setChannel] = useState<ChannelKey>('email');
  const [pushMessageId, setPushMessageId] = useState<string | null>(null);
  const [whatsappMessageId, setWhatsappMessageId] = useState<string | null>(null);
  const [telegramMessageId, setTelegramMessageId] = useState<string | null>(null);
  const navigate = useNavigate();

  const sendMutation = useMutation({
    mutationFn: (values: any) => emailProviderService.sendEmail(values),
    onSuccess: () => {
      notifications.show({ title: 'Sent', message: 'The test email was sent.', color: 'green' });
    },
    onError: (error: any) => {
      notifications.show({ title: 'Not sent', message: error.message || 'Failed to send the email', color: 'red' });
    },
  });

  return (
    <Container size="xl" py="xl">
      <Stack gap="xl">
        <Group justify="space-between" align="flex-end" wrap="wrap">
          <Box>
            <Group gap="xs" mb={4}>
              <ThemeIcon variant="light" color="brand" size="md">
                <IconSend size={18} />
              </ThemeIcon>
              <Title order={2} style={{ fontWeight: 800, letterSpacing: rem(-0.5) }}>Test Send</Title>
            </Group>
            <Text c="light-dark(var(--mantine-color-gray-7), var(--mantine-color-dark-1))" fw={500}>
              Send a real message through any configured provider to check a channel end to end.
            </Text>
          </Box>
          <SegmentedControl
            aria-label="Channel"
            radius="md"
            value={channel}
            onChange={(v) => setChannel(v as ChannelKey)}
            data={CHANNELS.map(c => ({ value: c.key, label: c.label }))}
          />
        </Group>

        {channel === 'email' && (
          <Paper withBorder radius="md" p="xl">
            <SendEmailForm
              onSubmit={(values) => sendMutation.mutate(values)}
              loading={sendMutation.isPending}
            />
          </Paper>
        )}
        {channel === 'push' && (
          <SendPushPanel
            onOpenMessage={setPushMessageId}
            onAddProvider={() => navigate({ to: '/channels/push' })}
          />
        )}
        {channel === 'whatsapp' && (
          <SendWhatsAppPanel
            onOpenMessage={setWhatsappMessageId}
            onAddProvider={() => navigate({ to: '/channels/whatsapp' })}
          />
        )}
        {channel === 'telegram' && (
          <SendTelegramPanel
            onOpenMessage={setTelegramMessageId}
            onAddBot={() => navigate({ to: '/channels/telegram' })}
          />
        )}
      </Stack>
      <MessageDrawer messageId={pushMessageId} onClose={() => setPushMessageId(null)} />
      <WhatsAppMessageDrawer messageId={whatsappMessageId} onClose={() => setWhatsappMessageId(null)} />
      <TelegramMessageDrawer messageId={telegramMessageId} onClose={() => setTelegramMessageId(null)} />
    </Container>
  );
};
