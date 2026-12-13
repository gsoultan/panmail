import React, { useState } from 'react';
import { Box, Button, Container, Stack, Tabs } from '@mantine/core';
import { IconChartBar, IconKey, IconMessages, IconSend, IconTemplate } from '@tabler/icons-react';
import { ReportPanel } from '../features/whatsapp/components/ReportPanel';
import { SendPanel } from '../features/whatsapp/components/SendPanel';
import { ProvidersPanel } from '../features/whatsapp/components/ProvidersPanel';
import { TemplatesPanel } from '../features/whatsapp/components/TemplatesPanel';
import { InboxPanel, type TemplateTarget } from '../features/whatsapp/components/InboxPanel';
import { MessageDrawer } from '../features/whatsapp/components/MessageDrawer';
import { ChannelHeader } from '../features/channels/ChannelHeader';

export const WhatsAppPage: React.FC = () => {
  const [tab, setTab] = useState<string | null>('report');
  const [messageId, setMessageId] = useState<string | null>(null);
  // A customer the Inbox handed over, for the Send tab to start from.
  const [target, setTarget] = useState<TemplateTarget | null>(null);

  return (
    <Container size="xl" py="xl">
      <Stack gap="xl">
        <ChannelHeader
          channel="whatsapp"
          description="Template messages to one customer or thousands, and two-way chat, through your WhatsApp Business number on Qontak, Meta or Twilio."
          actions={tab !== 'send' && (
            <Button leftSection={<IconSend size={16} />} onClick={() => setTab('send')}>Send a message</Button>
          )}
        />
        <Tabs value={tab} onChange={setTab} keepMounted={false}>
          <Tabs.List>
            <Tabs.Tab value="report" leftSection={<IconChartBar size={16} />}>Overview</Tabs.Tab>
            <Tabs.Tab value="inbox" leftSection={<IconMessages size={16} />}>Inbox</Tabs.Tab>
            <Tabs.Tab value="send" leftSection={<IconSend size={16} />}>Send</Tabs.Tab>
            <Tabs.Tab value="templates" leftSection={<IconTemplate size={16} />}>Templates</Tabs.Tab>
            <Tabs.Tab value="providers" leftSection={<IconKey size={16} />}>Providers</Tabs.Tab>
          </Tabs.List>
          <Box pt="lg">
            <Tabs.Panel value="report"><ReportPanel onOpenMessage={setMessageId} /></Tabs.Panel>
            <Tabs.Panel value="inbox"><InboxPanel onSendTemplate={(to) => { setTarget(to); setTab('send'); }} /></Tabs.Panel>
            <Tabs.Panel value="send">
              <SendPanel key={target ? `${target.providerId}:${target.number}` : 'new'} prefill={target ?? undefined}
                onOpenMessage={setMessageId} onAddProvider={() => setTab('providers')} />
            </Tabs.Panel>
            <Tabs.Panel value="templates"><TemplatesPanel /></Tabs.Panel>
            <Tabs.Panel value="providers"><ProvidersPanel /></Tabs.Panel>
          </Box>
        </Tabs>
      </Stack>
      <MessageDrawer messageId={messageId} onClose={() => setMessageId(null)} />
    </Container>
  );
};
