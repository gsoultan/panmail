/**
 * Reads and splits a suppression list off the main thread.
 *
 * A list exported from another provider can run to hundreds of thousands of
 * lines. Reading it and walking every character on the main thread froze the
 * console for as long as that took; here the page keeps scrolling and the
 * spinner keeps spinning. The parsing itself is the same function the page
 * used before, so the two cannot disagree.
 */
import { parseSuppressionList } from './suppressionImport';

interface WorkerScope {
  onmessage: ((event: MessageEvent<Blob>) => void) | null;
  postMessage(message: unknown): void;
}

const scope = self as unknown as WorkerScope;

scope.onmessage = async (event) => {
  try {
    scope.postMessage({ ok: true, list: parseSuppressionList(await event.data.text()) });
  } catch (error) {
    scope.postMessage({ ok: false, error: error instanceof Error ? error.message : String(error) });
  }
};
