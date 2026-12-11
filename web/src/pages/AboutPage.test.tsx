import { afterEach, describe, expect, mock, test } from 'bun:test';
import React from 'react';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { MantineProvider } from '@mantine/core';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { InstallMethod, UpdateState } from '../api/panmail/v1/system_pb';
import { UserRole } from '../api/panmail/v1/auth_pb';
import { UpdateMode } from '../api/panmail/v1/system_settings_pb';

/**
 * The About page against a stubbed service: the copyright line appears exactly
 * as given, an available update can be installed where the server says it can,
 * and elsewhere the page offers the command instead of a button.
 */

const COPYRIGHT = 'Copyright © 2026 Gembit Soultan Shirazi <gembit.soultan@gmail.com>';
let canApply = true;
const applied: string[] = [];

mock.module('../services/system', () => ({
  systemService: {
    getAbout: async () => ({
      version: '2.2.6',
      description: 'Panmail is a high-performance, self-hosted email gateway.',
      copyright: COPYRIGHT,
      license: 'MIT License',
      homepage: 'https://github.com/gsoultan/panmail',
      installMethod: InstallMethod.DEB,
    }),
    checkForUpdate: async () => ({
      currentVersion: '2.2.6',
      latestVersion: '2.2.7',
      updateAvailable: true,
      releaseUrl: 'https://github.com/gsoultan/panmail/releases/tag/v2.2.7',
      releaseNotes: 'Fixes',
      checksEnabled: true,
      canApply,
      cannotApplyReason: canApply ? '' : 'Panmail is running in a container.',
      upgradeCommand: 'docker build ...',
      progress: { state: UpdateState.IDLE },
    }),
    applyUpdate: async (v: string) => { applied.push(v); return null; },
  },
}));

mock.module('../services/settings', () => ({
  settingsService: { getSettings: async () => ({ updateMode: UpdateMode.MANUAL }) },
}));

mock.module('@tanstack/react-router', () => ({
  Link: ({ children }: { children: React.ReactNode }) => <a>{children}</a>,
}));

const { useAuthStore } = await import('../store/authStore');
const { AboutPage } = await import('./AboutPage');

const renderPage = async (role: UserRole) => {
  useAuthStore.setState({ user: { role } as any });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <MantineProvider>
        <AboutPage />
      </MantineProvider>
    </QueryClientProvider>,
  );
  await act(async () => {});
  await act(async () => {});
};

afterEach(() => {
  cleanup();
  canApply = true;
  applied.length = 0;
});

describe('AboutPage', () => {
  test('shows the copyright exactly as written', async () => {
    await renderPage(UserRole.VIEWER);
    expect((await screen.findByTestId('copyright')).textContent).toBe(COPYRIGHT);
    // A viewer sees what the gateway is, not the update controls.
    expect(screen.queryByText('Check for updates')).toBeNull();
  });

  test('a super admin can install an available update', async () => {
    await renderPage(UserRole.SUPER_ADMIN);
    expect(await screen.findByText('Update available')).toBeTruthy();
    fireEvent.click(screen.getByText('Install update'));
    await act(async () => {});
    fireEvent.click(await screen.findByText('Install and restart'));
    await act(async () => {});
    expect(applied).toEqual(['2.2.7']);
  });

  test('where the server cannot install, it shows the command instead', async () => {
    canApply = false;
    await renderPage(UserRole.SUPER_ADMIN);
    expect(await screen.findByText('Panmail is running in a container.')).toBeTruthy();
    expect(screen.queryByText('Install update')).toBeNull();
    expect(screen.getByText('docker build ...')).toBeTruthy();
  });
});
