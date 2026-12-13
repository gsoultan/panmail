import React, { useState } from 'react';
import { Box, Button, Container, Stack, Tabs } from '@mantine/core';
import { IconChartBar, IconMessages, IconRobot, IconSend } from '@tabler/icons-react';
import { ReportPanel } from '../features/telegram/components/ReportPanel';
import { SendPanel } from '../features/telegram/components/SendPanel';
import { BotsPanel } from '../features/telegram/components/BotsPanel';
import { InboxPanel, type ChatTarget } from '../features/telegram/components/InboxPanel';
import { MessageDrawer } from '../features/telegram/components/MessageDrawer';
import { ChannelHeader } from '../features/channels/ChannelHeader';

export const TelegramPage: React.FC = () => {
  const [tab, setTab] = useState<string | null>('report');
  const [messageId, setMessageId] = useState<string | null>(null);
  // A chat the Inbox handed over, for the Send tab to start from.
  const [target, setTarget] = useState<ChatTarget | null>(null);

  return (
    <Container size="xl" py="xl">
      <Stack gap="xl">
        <ChannelHeader
          channel="telegram"
          description="Messages, files and buttons to people, groups and channels, and two-way chat, through your Telegram bots."
          actions={tab !== 'send' && (
            <Button leftSection={<IconSend size={16} />} onClick={() => setTab('send')}>Send a message</Button>
          )}
        />
        <Tabs value={tab} onChange={setTab} keepMounted={false}>
          <Tabs.List>
            <Tabs.Tab value="report" leftSection={<IconChartBar size={16} />}>Overview</Tabs.Tab>
            <Tabs.Tab value="inbox" leftSection={<IconMessages size={16} />}>Inbox</Tabs.Tab>
            <Tabs.Tab value="send" leftSection={<IconSend size={16} />}>Send</Tabs.Tab>
            <Tabs.Tab value="bots" leftSection={<IconRobot size={16} />}>Bots</Tabs.Tab>
          </Tabs.List>
          <Box pt="lg">
            <Tabs.Panel value="report"><ReportPanel onOpenMessage={setMessageId} /></Tabs.Panel>
            <Tabs.Panel value="inbox"><InboxPanel onSendTo={(to) => { setTarget(to); setTab('send'); }} /></Tabs.Panel>
            <Tabs.Panel value="send">
              <SendPanel key={target ? `${target.botId}:${target.chatId}` : 'new'} prefill={target ?? undefined}
                onOpenMessage={setMessageId} onAddBot={() => setTab('bots')} />
            </Tabs.Panel>
            <Tabs.Panel value="bots"><BotsPanel /></Tabs.Panel>
          </Box>
        </Tabs>
      </Stack>
      <MessageDrawer messageId={messageId} onClose={() => setMessageId(null)} />
    </Container>
  );
};
