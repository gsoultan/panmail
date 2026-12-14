import React from 'react';
import { ActionIcon, Group, Text, TextInput, Tooltip, rem } from '@mantine/core';
import { IconCheck, IconCopy } from '@tabler/icons-react';
import { CopyButton } from './CopyButton';

/**
 * The ID a provider is addressed by from the API and the SDK, in a table
 * cell: small monospace text with a copy button, the same on every channel.
 */
export const ProviderIdCell: React.FC<{ id: string; label?: string }> = ({ id, label = 'provider ID' }) => (
  <Group gap="xs" wrap="nowrap">
    <Text size="xs" c="dimmed" ff="monospace" style={{ fontSize: rem(10), whiteSpace: 'nowrap' }}>{id}</Text>
    <CopyButton value={id}>
      {({ copied, copy }) => (
        <Tooltip label={copied ? 'Copied' : 'Copy ID'} withArrow>
          <ActionIcon color={copied ? 'teal' : 'gray'} variant="subtle" onClick={copy} size="xs" aria-label={`Copy ${label}`}>
            {copied ? <IconCheck size={12} stroke={2} /> : <IconCopy size={12} stroke={2} />}
          </ActionIcon>
        </Tooltip>
      )}
    </CopyButton>
  </Group>
);

/** The same ID as a read-only field, for the top of an edit form. */
export const ProviderIdField: React.FC<{ id: string; label?: string; description?: string }> = ({
  id, label = 'Provider ID', description = 'Pass this as provider_id when sending through the API or SDK.',
}) => (
  <TextInput
    label={label}
    description={description}
    value={id}
    readOnly
    variant="filled"
    styles={{ input: { fontFamily: 'monospace' } }}
    rightSection={
      <CopyButton value={id}>
        {({ copied, copy }) => (
          <Tooltip label={copied ? 'Copied' : 'Copy ID'} withArrow>
            <ActionIcon color={copied ? 'teal' : 'gray'} variant="subtle" onClick={copy} aria-label={`Copy ${label.toLowerCase()}`}>
              {copied ? <IconCheck size={16} /> : <IconCopy size={16} />}
            </ActionIcon>
          </Tooltip>
        )}
      </CopyButton>
    }
  />
);
