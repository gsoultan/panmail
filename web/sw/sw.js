/* Panmail console service worker.
 *
 * Source file: web/scripts/pwa.ts prepends BUILD_ID, APP_VERSION and PRECACHE
 * and writes the result to dist/sw.js at build time.
 *
 * What it does, and deliberately nothing more:
 *
 *  - Precaches this build's app shell (hashed /assets/* chunks, index.html,
 *    favicon, manifest) so every load after the first takes nothing from the
 *    network but index.html, and every route change is a cache hit.
 *  - Navigations go to the network first, so a new release is picked up on the
 *    very next load. The cached index.html is only a fallback for when the
 *    gateway cannot be reached at all.
 *  - Never touches API calls, auth, webhooks, tracking or anything that is not
 *    a GET of a file listed in PRECACHE. Console data is always live.
 *
 * Updates: a new release changes BUILD_ID, so sw.js differs byte for byte and
 * the browser installs the new worker on its next update check (the page asks
 * every minute and on focus). It activates at once (skipWaiting + claim), and
 * the page then switches to the new build on its next navigation
 * (src/pwa/serviceWorker.tsx). The previous build's cache is kept, so a tab
 * still running the old build can lazy-load any old chunk it needs until then,
 * even though the upgraded gateway no longer serves it.
 *
 * Kill switch: shipping a sw.js that calls self.registration.unregister()
 * removes this from every browser on its next update check.
 */
/* global BUILD_ID, APP_VERSION, PRECACHE */

const PREFIX = 'panmail-precache-';
const CACHE = PREFIX + BUILD_ID;
const META = 'panmail-meta';
const BUILDS_KEY = '/__panmail-builds';
const INDEX = '/index.html';

/** Builds whose caches survive: this one and the one before it. */
const KEEP_BUILDS = 2;

/**
 * Paths the gateway answers itself (cmd/api/main.go). A navigation to one
 * must always reach the server, never the cached app shell.
 */
const SERVER_PATHS = [
  /^\/(webhooks|inbound|track|unsubscribe)\//,
  /^\/(healthz|readyz)$/,
  /^\/panmail\.v1\./,
  /^\/grpc\./,
  /^\/sw\.js$/,
];

const precached = new Set(PRECACHE);

self.addEventListener('install', (event) => {
  event.waitUntil(
    (async () => {
      const cache = await caches.open(CACHE);
      await Promise.all(
        PRECACHE.map(async (url) => {
          // Hashed chunks never change under the same name, so one the
          // previous build already holds is copied instead of downloaded.
          // A release usually touches a handful of chunks, and only those
          // cross the network.
          if (url.startsWith('/assets/')) {
            const hit = await caches.match(url);
            if (hit) {
              await cache.put(url, hit);
              return;
            }
          }
          const response = await fetch(url, { cache: url.startsWith('/assets/') ? 'default' : 'no-cache' });
          if (!response.ok) throw new Error(`precache ${url}: HTTP ${response.status}`);
          await cache.put(url, response);
        }),
      );
      await self.skipWaiting();
    })(),
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    (async () => {
      if (self.registration.navigationPreload) {
        await self.registration.navigationPreload.enable();
      }

      const meta = await caches.open(META);
      let previous = [];
      try {
        const stored = await meta.match(BUILDS_KEY);
        if (stored) previous = await stored.json();
      } catch {
        previous = [];
      }
      const builds = [...previous.filter((b) => b !== BUILD_ID), BUILD_ID].slice(-KEEP_BUILDS);
      await meta.put(BUILDS_KEY, new Response(JSON.stringify(builds)));

      const keep = new Set(builds.map((b) => PREFIX + b));
      const names = await caches.keys();
      await Promise.all(
        names.filter((name) => name.startsWith(PREFIX) && !keep.has(name)).map((name) => caches.delete(name)),
      );

      await self.clients.claim();
    })(),
  );
});

self.addEventListener('message', (event) => {
  if (event.data?.type !== 'panmail:build' || !event.ports[0]) return;
  event.ports[0].postMessage({ build: BUILD_ID, version: APP_VERSION, files: PRECACHE });
});

self.addEventListener('fetch', (event) => {
  const request = event.request;
  if (request.method !== 'GET') return;

  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return;

  if (request.mode === 'navigate') {
    if (SERVER_PATHS.some((re) => re.test(url.pathname))) return;
    event.respondWith(navigate(event));
    return;
  }

  if (precached.has(url.pathname) || url.pathname.startsWith('/assets/')) {
    event.respondWith(fromCache(request, url.pathname));
  }
});

async function navigate(event) {
  try {
    const preloaded = await event.preloadResponse;
    if (preloaded) return preloaded;
    return await fetch(event.request);
  } catch (error) {
    const shell = (await caches.match(INDEX, { cacheName: CACHE })) ?? (await caches.match(INDEX));
    if (shell) return shell;
    throw error;
  }
}

async function fromCache(request, path) {
  // This build first, then the previous one for a tab still running it.
  const hit = (await caches.match(path, { cacheName: CACHE })) ?? (await caches.match(path));
  if (hit) return hit;
  return fetch(request);
}
