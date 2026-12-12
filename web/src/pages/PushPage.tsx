import React, { useState } from 'react';
import { Box, Button, Container, Stack, Tabs } from '@mantine/core';
import { IconChartBar, IconKey, IconSend, IconBan } from '@tabler/icons-react';
import { ReportPanel } from '../features/push/components/ReportPanel';
import { SendPushPanel } from '../features/push/components/SendPushPanel';
import { ProvidersPanel } from '../features/push/components/ProvidersPanel';
import { InvalidTokensPanel } from '../features/push/components/InvalidTokensPanel';
import { MessageDrawer } from '../features/push/components/MessageDrawer';
import { ChannelHeader } from '../features/channels/ChannelHeader';

export const PushPage: React.FC = () => {
  const [tab, setTab] = useState<string | null>('report');
  const [messageId, setMessageId] = useState<string | null>(null);

  return (
    <Container size="xl" py="xl">
      <Stack gap="xl">
        <ChannelHeader
          channel="push"
          description="Notifications to Android, iOS and web apps through Firebase Cloud Messaging: what was accepted, what failed and why."
          actions={tab !== 'send' && (
            <Button leftSection={<IconSend size={16} />} onClick={() => setTab('send')}>Send a push</Button>
          )}
        />
        <Tabs value={tab} onChange={setTab} keepMounted={false}>
          <Tabs.List>
            <Tabs.Tab value="report" leftSection={<IconChartBar size={16} />}>Overview</Tabs.Tab>
            <Tabs.Tab value="providers" leftSection={<IconKey size={16} />}>Providers</Tabs.Tab>
            <Tabs.Tab value="send" leftSection={<IconSend size={16} />}>Send</Tabs.Tab>
            <Tabs.Tab value="tokens" leftSection={<IconBan size={16} />}>Invalid tokens</Tabs.Tab>
          </Tabs.List>
          <Box pt="lg">
            <Tabs.Panel value="report"><ReportPanel onOpenMessage={setMessageId} /></Tabs.Panel>
            <Tabs.Panel value="providers"><ProvidersPanel /></Tabs.Panel>
            <Tabs.Panel value="send">
              <SendPushPanel onOpenMessage={setMessageId} onAddProvider={() => setTab('providers')} />
            </Tabs.Panel>
            <Tabs.Panel value="tokens"><InvalidTokensPanel /></Tabs.Panel>
          </Box>
        </Tabs>
      </Stack>
      <MessageDrawer messageId={messageId} onClose={() => setMessageId(null)} />
    </Container>
  );
};
