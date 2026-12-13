import React from 'react';
import {
  AppShell,
  Burger,
  Group,
  Title,
  UnstyledButton,
  Stack,
  Text,
  Menu,
  Avatar,
  rem,
  ThemeIcon,
  ActionIcon,
  useMantineColorScheme,
  useComputedColorScheme,
  Box,
  Tooltip,
  ScrollArea
} from '@mantine/core';
import { useDisclosure } from '@mantine/hooks';
import {
  IconMail,
  IconLogout,
  IconUser,
  IconSettings,
  IconSun,
  IconMoon,
  IconChevronRight,
  IconKey,
  IconBuildingCommunity,
  IconUsers,
  IconInfoCircle
} from '@tabler/icons-react';
import { Outlet, useNavigate, Link, useLocation } from '@tanstack/react-router';
import { useAuthStore } from '../store/authStore';
import { formatVersion, versionLabel } from '../version';
import { systemService } from '../services/system';
import { Select } from '@mantine/core';
import { useQuery } from '@tanstack/react-query';
import { tenantService } from '../services/tenant';
import { userService } from '../services/user';
import { UserRole } from '../api/panmail/v1/auth_pb';
import { accessFor } from '../lib/access';
import classes from './AppLayout.module.css';
import { NAV_SECTIONS, isActivePath } from './navigation';

interface NavItemProps {
  icon: React.FC<any>;
  label: string;
  to: string;
  active?: boolean;
}

export const AppLayout: React.FC = () => {
  const [opened, { toggle }] = useDisclosure();
  const [collapsed, { toggle: toggleCollapsed }] = useDisclosure(false);
  const navigate = useNavigate();
  const location = useLocation();
  // The main pane is the scroll container (see AppShell.Main below), so a new
  // page has to start at its top: the window reset browsers do on navigation
  // never reaches it.
  const mainRef = React.useRef<HTMLElement>(null);
  React.useEffect(() => {
    if (mainRef.current) mainRef.current.scrollTop = 0;
  }, [location.pathname]);
  const { user, clearAuth, selectedTenantID, setSelectedTenantID } = useAuthStore();
  const { setColorScheme } = useMantineColorScheme();
  const computedColorScheme = useComputedColorScheme('light', { getInitialValueInEffect: true });

  const isSuperAdmin = user?.role === UserRole.SUPER_ADMIN;
  const access = accessFor(user?.role);

  // A super admin may act in any tenant, so they choose from all of them.
  const { data: tenantsData } = useQuery({
    queryKey: ['tenants'],
    queryFn: () => tenantService.listTenants(),
    enabled: isSuperAdmin,
  });

  // Everybody else chooses from the tenants they have been assigned to. Most
  // users have exactly one, and the switcher stays hidden for them.
  const { data: membershipsData } = useQuery({
    queryKey: ['user-tenants', 'me'],
    queryFn: () => userService.listUserTenants(),
    enabled: !!user && !isSuperAdmin,
  });

  // The sidebar mentions a newer release to whoever can install it. Read from
  // the gateway's last periodic check, so this costs GitHub nothing.
  const { data: updateInfo } = useQuery({
    queryKey: ['update'],
    queryFn: () => systemService.checkForUpdate(false),
    enabled: access.configureDeployment,
    staleTime: 30 * 60 * 1000,
  });
  const updateAvailable = updateInfo?.updateAvailable ? updateInfo.latestVersion : '';

  const tenantOptions = isSuperAdmin
    ? (tenantsData?.tenants ?? []).map(t => ({ value: t.id, label: t.name }))
    : (membershipsData?.tenants ?? []).map(m => ({ value: m.tenantId, label: m.tenantName }));

  // One tenant is not a choice. Showing a switcher with a single entry invites
  // a click that does nothing.
  const canSwitchTenant = isSuperAdmin ? tenantOptions.length > 0 : tenantOptions.length > 1;

  const handleSignOut = () => {
    clearAuth();
    navigate({ to: '/signin' });
  };

  const toggleColorScheme = () => {
    setColorScheme(computedColorScheme === 'dark' ? 'light' : 'dark');
  };

  const userInitials = user?.name ? user.name.split(' ').map(n => n[0]).join('').toUpperCase() : 'AD';

  const SectionLabel = ({ children, first }: { children: React.ReactNode; first?: boolean }) =>
    collapsed ? null : (
      <Text size="xs" fw={700} c="light-dark(var(--mantine-color-gray-8), var(--mantine-color-dark-2))" tt="uppercase" px="md" mb={4} mt={first ? undefined : 'md'}>
        {children}
      </Text>
    );

  const NavItem = ({ icon: Icon, label, to, active }: NavItemProps) => {
    const content = (
      <UnstyledButton
        component={Link}
        to={to}
        className={`${classes.navItem} ${active ? classes.navItemActive : classes.navItemInactive}`}
        style={{
          padding: collapsed ? rem(12) : `${rem(10)} ${rem(16)}`,
        }}
      >
        <Group justify={collapsed ? "center" : "space-between"} gap={collapsed ? 0 : "sm"}>
          <Group gap="sm">
            <Icon size={20} stroke={1.5} />
            {!collapsed && (
              <Text size="sm" fw={active ? 700 : 500} c="inherit">
                {label}
              </Text>
            )}
          </Group>
          {!collapsed && active && <IconChevronRight size={14} stroke={2} />}
        </Group>
      </UnstyledButton>
    );

    if (collapsed) {
      return (
        <Tooltip label={label} position="right" withArrow offset={10}>
          {content}
        </Tooltip>
      );
    }

    return content;
  };

  return (
    <AppShell
      header={{ height: 64 }}
      navbar={{
        width: collapsed ? 80 : 280,
        breakpoint: 'sm',
        collapsed: { mobile: !opened }
      }}
      padding="xl"
    >
      <AppShell.Header>
        <Group h="100%" px="xl" justify="space-between">
          <Group gap="lg">
            <Burger opened={opened} onClick={toggle} hiddenFrom="sm" size="sm" />
            <Burger opened={!collapsed} onClick={toggleCollapsed} visibleFrom="sm" size="sm" />
            <Group gap="xs">
              <ThemeIcon size={38} radius="md" variant="gradient" gradient={{ from: 'brand.6', to: 'brand.4' }}>
                <IconMail size={24} />
              </ThemeIcon>
              {!collapsed && (
                <Title order={2} style={{ letterSpacing: rem(-1), fontWeight: 900, fontSize: rem(22) }}>
                  Panmail
                </Title>
              )}
            </Group>
          </Group>

          <Group gap="md">
            {canSwitchTenant && (
              <Select
                placeholder="Switch Tenant"
                data={tenantOptions}
                value={selectedTenantID}
                onChange={setSelectedTenantID}
                size="sm"
                radius="md"
                leftSection={<IconBuildingCommunity size={16} />}
                style={{ width: 220 }}
              />
            )}

            <Tooltip label={computedColorScheme === 'dark' ? 'Light mode' : 'Dark mode'}>
              <ActionIcon
                onClick={toggleColorScheme}
                variant="default"
                size="lg"
                aria-label="Toggle color scheme"
                radius="md"
              >
                {computedColorScheme === 'dark' ? (
                  <IconSun size={20} stroke={1.5} />
                ) : (
                  <IconMoon size={20} stroke={1.5} />
                )}
              </ActionIcon>
            </Tooltip>

            <Menu shadow="lg" width={220} radius="md" transitionProps={{ transition: 'pop-top-right' }}>
              <Menu.Target>
                <UnstyledButton className={classes.profileButton}>
                  <Group gap="sm" px={rem(4)} py={rem(4)}>
                    <Avatar color="brand" radius="md" size="md" fw={700}>{userInitials}</Avatar>
                    <Box visibleFrom="xs">
                      <Text size="sm" fw={700} style={{ lineHeight: 1 }} c="light-dark(var(--mantine-color-black), var(--mantine-color-white))">{user?.name || 'Admin'}</Text>
                      <Text c="light-dark(var(--mantine-color-gray-8), var(--mantine-color-dark-1))" size="xs" fw={500} mt={4}>{user?.email || 'admin@panmail.dev'}</Text>
                    </Box>
                  </Group>
                </UnstyledButton>
              </Menu.Target>

              <Menu.Dropdown>
                <Menu.Label>User Account</Menu.Label>
                <Menu.Item
                  leftSection={<IconUser style={{ width: rem(16), height: rem(16) }} stroke={1.5} />}
                  onClick={() => navigate({ to: '/profile' })}
                >
                  My Profile
                </Menu.Item>
                <Menu.Item
                  leftSection={<IconSettings style={{ width: rem(16), height: rem(16) }} stroke={1.5} />}
                  onClick={() => navigate({ to: '/settings' })}
                >
                  Settings
                </Menu.Item>

                <Menu.Divider />

                <Menu.Label>Danger Zone</Menu.Label>
                <Menu.Item
                  color="red"
                  leftSection={<IconLogout style={{ width: rem(16), height: rem(16) }} stroke={1.5} />}
                  onClick={handleSignOut}
                >
                  Sign Out
                </Menu.Item>
              </Menu.Dropdown>
            </Menu>
          </Group>
        </Group>
      </AppShell.Header>

      <AppShell.Navbar p={0}>
        <AppShell.Section grow style={{ overflow: 'hidden' }}>
          <ScrollArea h="100%" offsetScrollbars scrollbarSize={4}>
            <Stack gap="xs" p="md">
              {NAV_SECTIONS.map((section, i) => (
                <React.Fragment key={section.title}>
                  <SectionLabel first={i === 0}>{section.title}</SectionLabel>
                  {section.links.map(link => (
                    <NavItem
                      key={link.to}
                      icon={link.icon}
                      label={link.label}
                      to={link.to}
                      active={isActivePath(location.pathname, link.to)}
                    />
                  ))}
                </React.Fragment>
              ))}

              {access.administerTenant && (
                <>
                  <SectionLabel>Administration</SectionLabel>
                  <NavItem
                    icon={IconKey}
                    label="API Keys"
                    to="/api-keys"
                    active={isActivePath(location.pathname, '/api-keys')}
                  />
                  <NavItem
                    icon={IconUsers}
                    label="Users"
                    to="/users"
                    active={isActivePath(location.pathname, '/users')}
                  />
                  {/* Deployment-wide, so super admin only: see lib/access. */}
                  {access.configureDeployment && (
                    <NavItem
                      icon={IconSettings}
                      label="Settings"
                      to="/settings"
                      active={isActivePath(location.pathname, '/settings')}
                    />
                  )}
                </>
              )}

              {access.manageTenants && (
                <NavItem
                  icon={IconBuildingCommunity}
                  label="Tenants"
                  to="/tenants"
                  active={isActivePath(location.pathname, '/tenants')}
                />
              )}

              <SectionLabel>Help</SectionLabel>
              <NavItem
                icon={IconInfoCircle}
                label="About"
                to="/about"
                active={isActivePath(location.pathname, '/about')}
              />
            </Stack>
          </ScrollArea>
        </AppShell.Section>

        <AppShell.Section p="md">
          <Box style={{ borderTop: '1px solid var(--panmail-soft-border)', paddingTop: rem(12) }}>
            <Text
              component={Link}
              to="/about"
              size="xs"
              c="light-dark(var(--mantine-color-gray-8), var(--mantine-color-dark-2))"
              ta="center"
              fw={600}
              display="block"
              style={{ textDecoration: 'none' }}
            >
              Panmail Gateway {versionLabel}
            </Text>
            {updateAvailable && (
              <Text component={Link} to="/about" size="xs" c="brand" ta="center" fw={700} display="block" mt={4} style={{ textDecoration: 'none' }}>
                Update available: {formatVersion(updateAvailable)}
              </Text>
            )}
          </Box>
        </AppShell.Section>
      </AppShell.Navbar>

      {/*
        The content scrolls inside the main pane, not the window. With the
        window scrolling, a long page grew past the fixed sidebar and left an
        empty strip under it; now the shell is exactly the viewport and only
        this pane moves. It starts below the header, so its scrollbar is whole
        and always drawn (.mainScroll), rather than an overlay that hides.
      */}
      <AppShell.Main
        ref={mainRef}
        className={classes.mainScroll}
        // Inline, because Mantine's own Main rules outrank a class: the pad for
        // the header becomes a margin, and the pane is the viewport minus it.
        style={{
          marginTop: 'var(--app-shell-header-offset, 0rem)',
          paddingTop: 'var(--app-shell-padding)',
          height: 'calc(100dvh - var(--app-shell-header-offset, 0rem))',
          minHeight: 0,
        }}
      >
        <Box style={{ maxWidth: rem(1200), margin: '0 auto' }}>
          {/*
            Keyed by tenant so switching remounts the page rather than reusing
            it. A page's own state describes the tenant it was loaded for — a
            page token is a cursor into that tenant's rows, a selected row is
            one of its records — and none of it means anything in the next one.
            The cached answers are dropped alongside it, in watchIdentity.
          */}
          <Outlet key={selectedTenantID ?? 'home'} />
        </Box>
      </AppShell.Main>
    </AppShell>
  );
};
