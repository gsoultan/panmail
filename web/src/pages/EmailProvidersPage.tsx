import React, { useState, useEffect } from 'react';
import { Container, Button, Group, Stack, Modal, Box, Text, Select, TextInput, Tabs, Paper } from '@mantine/core';
import { notifications } from '@mantine/notifications';
import { IconChartBar, IconKey, IconSend, IconPlus, IconChevronLeft, IconChevronRight, IconSearch, IconFilter } from '@tabler/icons-react';
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import { ProviderList } from '../features/email-providers/components/ProviderList';
import { ProviderForm } from '../features/email-providers/components/ProviderForm';
import { SendEmailModal } from '../features/email-providers/components/SendEmailModal';
import { SendEmailForm } from '../features/email-providers/components/SendEmailForm';
import { EmailOverview } from '../features/email-providers/components/EmailOverview';
import { ChannelHeader } from '../features/channels/ChannelHeader';
import { emailProviderService } from '../features/email-providers/services/emailProvider';
import { ProviderType } from '../api/panmail/v1/provider_type_pb';
import type { EmailProvider } from '../api/panmail/v1/email_provider_pb';
import type { TestEmailProviderResponse } from '../api/panmail/v1/email_provider_service_pb';

export const EmailProvidersPage: React.FC = () => {
  const queryClient = useQueryClient();
  const [isModalOpen, setIsModalOpen] = useState(false);
  const [isSendModalOpen, setIsSendModalOpen] = useState(false);
  const [selectedProvider, setSelectedProvider] = useState<EmailProvider | null>(null);
  const [providerForSend, setProviderForSend] = useState<string | null>(null);
  const [pageToken, setPageToken] = useState<string | undefined>(undefined);
  const [history, setHistory] = useState<string[]>([]);
  const [pageSize, setPageSize] = useState<string | null>('10');
  const [nameSearch, setNameSearch] = useState('');
  const [typeFilter, setTypeFilter] = useState<string | null>(null);
  const [tab, setTab] = useState<string | null>('providers');

  useEffect(() => {
    setPageToken(undefined);
    setHistory([]);
  }, [pageSize, nameSearch, typeFilter]);

  const { data } = useQuery({
    queryKey: ['emailProviders', pageToken, pageSize, nameSearch, typeFilter],
    queryFn: () => emailProviderService.listProviders(
      Number(pageSize),
      pageToken,
      nameSearch,
      typeFilter ? Number(typeFilter) : undefined
    ),
  });

  const providers = data?.providers ?? [];
  const nextPageToken = data?.nextPageToken;

  const handleNext = () => {
    if (nextPageToken) {
      setHistory([...history, pageToken ?? '']);
      setPageToken(nextPageToken);
    }
  };

  const handlePrev = () => {
    const newHistory = [...history];
    const prev = newHistory.pop();
    setHistory(newHistory);
    setPageToken(prev === '' ? undefined : prev);
  };

  const createMutation = useMutation({
    mutationFn: (values: any) => emailProviderService.createProvider(values),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['emailProviders'] });
      notifications.show({ title: 'Success', message: 'Email provider created successfully', color: 'green' });
      setIsModalOpen(false);
    },
    onError: (error: any) => {
      notifications.show({ title: 'Error', message: error.message || 'Failed to create provider', color: 'red' });
    },
  });

  const updateMutation = useMutation({
    mutationFn: (values: any) => emailProviderService.updateProvider(selectedProvider!.id, values),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['emailProviders'] });
      notifications.show({ title: 'Success', message: 'Email provider updated successfully', color: 'green' });
      setIsModalOpen(false);
      setSelectedProvider(null);
    },
    onError: (error: any) => {
      notifications.show({ title: 'Error', message: error.message || 'Failed to update provider', color: 'red' });
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => emailProviderService.deleteProvider(id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['emailProviders'] });
      notifications.show({ title: 'Success', message: 'Email provider deleted successfully', color: 'green' });
    },
    onError: (error: any) => {
      notifications.show({ title: 'Error', message: error.message || 'Failed to delete provider', color: 'red' });
    },
  });

  const testMutation = useMutation({
    mutationFn: (id: string) => emailProviderService.testProvider(id),
    onSuccess: (res: TestEmailProviderResponse) => {
      if (res.success) {
        notifications.show({ title: 'Success', message: 'Connection test passed!', color: 'green' });
      } else {
        notifications.show({ title: 'Test Failed', message: res.errorMessage, color: 'red' });
      }
    },
    onError: (error: any) => {
      notifications.show({ title: 'Error', message: error.message || 'Failed to test provider', color: 'red' });
    },
  });

  const testConfigMutation = useMutation({
    mutationFn: (values: any) => emailProviderService.testProviderConfig(values),
    onSuccess: (res: TestEmailProviderResponse) => {
      if (res.success) {
        notifications.show({ title: 'Success', message: 'Connection test passed!', color: 'green' });
      } else {
        notifications.show({ title: 'Test Failed', message: res.errorMessage, color: 'red' });
      }
    },
    onError: (error: any) => {
      notifications.show({ title: 'Error', message: error.message || 'Failed to test configuration', color: 'red' });
    },
  });

  const sendMutation = useMutation({
    mutationFn: (values: any) => emailProviderService.sendEmail(values),
    onSuccess: () => {
      notifications.show({ title: 'Success', message: 'Email sent successfully!', color: 'green' });
      setIsSendModalOpen(false);
      setProviderForSend(null);
    },
    onError: (error: any) => {
      notifications.show({ title: 'Error', message: error.message || 'Failed to send email', color: 'red' });
    },
  });

  const handleCreate = () => {
    setSelectedProvider(null);
    setIsModalOpen(true);
  };

  const handleEdit = (provider: EmailProvider) => {
    setSelectedProvider(provider);
    setIsModalOpen(true);
  };

  const handleSendTest = (id: string) => {
    setProviderForSend(id);
    setIsSendModalOpen(true);
  };

  const handleSubmit = (values: any) => {
    if (selectedProvider) {
      updateMutation.mutate(values);
    } else {
      createMutation.mutate(values);
    }
  };

  return (
    <Container size="xl" py="xl">
      <Stack gap="xl">
        <ChannelHeader
          channel="email"
          description="Send and receive email through SMTP, SendGrid, Amazon SES, Postmark and Mailgun, and read mailboxes over IMAP or POP3."
          actions={
            <Button onClick={handleCreate} leftSection={<IconPlus size={18} />} color="brand" radius="md">
              Add provider
            </Button>
          }
        />

        <Tabs value={tab} onChange={setTab} keepMounted={false}>
          <Tabs.List>
            <Tabs.Tab value="overview" leftSection={<IconChartBar size={16} />}>Overview</Tabs.Tab>
            <Tabs.Tab value="providers" leftSection={<IconKey size={16} />}>Providers</Tabs.Tab>
            <Tabs.Tab value="send" leftSection={<IconSend size={16} />}>Send</Tabs.Tab>
          </Tabs.List>

          <Box pt="lg">
          <Tabs.Panel value="overview"><EmailOverview /></Tabs.Panel>

          <Tabs.Panel value="send">
            <Paper withBorder radius="md" p="xl">
              <SendEmailForm onSubmit={(values) => sendMutation.mutate(values)} loading={sendMutation.isPending} />
            </Paper>
          </Tabs.Panel>

          <Tabs.Panel value="providers">
          <Stack gap="md">
          <Group gap="sm" wrap="wrap">
            <TextInput
              aria-label="Search providers"
              placeholder="Search by name"
              leftSection={<IconSearch size={14} />}
              value={nameSearch}
              onChange={(e) => setNameSearch(e.currentTarget.value)}
              style={{ flex: '1 1 220px' }}
            />
            <Select
              aria-label="Service"
              placeholder="Any service"
              leftSection={<IconFilter size={14} />}
              clearable
              data={[
                { group: 'Send', items: [
                  { label: 'SMTP', value: ProviderType.SMTP.toString() },
                  { label: 'SendGrid', value: ProviderType.SENDGRID.toString() },
                  { label: 'Amazon SES', value: ProviderType.SES.toString() },
                  { label: 'Postmark', value: ProviderType.POSTMARK.toString() },
                  { label: 'Mailgun', value: ProviderType.MAILGUN.toString() },
                ] },
                { group: 'Receive', items: [
                  { label: 'IMAP', value: ProviderType.IMAP.toString() },
                  { label: 'POP3', value: ProviderType.POP3.toString() },
                ] },
              ]}
              value={typeFilter}
              onChange={setTypeFilter}
              w={180}
            />
            <Select
              aria-label="Rows per page"
              data={['10', '20', '50', '100'].map(v => ({ value: v, label: `${v} per page` }))}
              value={pageSize}
              onChange={setPageSize}
              allowDeselect={false}
              w={140}
            />
          </Group>
        <Box pos="relative">
          <ProviderList
            providers={providers}
            onEdit={handleEdit}
            onDelete={(id) => deleteMutation.mutate(id)}
            onTest={(id) => testMutation.mutate(id)}
            onSendTest={handleSendTest}
          />
          
          {(nextPageToken || history.length > 0) && (
            <Group justify="space-between" align="center" mt="md">
              <Text size="sm" c="dimmed" fw={500}>
                Showing page <Text span fw={700} c="brand">{history.length + 1}</Text>
              </Text>
              <Group gap="xs">
                <Button 
                  variant="light" 
                  onClick={handlePrev} 
                  disabled={history.length === 0}
                  leftSection={<IconChevronLeft size={14} />}
                  size="xs"
                  radius="md"
                >
                  Previous
                </Button>
                <Button 
                  variant="light" 
                  onClick={handleNext} 
                  disabled={!nextPageToken}
                  rightSection={<IconChevronRight size={14} />}
                  size="xs"
                  radius="md"
                >
                  Next
                </Button>
              </Group>
            </Group>
          )}
        </Box>
          </Stack>
          </Tabs.Panel>
          </Box>
        </Tabs>
      </Stack>

      <Modal
        opened={isModalOpen}
        onClose={() => setIsModalOpen(false)}
        title={
          <Text fw={800} size="lg">
            {selectedProvider ? 'Edit Email Provider' : 'Add Email Provider'}
          </Text>
        }
        size="lg"
        radius="md"
      >
        <ProviderForm
          initialValues={selectedProvider}
          onSubmit={handleSubmit}
          onTest={(values) => testConfigMutation.mutate(values)}
          loading={createMutation.isPending || updateMutation.isPending}
          testing={testConfigMutation.isPending}
        />
      </Modal>

      <SendEmailModal
        opened={isSendModalOpen}
        onClose={() => setIsSendModalOpen(false)}
        initialProviderId={providerForSend || undefined}
        onSubmit={(values) => sendMutation.mutate(values)}
        loading={sendMutation.isPending}
      />
    </Container>
  );
};
