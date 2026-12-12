/**
 * Registers a DOM for `bun test`.
 *
 * The sanitiser needs one because DOMPurify parses markup with a real DOM
 * rather than with regexes, which is exactly why it can be trusted. The
 * component tests need one because they render Mantine.
 *
 * jsdom rather than happy-dom, deliberately. happy-dom's DOMParser is fine, but
 * something in its tree-walking makes DOMPurify drop `<table>` elements and
 * anchors carrying a relative href — neither of which happens in a browser or
 * under jsdom. Testing a security control against an environment that
 * misreports its behaviour is worse than not testing it, and jsdom is what
 * DOMPurify itself is tested against.
 */
import { afterEach } from 'bun:test';
import * as undici from 'undici';

/**
 * jsdom 31 appends undici's `interceptors.decompress` to every window's
 * resource dispatcher. Under `bun test`, `require('undici')` resolves to Bun's
 * built-in undici shim, which ships `redirect`, `retry` and `dump` but not
 * `decompress`, so constructing a JSDOM throws before any test runs. Nothing
 * here loads a subresource over the network, so a pass-through interceptor is
 * enough. Only filled in when missing: once Bun adds the real one, it is used.
 *
 * jsdom is required after the patch rather than imported, because a static
 * import would be hoisted above it.
 */
const interceptors = undici.interceptors as unknown as Record<string, unknown>;
if (typeof interceptors.decompress !== 'function') {
  interceptors.decompress = () => (dispatch: unknown) => dispatch;
}
const { JSDOM } = require('jsdom') as typeof import('jsdom');

// pretendToBeVisual supplies requestAnimationFrame and its cancel, which
// Mantine's Transition schedules against and clears on unmount.
const dom = new JSDOM('<!DOCTYPE html><html><body></body></html>', {
  url: 'http://localhost',
  pretendToBeVisual: true,
});
const jsdomWindow = dom.window as unknown as Record<string, unknown>;

// Copy the window's globals across without clobbering anything Bun already
// provides — the test runner's own globals must keep working.
for (const key of Object.getOwnPropertyNames(jsdomWindow)) {
  if (key in globalThis) continue;
  try {
    (globalThis as Record<string, unknown>)[key] = jsdomWindow[key];
  } catch {
    // Some window properties are getter-only; skipping them is harmless.
  }
}

// These two are what DOMPurify actually looks for, so they are set explicitly
// rather than left to the loop above.
(globalThis as Record<string, unknown>).window = jsdomWindow;
(globalThis as Record<string, unknown>).document = jsdomWindow.document;

/**
 * jsdom implements neither of these, and Mantine uses both.
 *
 * A component test that renders a Select or a Tabs hits FloatingIndicator,
 * which constructs a ResizeObserver in an effect and throws without one. The
 * stubs only need to exist — nothing under test asserts on layout, and a fake
 * that reported plausible sizes would be more misleading than one that reports
 * none. matchMedia is the same story for Mantine's responsive props.
 */
const g = globalThis as Record<string, unknown>;

if (!g.ResizeObserver) {
  g.ResizeObserver = class {
    #callback: (entries: unknown[], observer: unknown) => void;

    constructor(callback: (entries: unknown[], observer: unknown) => void) {
      this.#callback = callback;
    }

    // A real ResizeObserver delivers one observation as soon as it starts
    // watching, and floating-ui's autoUpdate waits for it before it will mount
    // a positioned element. A stub that only records the call leaves every
    // popover and tooltip permanently unmounted — which reads in a test as the
    // component never opening, rather than as a missing browser API.
    observe(target: unknown) {
      const entry = {
        target,
        contentRect: { x: 0, y: 0, width: 0, height: 0, top: 0, right: 0, bottom: 0, left: 0 },
        borderBoxSize: [{ inlineSize: 0, blockSize: 0 }],
        contentBoxSize: [{ inlineSize: 0, blockSize: 0 }],
        devicePixelContentBoxSize: [{ inlineSize: 0, blockSize: 0 }],
      };
      queueMicrotask(() => this.#callback([entry], this));
    }

    unobserve() {}
    disconnect() {}
  };
}

if (!g.matchMedia) {
  g.matchMedia = (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addListener: () => {},
    removeListener: () => {},
    addEventListener: () => {},
    removeEventListener: () => {},
    dispatchEvent: () => false,
  });
}

/**
 * jsdom does not implement scrollIntoView. Mantine's Combobox calls it on the
 * active option each time the list is navigated, so a test that opens a Select
 * logs a TypeError from inside Mantine without this.
 */
if (!(g.Element as { prototype?: Record<string, unknown> })?.prototype?.scrollIntoView) {
  (g.Element as { prototype: Record<string, unknown> }).prototype.scrollIntoView = () => {};
}

/**
 * jsdom has no FontFaceSet, and Mantine's floating components subscribe to it
 * so a popover can reposition once a webfont changes the text metrics. Without
 * the stub the subscription throws during render.
 */
const doc = jsdomWindow.document as Record<string, unknown>;
if (!doc.fonts) {
  doc.fonts = {
    ready: Promise.resolve(),
    status: 'loaded',
    check: () => true,
    load: () => Promise.resolve([]),
    addEventListener: () => {},
    removeEventListener: () => {},
    dispatchEvent: () => false,
  };
}

// react-dom checks this to decide whether to warn about updates outside act().
g.IS_REACT_ACT_ENVIRONMENT = true;

/**
 * Unmounts rendered components between tests.
 *
 * Testing Library registers this automatically under Jest and Vitest but not
 * under `bun test`, and the whole run shares one jsdom document. Anything
 * rendered into a portal — every Mantine popover, tooltip and modal — therefore
 * stays in `document.body` after its test finishes, and the next file's
 * assertions about what is on screen see the previous file's leftovers. The
 * symptom is a suite that passes file by file and fails when run together,
 * which is the worst way for this to show up.
 *
 * Required here at the end of the module rather than imported at the top,
 * because Testing Library needs the DOM globals above to exist when it loads —
 * but it must still load at preload time, not inside the hook. Loading it
 * inside meant the first test file to run without another having already
 * imported it saw Testing Library register its own hooks mid-test, which bun
 * rejects outright. That failed only when a pure test file ran on its own,
 * so the full suite hid it.
 */
const { cleanup } = require('@testing-library/react') as { cleanup: () => void };
afterEach(cleanup);
