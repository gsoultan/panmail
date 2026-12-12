/**
 * Page side of the service worker (web/sw/sw.js): registers it, keeps asking
 * the gateway whether a new release is out, and moves the console onto the new
 * build as soon as one is.
 *
 * "As soon as" has one exception, which is what keeps an upgrade from breaking
 * the page someone is looking at: a visible tab is not reloaded out from under
 * the user. It switches on the next navigation instead (a full load of the
 * page they clicked, which looks like any other navigation), or right away if
 * the tab is in the background, or when they press Reload on the notice. Until
 * then the old build keeps working: the service worker holds the previous
 * build's chunks, so even a lazy route the old build has not loaded yet comes
 * from cache after the gateway has stopped serving it.
 */
import { Button } from '@mantine/core';
import { notifications } from '@mantine/notifications';
import type { AnyRouter } from '@tanstack/react-router';
import { formatVersion } from '../version';

/** How often a visible tab asks for a new sw.js. A 304 is a few hundred bytes. */
const CHECK_INTERVAL_MS = 60_000;

/** A reload sooner than this after the last one is treated as a loop. */
const RELOAD_GUARD_MS = 10_000;
const RELOAD_KEY = 'panmail:sw-reload';

const NOTICE_ID = 'panmail-update';

interface BuildInfo {
  build: string;
  version: string;
  files: string[];
}

function askBuild(worker: ServiceWorker): Promise<BuildInfo | null> {
  return new Promise((resolve) => {
    const channel = new MessageChannel();
    const timer = setTimeout(() => resolve(null), 3_000);
    channel.port1.onmessage = (event) => {
      clearTimeout(timer);
      resolve(event.data as BuildInfo);
    };
    worker.postMessage({ type: 'panmail:build' }, [channel.port2]);
  });
}

/** The hashed entry chunk this page was loaded with, e.g. /assets/index-Dyul1-eG.js. */
function runningEntry(): string | null {
  const script = document.querySelector<HTMLScriptElement>('script[type="module"][src*="/assets/"]');
  return script ? new URL(script.src).pathname : null;
}

function loadFresh(href?: string) {
  const last = Number(sessionStorage.getItem(RELOAD_KEY) ?? 0);
  if (Date.now() - last < RELOAD_GUARD_MS) return;
  sessionStorage.setItem(RELOAD_KEY, String(Date.now()));
  if (href) window.location.assign(href);
  else window.location.reload();
}

export async function startServiceWorker(router: AnyRouter): Promise<void> {
  if (!('serviceWorker' in navigator)) return;

  let registration: ServiceWorkerRegistration;
  try {
    registration = await navigator.serviceWorker.register('/sw.js', {
      scope: '/',
      // sw.js is served no-cache anyway; this keeps a proxy or the HTTP cache
      // from ever answering an update check with a stale copy.
      updateViaCache: 'none',
    });
  } catch (error) {
    console.warn('service worker registration failed; the console works without it', error);
    return;
  }

  let updatePending = false;

  const switchToNewBuild = (label: string) => {
    if (updatePending) return;
    updatePending = true;

    if (document.visibilityState === 'hidden') {
      loadFresh();
      return;
    }

    // The next in-app navigation becomes a full load of where the user was
    // going, so they land on the new build without an extra reload.
    router.subscribe('onBeforeNavigate', (event) => {
      loadFresh(event.toLocation.href);
    });
    document.addEventListener('visibilitychange', () => {
      if (document.visibilityState === 'hidden') loadFresh();
    });

    notifications.show({
      id: NOTICE_ID,
      title: `${label} is ready`,
      message: (
        <>
          It loads on your next click.{' '}
          <Button size="compact-xs" variant="light" ml={4} onClick={() => loadFresh()}>
            Reload now
          </Button>
        </>
      ),
      autoClose: false,
      withCloseButton: true,
    });
  };

  // A controller taking over means a new worker activated. It is only a new
  // build for this page if the page's own entry chunk is not in it: a tab that
  // loaded after the release already runs the new build and must not reload.
  let controlled = Boolean(navigator.serviceWorker.controller);
  navigator.serviceWorker.addEventListener('controllerchange', async () => {
    const worker = navigator.serviceWorker.controller;
    const firstControl = !controlled;
    controlled = true;
    if (!worker) return;
    const info = await askBuild(worker);
    if (!info) {
      // No answer: only an update to an already controlled page is worth a
      // switch, the first install on a fresh page never is.
      if (!firstControl) switchToNewBuild('An update');
      return;
    }
    const entry = runningEntry();
    if (entry && info.files.includes(entry)) return;
    switchToNewBuild(`Panmail ${formatVersion(info.version)}`);
  });

  let lastCheck = Date.now();
  const check = () => {
    if (document.visibilityState !== 'visible' || !navigator.onLine) return;
    lastCheck = Date.now();
    registration.update().catch(() => {
      // Gateway restarting for the upgrade itself; the next check retries.
    });
  };

  setInterval(check, CHECK_INTERVAL_MS);
  document.addEventListener('visibilitychange', check);
  window.addEventListener('focus', check);
  window.addEventListener('online', check);
  // Navigating is a natural moment to look, as long as it is not every click.
  router.subscribe('onResolved', () => {
    if (Date.now() - lastCheck > CHECK_INTERVAL_MS / 2) check();
  });
}
