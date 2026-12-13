import { MantineProvider, createTheme } from '@mantine/core';
import { Notifications } from '@mantine/notifications';
import { QueryClientProvider } from '@tanstack/react-query';
import {
  RouterProvider,
  createRouter,
  createRoute,
  createRootRoute,
  lazyRouteComponent,
  Outlet,
  redirect,
} from '@tanstack/react-router';
import { AppLayout } from './layouts/AppLayout';
import { useAuthStore } from './store/authStore';
import { setupClient } from './services/client';
import { queryClient } from './services/queryClient';
import '@mantine/core/styles.css';
import '@mantine/notifications/styles.css';
import '@mantine/charts/styles.css';
import '@mantine/dates/styles.css';

// Every page is its own chunk, so the first load carries only the shell and the
// page being opened; the rest load on hover (defaultPreload) or from the
// service worker's precache.
const EmailProvidersPage = lazyRouteComponent(() => import('./pages/EmailProvidersPage'), 'EmailProvidersPage');
const SignInPage = lazyRouteComponent(() => import('./pages/SignInPage'), 'SignInPage');
const SetupPage = lazyRouteComponent(() => import('./pages/SetupPage'), 'SetupPage');
const LogsPage = lazyRouteComponent(() => import('./pages/LogsPage'), 'LogsPage');
const ProfilePage = lazyRouteComponent(() => import('./pages/ProfilePage'), 'ProfilePage');
const TemplatesPage = lazyRouteComponent(() => import('./pages/TemplatesPage'), 'TemplatesPage');
const TemplateEditorPage = lazyRouteComponent(() => import('./pages/TemplateEditorPage'), 'TemplateEditorPage');
const DashboardPage = lazyRouteComponent(() => import('./pages/DashboardPage'), 'DashboardPage');
const AnalyticsPage = lazyRouteComponent(() => import('./pages/AnalyticsPage'), 'AnalyticsPage');
const SuppressionsPage = lazyRouteComponent(() => import('./pages/SuppressionsPage'), 'SuppressionsPage');
const WebhooksPage = lazyRouteComponent(() => import('./pages/WebhooksPage'), 'WebhooksPage');
const InboundEmailsPage = lazyRouteComponent(() => import('./pages/InboundEmailsPage'), 'InboundEmailsPage');
const ApiKeysPage = lazyRouteComponent(() => import('./pages/ApiKeysPage'), 'ApiKeysPage');
const UsersPage = lazyRouteComponent(() => import('./pages/UsersPage'), 'UsersPage');
const TenantsPage = lazyRouteComponent(() => import('./pages/TenantsPage'), 'TenantsPage');
const ArchivesPage = lazyRouteComponent(() => import('./pages/ArchivesPage'), 'ArchivesPage');
const SettingsPage = lazyRouteComponent(() => import('./pages/SettingsPage'), 'SettingsPage');
const TestDeliveryPage = lazyRouteComponent(() => import('./pages/TestDeliveryPage'), 'TestDeliveryPage');
const FiltersPage = lazyRouteComponent(() => import('./pages/FiltersPage'), 'FiltersPage');
const PushPage = lazyRouteComponent(() => import('./pages/PushPage'), 'PushPage');
const WhatsAppPage = lazyRouteComponent(() => import('./pages/WhatsAppPage'), 'WhatsAppPage');
const TelegramPage = lazyRouteComponent(() => import('./pages/TelegramPage'), 'TelegramPage');
const AboutPage = lazyRouteComponent(() => import('./pages/AboutPage'), 'AboutPage');

let setupKnownDone = false;

const rootRoute = createRootRoute({
  component: () => (
    <>
      <Outlet />
      <Notifications />
    </>
  ),
  beforeLoad: async ({ location, preload }) => {
    // A hover preload is not a navigation; the real one runs this check.
    if (preload) return;
    // Setup is one-way: once the gateway has said it is done, asking again on
    // every click only adds a round trip in front of each page.
    if (setupKnownDone) {
      if (location.pathname === '/setup') throw redirect({ to: '/' });
      return;
    }
    try {
      const { isSetup } = await setupClient.getSetupStatus({});
      setupKnownDone = isSetup;
      if (!isSetup && location.pathname !== '/setup') {
        throw redirect({ to: '/setup' });
      }
      if (isSetup && location.pathname === '/setup') {
        throw redirect({ to: '/' });
      }
    } catch (e) {
      if (e instanceof Error && e.message.includes('redirect')) throw e;
      // If error checking setup, we might be offline or server down.
    }
  },
});

const appLayoutRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: 'app',
  component: AppLayout,
  beforeLoad: () => {
    const { isAuthenticated } = useAuthStore.getState();
    if (!isAuthenticated) {
      throw redirect({ to: '/signin' });
    }
  },
});

// Panmail delivers over more than one channel, so each channel's console lives
// under /channels. The paths it had before still work: bookmarks, sign-in and
// setup all land on '/', which keeps opening the email providers as it always
// has.
const indexRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/',
  beforeLoad: () => {
    throw redirect({ to: '/channels/email', replace: true });
  },
});

const emailChannelRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/channels/email',
  component: EmailProvidersPage,
});

const logsRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/logs',
  component: LogsPage,
});

const templatesRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/templates',
  component: TemplatesPage,
});

const templateNewRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/templates/new',
  component: TemplateEditorPage,
});

const templateEditRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/templates/$id/edit',
  component: TemplateEditorPage,
});

const dashboardRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/dashboard',
  component: DashboardPage,
});

const analyticsRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/analytics',
  component: AnalyticsPage,
});

const suppressionsRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/suppressions',
  component: SuppressionsPage,
});

const inboundRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/inbound',
  component: InboundEmailsPage,
});

const pushRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/channels/push',
  component: PushPage,
});

const whatsappRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/channels/whatsapp',
  component: WhatsAppPage,
});

const telegramRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/channels/telegram',
  component: TelegramPage,
});

const legacyPushRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/push',
  beforeLoad: () => {
    throw redirect({ to: '/channels/push', replace: true });
  },
});

const webhooksRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/webhooks',
  component: WebhooksPage,
});

const profileRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/profile',
  component: ProfilePage,
});

const apiKeysRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/api-keys',
  component: ApiKeysPage,
});

const usersRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/users',
  component: UsersPage,
});

const tenantsRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/tenants',
  component: TenantsPage,
});

const settingsRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/settings',
  component: SettingsPage,
});

const aboutRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/about',
  component: AboutPage,
});

const signInRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/signin',
  component: SignInPage,
});

const setupRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/setup',
  component: SetupPage,
});

const archivesRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/archives',
  component: ArchivesPage,
});

const filtersRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/filters',
  component: FiltersPage,
});

const testDeliveryRoute = createRoute({
  getParentRoute: () => appLayoutRoute,
  path: '/test-delivery',
  component: TestDeliveryPage,
});

const routeTree = rootRoute.addChildren([
  appLayoutRoute.addChildren([
    indexRoute, 
    emailChannelRoute,
    dashboardRoute, 
    templatesRoute, 
    templateNewRoute,
    templateEditRoute,
    logsRoute, 
    analyticsRoute, 
    archivesRoute,
    testDeliveryRoute,
    filtersRoute,
    suppressionsRoute, 
    inboundRoute, 
    apiKeysRoute, 
    usersRoute, 
    tenantsRoute, 
    webhooksRoute, 
    pushRoute,
    legacyPushRoute,
    whatsappRoute,
    telegramRoute,
    settingsRoute,
    profileRoute,
    aboutRoute
  ]),
  signInRoute,
  setupRoute,
]);

const router = createRouter({
  routeTree,
  // Hovering or focusing a link fetches that page's chunk and data, so the
  // click itself rarely waits on the network.
  defaultPreload: 'intent',
});

if (import.meta.env.PROD) {
  // After first paint: nothing about the service worker should compete with
  // the page that is loading.
  window.addEventListener('load', () => {
    void import('./pwa/serviceWorker').then(({ startServiceWorker }) => startServiceWorker(router));
  });
}

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router;
  }
}

const theme = createTheme({
  primaryColor: 'brand',
  primaryShade: { light: 6, dark: 6 },
  fontFamily: 'Inter, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif',
  headings: {
    fontFamily: 'Inter, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif',
    fontWeight: '800',
  },
  defaultRadius: 'md',
  white: '#ffffff',
  black: '#111111',
  colors: {
    // Custom blue shades inspired by monday.com
    brand: [
      '#e5f4ff',
      '#d1e9ff',
      '#a3d2ff',
      '#75bbff',
      '#47a4ff',
      '#198dff',
      '#0073ea', // Primary blue
      '#005bb8',
      '#004385',
      '#002b52',
    ],
    // High-contrast dark theme palette (blue-based dark)
    dark: [
      '#ffffff', // 0: primary text
      '#c5c7d0', // 1: secondary text
      '#9ca3af', // 2: placeholder/dimmed
      '#4d4f66', // 3: borders
      '#34354a', // 4: lighter surface
      '#2b2c3d', // 5: surface
      '#1d1f27', // 6: card background
      '#11121d', // 7: main background
      '#0c0d14', // 8: deep background
      '#050505', // 9: deepest
    ],
  },
  components: {
    Title: {
      styles: {
        root: {
          color: 'light-dark(var(--mantine-color-black), var(--mantine-color-white))',
        },
      },
    },
    Text: {
      styles: {
        root: {
          color: 'light-dark(var(--mantine-color-gray-7), var(--mantine-color-dark-1))',
        },
      },
    },
    Button: {
      defaultProps: {
        fw: 600,
      },
    },
    TextInput: {
      styles: {
        label: { fontWeight: 600, marginBottom: 4 },
      },
    },
    PasswordInput: {
      styles: {
        label: { fontWeight: 600, marginBottom: 4 },
      },
    },
    Paper: {
      defaultProps: {
        withBorder: true,
        radius: 'md',
      },
      styles: {
        root: {
          backgroundColor: 'light-dark(var(--mantine-color-white), var(--mantine-color-dark-6))',
        },
      },
    },
    AppShell: {
      styles: {
        main: {
          backgroundColor: 'light-dark(#f8f9fa, var(--mantine-color-dark-7))',
        },
        header: {
          backgroundColor: 'light-dark(var(--mantine-color-white), var(--mantine-color-dark-7))',
          borderBottom: '1px solid var(--panmail-soft-border)',
        },
        navbar: {
          backgroundColor: 'light-dark(var(--mantine-color-white), var(--mantine-color-dark-7))',
          borderRight: '1px solid var(--panmail-soft-border)',
        },
      },
    },
    Modal: {
      styles: {
        content: {
          backgroundColor: 'light-dark(var(--mantine-color-white), var(--mantine-color-dark-6))',
        },
        header: {
          backgroundColor: 'light-dark(var(--mantine-color-white), var(--mantine-color-dark-6))',
          borderBottom: '1px solid var(--panmail-soft-border)',
        },
      },
    },
  },
});

function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <MantineProvider theme={theme} defaultColorScheme="light">
        <RouterProvider router={router} />
      </MantineProvider>
    </QueryClientProvider>
  );
}

export default App;
