import React, { useState } from 'react';
import { ActionIcon, Code, Group, ScrollArea, SegmentedControl, Select, Stack, Text, Tooltip, rem } from '@mantine/core';
import { IconCheck, IconCopy } from '@tabler/icons-react';
import { ProviderResponseKind, type ProviderResponse } from '../api/panmail/v1/common_pb';
import { CopyButton } from './CopyButton';
import { prettyJson, responseNote } from './providerResponse';

/** One recipient of a send, and what the provider answered about it. */
export interface ResponseGroup {
  id: string;
  label: string;
  responses: ProviderResponse[];
}

interface ProviderResponsesProps {
  groups: ResponseGroup[];
  /** Whether the channel's providers say later what became of a message. */
  withResult?: boolean;
  /** What a group is, above the picker when there are several. */
  groupLabel?: string;
  /** On while answers may still come: nothing saved reads as nothing yet. */
  pending?: boolean;
  /** Off where the section already has a title, such as a tab. */
  heading?: boolean;
}

/**
 * What a provider answered about a send, as it came: the same section on
 * every channel, for when the outcome alone does not explain a failure.
 */
export const ProviderResponses: React.FC<ProviderResponsesProps> = ({
  groups, withResult = false, groupLabel = 'Recipient', heading = true, pending = false,
}) => {
  const [groupId, setGroupId] = useState<string | null>(null);
  const [picked, setPicked] = useState<'result' | 'send' | null>(null);

  const group = groups.find((g) => g.id === groupId) ?? groups[0];
  const of = (kind: ProviderResponseKind) => group?.responses.find((r) => r.kind === kind);
  const result = withResult ? of(ProviderResponseKind.DELIVERY) : undefined;
  const send = of(ProviderResponseKind.SEND);
  // Until someone picks: the delivery result, which is the later news.
  const view = withResult ? picked ?? (result || !send ? 'result' : 'send') : 'send';
  const shown = view === 'result' ? result : send;
  const body = shown ? prettyJson(shown.body) : '';

  return (
    <Stack gap="xs">
      {heading && <Text fw={700}>Provider response</Text>}
      {groups.length > 1 && (
        <Select
          label={groupLabel}
          size="xs"
          data={groups.map((g) => ({ value: g.id, label: g.label }))}
          value={group?.id ?? null}
          onChange={setGroupId}
          allowDeselect={false}
          searchable
          limit={100}
        />
      )}
      {withResult && (
        <SegmentedControl
          size="xs"
          aria-label="Which response"
          value={view}
          onChange={(v) => setPicked(v as 'result' | 'send')}
          data={[{ value: 'result', label: 'Delivery result' }, { value: 'send', label: 'Send response' }]}
          style={{ alignSelf: 'flex-start' }}
        />
      )}
      {shown ? (
        <>
          <Group justify="space-between" wrap="nowrap">
            <Text size="xs" c="dimmed">{responseNote(shown)}</Text>
            {body && (
              <CopyButton value={body}>
                {({ copied, copy }) => (
                  <Tooltip label={copied ? 'Copied' : 'Copy response'} withArrow>
                    <ActionIcon color={copied ? 'teal' : 'gray'} variant="subtle" onClick={copy} aria-label="Copy response">
                      {copied ? <IconCheck size={16} /> : <IconCopy size={16} />}
                    </ActionIcon>
                  </Tooltip>
                )}
              </CopyButton>
            )}
          </Group>
          {body ? (
            <ScrollArea.Autosize mah={rem(360)}>
              <Code block style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-word', fontSize: rem(11) }}>{body}</Code>
            </ScrollArea.Autosize>
          ) : (
            <Text size="sm" c="dimmed">The provider answered with no text.</Text>
          )}
        </>
      ) : (
        <Text size="sm" c="dimmed">
          {!pending ? 'No response saved.' : view === 'result' && send ? 'No delivery result yet.' : 'No answer from the provider yet.'}
        </Text>
      )}
    </Stack>
  );
};
