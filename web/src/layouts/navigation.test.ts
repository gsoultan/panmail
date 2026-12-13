import { describe, expect, test } from 'bun:test';
import { CHANNELS, NAV_SECTIONS, isActivePath } from './navigation';

describe('sidebar navigation', () => {
  test('groups delivery channels apart from what they share', () => {
    expect(NAV_SECTIONS.map(s => s.title)).toEqual(['Overview', 'Channels', 'Messaging', 'Developers']);
    expect(CHANNELS.map(c => c.label)).toEqual(['Email', 'Push', 'WhatsApp', 'Telegram']);
    for (const c of CHANNELS) expect(c.to.startsWith('/channels/')).toBe(true);
  });

  test('links each page once', () => {
    const paths = NAV_SECTIONS.flatMap(s => s.links.map(l => l.to));
    expect(new Set(paths).size).toBe(paths.length);
  });

  test('keeps a link active on the pages beneath it', () => {
    expect(isActivePath('/templates', '/templates')).toBe(true);
    expect(isActivePath('/templates/42/edit', '/templates')).toBe(true);
    expect(isActivePath('/templates-archive', '/templates')).toBe(false);
    expect(isActivePath('/channels/push', '/channels/email')).toBe(false);
  });
});
