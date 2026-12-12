import { parseSuppressionList, type ParsedList } from './suppressionImport';

/**
 * Below this a file parses faster than a worker starts, so it is read in place.
 * 256 KiB is roughly 10,000 addresses.
 */
export const WORKER_THRESHOLD_BYTES = 256 * 1024;

type WorkerReply = { ok: true; list: ParsedList } | { ok: false; error: string };

/**
 * Parses an uploaded suppression list, in a web worker when the file is large
 * enough for parsing to be felt (see suppressionImport.worker.ts).
 */
export async function parseSuppressionFile(file: Blob): Promise<ParsedList> {
  if (file.size < WORKER_THRESHOLD_BYTES || typeof Worker === 'undefined') {
    return parseSuppressionList(await file.text());
  }

  const worker = new Worker(new URL('./suppressionImport.worker.ts', import.meta.url), { type: 'module' });
  try {
    return await new Promise<ParsedList>((resolve, reject) => {
      worker.onmessage = (event: MessageEvent<WorkerReply>) => {
        if (event.data.ok) resolve(event.data.list);
        else reject(new Error(event.data.error));
      };
      worker.onerror = (event) => reject(new Error(event.message || 'Could not read the file'));
      worker.postMessage(file);
    });
  } finally {
    worker.terminate();
  }
}
