import type React from 'react';
import { IconBellRinging, IconBrandTelegram, IconBrandWhatsapp, IconMail } from '@tabler/icons-react';

export type ChannelKey = 'email' | 'push' | 'whatsapp' | 'telegram';

export interface Channel {
  key: ChannelKey;
  label: string;
  /** A Mantine colour name, used for the channel's dot, chips and chart series. */
  color: string;
  icon: React.FC<any>;
  /** The channel's console page. */
  to: string;
}

/**
 * Every way Panmail delivers a message, in the order the console lists them.
 * The sidebar, the dashboard's channel cards and every channel filter read
 * this list, so a new channel (WhatsApp, Telegram, SMS…) is one entry here
 * plus its page under /channels.
 */
export const CHANNELS: Channel[] = [
  { key: 'email', label: 'Email', color: 'blue', icon: IconMail, to: '/channels/email' },
  { key: 'push', label: 'Push', color: 'orange', icon: IconBellRinging, to: '/channels/push' },
  { key: 'whatsapp', label: 'WhatsApp', color: 'green', icon: IconBrandWhatsapp, to: '/channels/whatsapp' },
  { key: 'telegram', label: 'Telegram', color: 'cyan', icon: IconBrandTelegram, to: '/channels/telegram' },
];

export const channelByKey = (key: ChannelKey): Channel =>
  CHANNELS.find(c => c.key === key) ?? CHANNELS[0];

/** A channel filter's value: one channel, or every channel. */
export type ChannelFilter = ChannelKey | 'all';

export const CHANNEL_FILTER_OPTIONS: { value: ChannelFilter; label: string }[] = [
  { value: 'all', label: 'All channels' },
  ...CHANNELS.map(c => ({ value: c.key as ChannelFilter, label: c.label })),
];
