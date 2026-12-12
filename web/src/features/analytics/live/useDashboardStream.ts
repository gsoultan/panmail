import { useEffect, useRef, useState } from 'react';
import { Code, ConnectError } from '@connectrpc/connect';
import { eventClient } from '../../../services/client';
import type { DashboardUpdate } from '../../../api/panmail/v1/event_service_pb';
import { mergeSamples, toHostSample, type HostSample } from './series';

// What the client keeps: the server's ring sizes, so memory stays flat no
// matter how long the dashboard is left open.
const LIVE_CAP = 120;
const LIVE_WINDOW_MS = 10 * 60_000;
const HISTORY_CAP = 288;
const HISTORY_WINDOW_MS = 24 * 3_600_000;

const MIN_BACKOFF_MS = 1_000;
const MAX_BACKOFF_MS = 30_000;

export interface HostStatus {
  sentPerSecond: number;
  pushPerSecond: number;
  cpuUsage: number;
  systemLoad15: number;
  memoryUsage: number;
  goroutines: number;
  openFiles: number;
  cpuCores: number;
  diskUsage: number;
  totalMemory: number;
  uptimeSeconds: number;
}

export interface DashboardStreamState {
  /** Moves whenever the tenant's counts do; null until the first message. */
  activityVersion: bigint | null;
  host: HostStatus | null;
  live: HostSample[];
  history: HostSample[];
  /** False while reconnecting after an error. */
  connected: boolean;
}

const initial: DashboardStreamState = {
  activityVersion: null,
  host: null,
  live: [],
  history: [],
  connected: false,
};

/** Applies one message; returns `prev` itself when nothing a viewer sees changed. */
function apply(prev: DashboardStreamState, msg: DashboardUpdate): DashboardStreamState {
  let next = prev;
  if (prev.activityVersion !== msg.activityVersion || !prev.connected) {
    next = { ...next, activityVersion: msg.activityVersion, connected: true };
  }
  const p = msg.performance;
  if (!p) return next;

  const cores = p.cpuCores;
  const cur = p.current;
  const host: HostStatus = {
    sentPerSecond: cur?.sentPerSecond ?? 0,
    pushPerSecond: cur?.pushPerSecond ?? 0,
    cpuUsage: cur?.cpuUsage ?? 0,
    systemLoad15: cur?.systemLoad15 ?? 0,
    memoryUsage: Number(cur?.memoryUsage ?? 0n),
    goroutines: p.goroutines,
    openFiles: p.openFiles,
    cpuCores: cores,
    diskUsage: Number(p.diskUsage),
    totalMemory: Number(p.totalMemory),
    uptimeSeconds: Number(p.uptimeSeconds),
  };
  const live = mergeSamples(next.live, p.live.map((s) => toHostSample(s, cores)), LIVE_CAP, LIVE_WINDOW_MS);
  const history = mergeSamples(next.history, p.history.map((s) => toHostSample(s, cores)), HISTORY_CAP, HISTORY_WINDOW_MS);
  return { ...next, host, live, history };
}

function isCancel(err: unknown): boolean {
  if (err instanceof ConnectError) return err.code === Code.Canceled;
  return err instanceof Error && err.name === 'AbortError';
}

/**
 * Holds one server stream open while the dashboard is on screen and the tab
 * is visible, and reconnects when the server ends it (every minute or so, by
 * design) or when it fails, backing off up to 30s. A hidden tab holds no
 * connection at all. Reconnecting tells the server which samples are held,
 * so nothing is sent twice.
 */
export function useDashboardStream(opts: { enabled: boolean; includePerformance: boolean; scope: string }): DashboardStreamState {
  const { enabled, includePerformance, scope } = opts;
  const [state, setState] = useState<DashboardStreamState>(initial);
  // The newest sample times held, read when reconnecting.
  const held = useRef({ live: 0n, history: 0n });

  useEffect(() => {
    // A different tenant or role is a different stream: start clean.
    setState(initial);
    held.current = { live: 0n, history: 0n };
    if (!enabled) return;

    let stopped = false;
    let controller: AbortController | null = null;
    let wake: (() => void) | null = null;
    const sleep = (ms: number) =>
      new Promise<void>((resolve) => {
        const timer = setTimeout(() => { wake = null; resolve(); }, ms);
        wake = () => { clearTimeout(timer); wake = null; resolve(); };
      });

    const onVisibility = () => {
      if (document.hidden) controller?.abort();
      else wake?.();
    };
    document.addEventListener('visibilitychange', onVisibility);

    const run = async () => {
      let backoff = MIN_BACKOFF_MS;
      while (!stopped) {
        if (document.hidden) {
          await sleep(60 * 60_000); // until visible again
          continue;
        }
        controller = new AbortController();
        const openedAt = Date.now();
        try {
          const stream = eventClient.streamDashboard(
            {
              includePerformance,
              liveAfterUnixMs: held.current.live,
              historyAfterUnixMs: held.current.history,
            },
            { signal: controller.signal },
          );
          for await (const msg of stream) {
            backoff = MIN_BACKOFF_MS;
            const p = msg.performance;
            if (p?.live.length) held.current.live = p.live[p.live.length - 1].unixMs;
            if (p?.history.length) held.current.history = p.history[p.history.length - 1].unixMs;
            setState((prev) => apply(prev, msg));
          }
          // The server ended the stream on schedule: reconnect at once. One
          // that ends almost as soon as it opens is a fault, not a schedule,
          // and is retried with backoff instead of in a tight loop.
          if (Date.now() - openedAt < 5_000) {
            await sleep(backoff);
            backoff = Math.min(backoff * 2, MAX_BACKOFF_MS);
          }
        } catch (err) {
          if (stopped) return;
          if (isCancel(err) && document.hidden) continue;
          setState((prev) => (prev.connected ? { ...prev, connected: false } : prev));
          if (err instanceof ConnectError && (err.code === Code.PermissionDenied || err.code === Code.Unauthenticated)) {
            return; // retrying cannot help
          }
          await sleep(backoff + Math.random() * 250);
          backoff = Math.min(backoff * 2, MAX_BACKOFF_MS);
        }
      }
    };
    void run();

    return () => {
      stopped = true;
      document.removeEventListener('visibilitychange', onVisibility);
      controller?.abort();
      (wake as (() => void) | null)?.();
    };
  }, [enabled, includePerformance, scope]);

  return state;
}
