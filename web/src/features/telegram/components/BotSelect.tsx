import React, { useEffect } from 'react';
import { Select } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { telegramService } from '../services/telegram';

interface BotSelectProps {
  value: string | null;
  onChange: (id: string | null) => void;
  /** Offer "All bots" as an empty value, for reports and lists. */
  allowAll?: boolean;
  label?: string;
}

/** Which bot a tab works on. Picks the first one when nothing is chosen and
 *  "all" is not offered. */
export const BotSelect: React.FC<BotSelectProps> = ({ value, onChange, allowAll, label = 'Bot' }) => {
  const { data } = useQuery({ queryKey: ['telegram-bots'], queryFn: () => telegramService.listBots() });
  const bots = data?.bots ?? [];
  const first = data?.bots[0]?.id;
  useEffect(() => {
    if (!allowAll && !value && first) onChange(first);
  }, [allowAll, value, first, onChange]);
  const options = bots.map((b) => ({ value: b.id, label: `${b.name} · @${b.username}` }));
  return (
    <Select label={label} w={300} allowDeselect={false}
      data={allowAll ? [{ value: '', label: 'All bots' }, ...options] : options}
      value={value ?? (allowAll ? '' : null)}
      onChange={(v) => onChange(v || null)} />
  );
};
