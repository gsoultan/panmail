import type React from 'react';
import {
  IconArchive,
  IconBellRinging,
  IconChartBar,
  IconFilter,
  IconHistory,
  IconInbox,
  IconLayoutDashboard,
  IconMail,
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

/**
 * Every way Panmail can deliver a message. Each channel owns its providers
 * and its own console page; everything else in the sidebar is shared by all
 * of them. A new channel (WhatsApp, Telegram, SMS…) is one entry here plus its
 * route under /channels.
 */
export const CHANNELS: NavLinkDef[] = [
  { icon: IconMail, label: 'Email', to: '/channels/email' },
  { icon: IconBellRinging, label: 'Push', to: '/channels/push' },
];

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
