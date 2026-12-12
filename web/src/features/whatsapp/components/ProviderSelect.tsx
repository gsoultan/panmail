import React, { useEffect } from 'react';
import { Select } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { whatsappService } from '../services/whatsapp';

interface ProviderSelectProps {
  value: string | null;
  onChange: (id: string | null) => void;
  /** Offer "All numbers" as an empty value, for reports and lists. */
  allowAll?: boolean;
  label?: string;
}

/** Which WhatsApp number a tab works on. Picks the first one when nothing is
 *  chosen and "all" is not offered. */
export const ProviderSelect: React.FC<ProviderSelectProps> = ({ value, onChange, allowAll, label = 'Number' }) => {
  const { data } = useQuery({ queryKey: ['whatsapp-providers'], queryFn: () => whatsappService.listProviders() });
  const providers = data?.providers ?? [];
  const first = data?.providers[0]?.id;
  useEffect(() => {
    if (!allowAll && !value && first) onChange(first);
  }, [allowAll, value, first, onChange]);
  const options = providers.map((p) => ({ value: p.id, label: `${p.name} · ${p.phoneNumber}` }));
  return (
    <Select label={label} w={300} allowDeselect={false}
      data={allowAll ? [{ value: '', label: 'All numbers' }, ...options] : options}
      value={value ?? (allowAll ? '' : null)}
      onChange={(v) => onChange(v || null)} />
  );
};
