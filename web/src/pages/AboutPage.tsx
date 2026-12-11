import React from 'react';
import {
  Alert,
  Anchor,
  Badge,
  Box,
  Button,
  Code,
  Container,
  Divider,
  Group,
  Loader,
  Modal,
  Paper,
  SimpleGrid,
  Spoiler,
  Stack,
  Text,
  ThemeIcon,
  Title,
  Tooltip,
  ActionIcon,
  rem,
} from '@mantine/core';
import {
  IconAlertTriangle,
  IconCheck,
  IconCircleCheck,
  IconCopy,
  IconDownload,
  IconExternalLink,
  IconInfoCircle,
  IconMail,
  IconRefresh,
  IconSettings,
} from '@tabler/icons-react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';
import { notifications } from '@mantine/notifications';
import { timestampDate } from '@bufbuild/protobuf/wkt';
import type { Timestamp } from '@bufbuild/protobuf/wkt';
import { systemService } from '../services/system';
import { settingsService } from '../services/settings';
import { UpdateMode } from '../api/panmail/v1/system_settings_pb';
import { UpdateState, type UpdateInfo } from '../api/panmail/v1/system_pb';
import { useAuthStore } from '../store/authStore';
import { accessFor } from '../lib/access';
import { CopyButton } from '../lib/CopyButton';
import { formatVersion, versionLabel } from '../version';
import {
  consoleIsStale,
  installMethodLabel,
  updateInProgress,
  updateStateLabel,
} from '../features/about/updateState';

const formatDate = (ts: Timestamp | undefined) =>
  ts ? timestampDate(ts).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' }) : '';

export const AboutPage: React.FC = () => {
  const { user } = useAuthStore();
  // Checking and installing restart or affect the whole deployment, so they
  // are a super admin's, as the server's policy table says.
  const manageUpdates = accessFor(user?.role).configureDeployment;

  const { data: about, isLoading } = useQuery({
    queryKey: ['about'],
    queryFn: systemService.getAbout,
  });

  return (
    <Container size="lg" py="xl">
      <Stack gap="xl">
        <Box>
          <Group gap="xs" mb={4}>
            <ThemeIcon variant="light" color="brand" size="md">
              <IconInfoCircle size={18} />
            </ThemeIcon>
            <Title order={2} style={{ fontWeight: 800, letterSpacing: rem(-0.5) }}>
              About
            </Title>
          </Group>
          <Text c="dimmed" fw={500}>
            What this gateway is, which version it runs, and whether a newer one is out.
          </Text>
        </Box>

        <Paper withBorder p="xl" radius="md">
          {isLoading ? (
            <Group justify="center" py="xl"><Loader size="sm" /></Group>
          ) : (
            <Stack gap="lg">
              <Group gap="md" wrap="nowrap" align="flex-start">
                <ThemeIcon size={56} radius="md" variant="gradient" gradient={{ from: 'brand.6', to: 'brand.4' }}>
                  <IconMail size={32} />
                </ThemeIcon>
                <Box>
                  <Group gap="xs">
                    <Title order={3} style={{ fontWeight: 900, letterSpacing: rem(-0.5) }}>Panmail Gateway</Title>
                    <Badge variant="light" size="lg" tt="none">{formatVersion(about?.version ?? import.meta.env.VITE_APP_VERSION)}</Badge>
                  </Group>
                  <Text mt="xs" style={{ maxWidth: rem(720) }}>
                    {about?.description}
                  </Text>
                </Box>
              </Group>

              <Divider />

              <SimpleGrid cols={{ base: 1, sm: 2 }} spacing="lg">
                <Detail label="Version" value={formatVersion(about?.version)} />
                <Detail label="Installed as" value={installMethodLabel(about?.installMethod)} />
                <Detail label="License" value={about?.license ?? ''} />
                <Detail
                  label="Source"
                  value={
                    about?.homepage ? (
                      <Anchor href={about.homepage} target="_blank" rel="noreferrer">
                        {about.homepage.replace(/^https:\/\//, '')}
                      </Anchor>
                    ) : ''
                  }
                />
              </SimpleGrid>

              <Divider />

              <Text size="sm" c="dimmed" data-testid="copyright">{about?.copyright}</Text>
            </Stack>
          )}
        </Paper>

        {manageUpdates && <UpdatesPanel serverVersion={about?.version} />}
      </Stack>
    </Container>
  );
};

const Detail: React.FC<{ label: string; value: React.ReactNode }> = ({ label, value }) => (
  <Box>
    <Text size="xs" fw={700} tt="uppercase" c="dimmed">{label}</Text>
    <Text fw={600} mt={2}>{value || '—'}</Text>
  </Box>
);

const UpdatesPanel: React.FC<{ serverVersion?: string }> = ({ serverVersion }) => {
  const queryClient = useQueryClient();
  const [confirming, setConfirming] = React.useState(false);

  const { data: info, isLoading, isFetching } = useQuery({
    queryKey: ['update'],
    queryFn: () => systemService.checkForUpdate(false),
    // While an install runs the gateway restarts under the page, so requests
    // fail for a few seconds; keep asking rather than giving up.
    refetchInterval: (q) => (updateInProgress(q.state.data) ? 3000 : false),
    retry: (count) => count < 30,
    retryDelay: 3000,
  });

  const { data: settings } = useQuery({
    queryKey: ['systemSettings'],
    queryFn: settingsService.getSettings,
  });
  const automatic = settings?.updateMode === UpdateMode.AUTOMATIC;

  // When an install finishes, the gateway is a different version from the one
  // that served this page; read About again so the version above is current.
  const state = info?.progress?.state;
  React.useEffect(() => {
    if (state === UpdateState.SUCCEEDED || state === UpdateState.ROLLED_BACK) {
      queryClient.invalidateQueries({ queryKey: ['about'] });
    }
  }, [state, queryClient]);

  const check = useMutation({
    mutationFn: () => systemService.checkForUpdate(true),
    onSuccess: (data) => {
      queryClient.setQueryData(['update'], data);
      if (data?.checkError) {
        notifications.show({ title: 'Could not check for updates', message: data.checkError, color: 'red' });
      }
    },
    onError: (e: Error) => notifications.show({ title: 'Could not check for updates', message: e.message, color: 'red' }),
  });

  const apply = useMutation({
    mutationFn: (version: string) => systemService.applyUpdate(version),
    onSuccess: (data) => {
      setConfirming(false);
      queryClient.setQueryData(['update'], data);
      queryClient.invalidateQueries({ queryKey: ['update'] });
      notifications.show({ title: 'Update started', message: 'Panmail will restart when the new version is installed.', color: 'blue' });
    },
    onError: (e: Error) => {
      setConfirming(false);
      notifications.show({ title: 'Could not start the update', message: e.message, color: 'red' });
    },
  });

  const inProgress = updateInProgress(info);
  const stale = consoleIsStale(import.meta.env.VITE_APP_VERSION, serverVersion);

  return (
    <Paper withBorder p="xl" radius="md">
      <Stack gap="lg">
        <Group justify="space-between" align="flex-start">
          <Box>
            <Group gap="xs" mb={4}>
              <IconDownload size={18} color="var(--mantine-color-brand-6)" />
              <Text fw={700} size="sm" tt="uppercase">Updates</Text>
            </Group>
            <Text size="sm" c="dimmed">
              {automatic
                ? 'New releases are installed automatically when they are found.'
                : 'New releases are shown here; installing one is your click.'}{' '}
              <Anchor component={Link} to="/settings" size="sm">
                <IconSettings size={14} style={{ verticalAlign: 'text-bottom', marginRight: 4 }} />Change in Settings
              </Anchor>
            </Text>
          </Box>
          <Button
            variant="default"
            leftSection={<IconRefresh size={16} />}
            loading={check.isPending}
            disabled={!info?.checksEnabled || inProgress}
            onClick={() => check.mutate()}
          >
            Check for updates
          </Button>
        </Group>

        {stale && (
          <Alert color="blue" variant="light" icon={<IconInfoCircle size={16} />} title="Reload to finish">
            The gateway now runs {formatVersion(serverVersion)}, but this page is still the {versionLabel} console.{' '}
            <Anchor component="button" onClick={() => window.location.reload()}>Reload</Anchor>
          </Alert>
        )}

        {isLoading ? (
          <Group justify="center" py="md"><Loader size="sm" /></Group>
        ) : !info ? null : (
          <UpdateBody
            info={info}
            inProgress={inProgress}
            refreshing={isFetching}
            onInstall={() => setConfirming(true)}
          />
        )}
      </Stack>

      <Modal opened={confirming} onClose={() => setConfirming(false)} title="Install update" centered>
        <Stack>
          <Text size="sm">
            Install Panmail <strong>{info?.latestVersion}</strong>? The gateway restarts to run it, so
            requests in flight for the next few seconds may fail and be retried by their clients.
            If the new version does not stay up, the current one is reinstalled.
          </Text>
          <Group justify="flex-end">
            <Button variant="default" onClick={() => setConfirming(false)}>Cancel</Button>
            <Button
              leftSection={<IconDownload size={16} />}
              loading={apply.isPending}
              onClick={() => info?.latestVersion && apply.mutate(info.latestVersion)}
            >
              Install and restart
            </Button>
          </Group>
        </Stack>
      </Modal>
    </Paper>
  );
};

const UpdateBody: React.FC<{
  info: UpdateInfo;
  inProgress: boolean;
  refreshing: boolean;
  onInstall: () => void;
}> = ({ info, inProgress, onInstall }) => {
  const progress = info.progress;
  const lastOutcome =
    progress && !inProgress && (progress.state === UpdateState.FAILED || progress.state === UpdateState.ROLLED_BACK || progress.state === UpdateState.SUCCEEDED)
      ? progress
      : undefined;

  return (
    <Stack gap="md">
      {!info.checksEnabled && (
        <Alert color="gray" variant="light" icon={<IconInfoCircle size={16} />}>
          Update checks are turned off on this gateway (<Code>--update-check=false</Code>).
        </Alert>
      )}

      {info.checkError && (
        <Alert color="orange" variant="light" icon={<IconAlertTriangle size={16} />} title="The last check failed">
          {info.checkError}
        </Alert>
      )}

      {inProgress && progress && (
        <Alert color="blue" variant="light" icon={<Loader size={16} />} title={updateStateLabel(progress.state)}>
          {progress.message || `Updating ${progress.fromVersion} to ${progress.toVersion}`}
        </Alert>
      )}

      {lastOutcome && (
        <Alert
          color={lastOutcome.state === UpdateState.SUCCEEDED ? 'green' : 'red'}
          variant="light"
          icon={lastOutcome.state === UpdateState.SUCCEEDED ? <IconCheck size={16} /> : <IconAlertTriangle size={16} />}
          title={`${updateStateLabel(lastOutcome.state)}${lastOutcome.toVersion ? ` (${lastOutcome.toVersion})` : ''}`}
        >
          <Text size="sm">{lastOutcome.message}</Text>
          <Text size="xs" c="dimmed" mt={4}>
            {[lastOutcome.requestedBy && `Requested by ${lastOutcome.requestedBy}`, formatDate(lastOutcome.updatedAt)].filter(Boolean).join(' · ')}
          </Text>
        </Alert>
      )}

      {info.updateAvailable ? (
        <Paper withBorder p="md" radius="md" bg="light-dark(var(--mantine-color-brand-0), var(--mantine-color-dark-6))">
          <Stack gap="sm">
            <Group justify="space-between" align="flex-start">
              <Box>
                <Group gap="xs">
                  <Badge color="brand">Update available</Badge>
                  <Text fw={700}>Panmail {formatVersion(info.latestVersion)}</Text>
                </Group>
                <Text size="sm" c="dimmed" mt={4}>
                  You run {formatVersion(info.currentVersion)}.
                  {info.publishedAt ? ` Released ${formatDate(info.publishedAt)}.` : ''}{' '}
                  {info.releaseUrl && (
                    <Anchor href={info.releaseUrl} target="_blank" rel="noreferrer" size="sm">
                      Release page <IconExternalLink size={12} />
                    </Anchor>
                  )}
                </Text>
              </Box>
              {info.canApply && (
                <Button leftSection={<IconDownload size={16} />} onClick={onInstall} disabled={inProgress}>
                  Install update
                </Button>
              )}
            </Group>

            {info.releaseNotes && (
              <Spoiler maxHeight={140} showLabel="Show all release notes" hideLabel="Show less">
                <Text size="sm" style={{ whiteSpace: 'pre-wrap' }} ff="monospace">
                  {info.releaseNotes.replace(/\r\n/g, '\n').trim()}
                </Text>
              </Spoiler>
            )}

            {!info.canApply && (
              <Stack gap={6}>
                {info.cannotApplyReason && <Text size="sm">{info.cannotApplyReason}</Text>}
                {info.upgradeCommand && (
                  <Group gap="xs" wrap="nowrap">
                    <Code block style={{ flex: 1 }}>{info.upgradeCommand}</Code>
                    <CopyButton value={info.upgradeCommand}>
                      {({ copied, copy }) => (
                        <Tooltip label={copied ? 'Copied' : 'Copy'}>
                          <ActionIcon variant="default" onClick={copy} aria-label="Copy command">
                            {copied ? <IconCheck size={16} /> : <IconCopy size={16} />}
                          </ActionIcon>
                        </Tooltip>
                      )}
                    </CopyButton>
                  </Group>
                )}
              </Stack>
            )}
          </Stack>
        </Paper>
      ) : info.latestVersion ? (
        <Group gap="xs">
          <IconCircleCheck size={20} color="var(--mantine-color-green-6)" />
          <Text size="sm">
            You are running the latest release ({formatVersion(info.latestVersion)}).
          </Text>
        </Group>
      ) : info.checksEnabled && !info.checkError ? (
        <Text size="sm" c="dimmed">Not checked yet. Click Check for updates to ask GitHub now.</Text>
      ) : null}

      {info.checkedAt && (
        <Text size="xs" c="dimmed">Last checked {formatDate(info.checkedAt)}</Text>
      )}
    </Stack>
  );
};
