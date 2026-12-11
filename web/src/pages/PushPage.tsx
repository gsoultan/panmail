import React, { useState } from 'react';
import { Box, Container, Group, Stack, Tabs, Text, ThemeIcon, Title, rem } from '@mantine/core';
import { IconBellRinging, IconChartBar, IconKey, IconSend, IconBan } from '@tabler/icons-react';
import { ReportPanel } from '../features/push/components/ReportPanel';
import { SendPushPanel } from '../features/push/components/SendPushPanel';
import { ProvidersPanel } from '../features/push/components/ProvidersPanel';
import { InvalidTokensPanel } from '../features/push/components/InvalidTokensPanel';
import { MessageDrawer } from '../features/push/components/MessageDrawer';

export const PushPage: React.FC = () => {
  const [tab, setTab] = useState<string | null>('report');
  const [messageId, setMessageId] = useState<string | null>(null);

  return (
    <Container size="xl" py="xl">
      <Stack gap="xl">
        <Box>
          <Group gap="xs" mb={4}>
            <ThemeIcon variant="light" size="md"><IconBellRinging size={18} /></ThemeIcon>
            <Title order={2} style={{ fontWeight: 800, letterSpacing: rem(-0.5) }}>Push</Title>
          </Group>
          <Text c="light-dark(var(--mantine-color-gray-7), var(--mantine-color-dark-1))" fw={500}>
            Push notifications through Firebase Cloud Messaging: what was accepted, what failed and why.
          </Text>
        </Box>
        <Tabs value={tab} onChange={setTab} keepMounted={false}>
          <Tabs.List>
            <Tabs.Tab value="report" leftSection={<IconChartBar size={16} />}>Report</Tabs.Tab>
            <Tabs.Tab value="send" leftSection={<IconSend size={16} />}>Send</Tabs.Tab>
            <Tabs.Tab value="providers" leftSection={<IconKey size={16} />}>Providers</Tabs.Tab>
            <Tabs.Tab value="tokens" leftSection={<IconBan size={16} />}>Invalid tokens</Tabs.Tab>
          </Tabs.List>
          <Box pt="lg">
            <Tabs.Panel value="report"><ReportPanel onOpenMessage={setMessageId} /></Tabs.Panel>
            <Tabs.Panel value="send"><SendPushPanel onOpenMessage={setMessageId} /></Tabs.Panel>
            <Tabs.Panel value="providers"><ProvidersPanel /></Tabs.Panel>
            <Tabs.Panel value="tokens"><InvalidTokensPanel /></Tabs.Panel>
          </Box>
        </Tabs>
      </Stack>
      <MessageDrawer messageId={messageId} onClose={() => setMessageId(null)} />
    </Container>
  );
};
