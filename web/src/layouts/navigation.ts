import type React from 'react';
import { CHANNELS as DELIVERY_CHANNELS } from '../features/channels/channels';
import {
  IconArchive,
  IconChartBar,
  IconFilter,
  IconHistory,
  IconInbox,
  IconLayoutDashboard,
  IconSend,
  IconShieldCancel,
  IconTemplate,
  IconWebhook,
} from '@tabler/icons-react';

export interface NavLinkDef {
  icon: React.FC<any>;
  label: string;
  to: string;
}

export interface NavSectionDef {
  title: string;
  links: NavLinkDef[];
}

/** One sidebar entry per delivery channel; see features/channels. */
export const CHANNELS: NavLinkDef[] = DELIVERY_CHANNELS.map(c => ({ icon: c.icon, label: c.label, to: c.to }));

/**
 * The tenant-level sidebar, top to bottom. Administration and Help depend on
 * the signed-in role and are added by the layout.
 */
export const NAV_SECTIONS: NavSectionDef[] = [
  {
    title: 'Overview',
    links: [
      { icon: IconLayoutDashboard, label: 'Dashboard', to: '/dashboard' },
      { icon: IconChartBar, label: 'Analytics', to: '/analytics' },
      { icon: IconHistory, label: 'Activity Logs', to: '/logs' },
      { icon: IconArchive, label: 'Archives', to: '/archives' },
    ],
  },
  { title: 'Channels', links: CHANNELS },
  {
    // What happens to a message whichever channel carries it: what it says,
    // what comes back in, and what stops it from going out.
    title: 'Messaging',
    links: [
      { icon: IconTemplate, label: 'Templates', to: '/templates' },
      { icon: IconInbox, label: 'Inbound', to: '/inbound' },
      { icon: IconFilter, label: 'Filtering', to: '/filters' },
      { icon: IconShieldCancel, label: 'Suppressions', to: '/suppressions' },
    ],
  },
  {
    title: 'Developers',
    links: [
      { icon: IconWebhook, label: 'Webhooks', to: '/webhooks' },
      { icon: IconSend, label: 'Test Send', to: '/test-delivery' },
    ],
  },
];

/** A link is active on its own page and on any page beneath it. */
export const isActivePath = (pathname: string, to: string): boolean =>
  pathname === to || pathname.startsWith(`${to}/`);
