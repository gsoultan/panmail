import React from 'react';
import { Container, Group, Stack, Tabs, Text, ThemeIcon, Title, rem } from '@mantine/core';
import { IconFilter, IconShieldCheck } from '@tabler/icons-react';
import { ReviewQueue } from '../features/filters/components/ReviewQueue';
import { RuleList } from '../features/filters/components/RuleList';
import { ChannelScope } from '../features/channels/ChannelScope';

export const FiltersPage: React.FC = () => (
  <Container size="xl" py="xl">
    <Stack gap="xl">
      <Stack gap={4}>
        <Group gap="xs">
          <ThemeIcon variant="light" color="brand" size="md"><IconFilter size={18} /></ThemeIcon>
          <Title order={2} style={{ fontWeight: 800, letterSpacing: rem(-0.5) }}>Filtering</Title>
        </Group>
        <Text c="light-dark(var(--mantine-color-gray-7), var(--mantine-color-dark-1))" fw={500}>
          Rules decide what happens to mail on the way in and on the way out. Anything held
          waits here until somebody releases or rejects it.
        </Text>
        <ChannelScope channels={['email']} />
      </Stack>

      {/* The queue leads, because it is the tab with work waiting in it. */}
      <Tabs defaultValue="review" radius="md">
        <Tabs.List mb="md">
          <Tabs.Tab value="review" leftSection={<IconFilter size={16} />}>Review queue</Tabs.Tab>
          <Tabs.Tab value="rules" leftSection={<IconShieldCheck size={16} />}>Rules</Tabs.Tab>
        </Tabs.List>

        <Tabs.Panel value="review"><ReviewQueue /></Tabs.Panel>
        <Tabs.Panel value="rules"><RuleList /></Tabs.Panel>
      </Tabs>
    </Stack>
  </Container>
);
