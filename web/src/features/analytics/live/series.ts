// Pure helpers behind the live dashboard. Kept free of React so they can be
// tested on their own and so the page does no more work per update than
// these do.

/** One reading of the host, in the units the charts draw. */
export interface HostSample {
  /** Unix milliseconds. */
  t: number;
  /** Percent of every core together. */
  cpu: number;
  /** Fifteen-minute load average as a percent of the cores, as the card shows it. */
  load: number;
  /** Go heap in use, in MiB. */
  heapMiB: number;
  /** Emails handed to a provider per second. */
  email: number;
  /** Push sends per second. */
  push: number;
}

export interface RawSample {
  unixMs: bigint;
  cpuUsage: number;
  systemLoad15: number;
  memoryUsage: bigint;
  sentPerSecond?: number;
  pushPerSecond?: number;
}

const MiB = 1024 * 1024;

export function toHostSample(s: RawSample, cores: number): HostSample {
  return {
    t: Number(s.unixMs),
    cpu: round(s.cpuUsage, 2),
    load: cores > 0 ? round((s.systemLoad15 / cores) * 100, 1) : 0,
    heapMiB: round(Number(s.memoryUsage) / MiB, 1),
    email: round(s.sentPerSecond ?? 0, 2),
    push: round(s.pushPerSecond ?? 0, 2),
  };
}

function round(v: number, digits: number): number {
  const f = 10 ** digits;
  return Math.round(v * f) / f;
}

/**
 * Appends samples newer than the last one held, then keeps at most `cap` and
 * none older than `windowMs` before the newest. Returns `prev` itself when
 * nothing was added, so React sees no change and draws nothing.
 */
export function mergeSamples(prev: HostSample[], add: HostSample[], cap: number, windowMs: number): HostSample[] {
  const lastT = prev.length > 0 ? prev[prev.length - 1].t : -Infinity;
  const fresh = add.filter((s) => s.t > lastT);
  if (fresh.length === 0) return prev;
  const next = prev.concat(fresh);
  const newest = next[next.length - 1].t;
  let start = Math.max(0, next.length - cap);
  while (start < next.length && next[start].t < newest - windowMs) start++;
  return start > 0 ? next.slice(start) : next;
}

export type Granularity = 'minute' | 'hour' | 'day';

const STEP: Record<Granularity, number> = {
  minute: 60_000,
  hour: 3_600_000,
  day: 86_400_000,
};

/**
 * Parses a time-series bucket key into Unix milliseconds. The server formats
 * buckets in UTC: "2006-01-02 15:04", "2006-01-02 15" or "2006-01-02".
 */
export function parseBucketKey(key: string, granularity: Granularity): number {
  const [date, time = ''] = key.split(' ');
  const [y, mo, d] = date.split('-').map(Number);
  let h = 0;
  let mi = 0;
  if (granularity !== 'day' && time) {
    const parts = time.split(':').map(Number);
    h = parts[0] ?? 0;
    mi = granularity === 'minute' ? (parts[1] ?? 0) : 0;
  }
  return Date.UTC(y, (mo || 1) - 1, d || 1, h, mi);
}

function floorTo(ms: number, granularity: Granularity): number {
  const step = STEP[granularity];
  return Math.floor(ms / step) * step;
}

export interface TrendPoint {
  t: number;
  Sent: number;
  Delivered: number;
  Opened: number;
  Inbound: number;
}

type BucketMetrics = Record<string, { metrics: Record<string, bigint | number> }>;

/**
 * Turns the server's sparse buckets into one point per bucket across the
 * range, zero where nothing happened. Without the zeros a chart joins the
 * points either side of a quiet hour with a line, and shows traffic that
 * never was. Ranges with no start (all time) keep only the buckets returned.
 * At most `maxPoints` buckets are emitted, the newest kept.
 */
export function fillBuckets(
  data: BucketMetrics,
  granularity: Granularity,
  startMs: number | undefined,
  endMs: number,
  maxPoints = 1500,
): TrendPoint[] {
  const byTime = new Map<number, TrendPoint>();
  for (const [key, value] of Object.entries(data)) {
    const t = parseBucketKey(key, granularity);
    if (Number.isNaN(t)) continue;
    const m = value.metrics;
    byTime.set(t, {
      t,
      Sent: Number(m['SENT'] ?? 0),
      Delivered: Number(m['DELIVERED'] ?? 0),
      Opened: Number(m['OPENED'] ?? 0),
      Inbound: Number(m['INBOUND_RECEIVED'] ?? 0),
    });
  }
  if (startMs === undefined) {
    return [...byTime.values()].sort((a, b) => a.t - b.t).slice(-maxPoints);
  }
  const step = STEP[granularity];
  const last = floorTo(endMs, granularity);
  const first = Math.max(floorTo(startMs, granularity), last - (maxPoints - 1) * step);
  const out: TrendPoint[] = [];
  for (let t = first; t <= last; t += step) {
    out.push(byTime.get(t) ?? { t, Sent: 0, Delivered: 0, Opened: 0, Inbound: 0 });
  }
  return out;
}

/** Tick label for a time axis, in the viewer's own time zone. */
export function formatTick(ms: number, spanMs: number): string {
  const d = new Date(ms);
  if (spanMs <= 2 * 86_400_000) {
    return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  }
  return d.toLocaleDateString([], { month: 'short', day: 'numeric' });
}

/** Full timestamp for a tooltip. */
export function formatInstant(ms: number, granularity?: Granularity): string {
  const d = new Date(ms);
  if (granularity === 'day') {
    return d.toLocaleDateString([], { year: 'numeric', month: 'short', day: 'numeric' });
  }
  return d.toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', second: granularity ? undefined : '2-digit' });
}

/**
 * Upper bound for a y-axis that starts at zero: a little above the peak, and
 * never below `floor`, so 0.4% CPU on an idle host reads as small rather than
 * filling the chart.
 */
export function niceMax(values: number[], floor: number): number {
  let peak = 0;
  for (const v of values) if (v > peak) peak = v;
  const target = Math.max(floor, peak * 1.15);
  const magnitude = 10 ** Math.floor(Math.log10(target));
  for (const m of [1, 2, 2.5, 5, 10]) {
    if (m * magnitude >= target) return m * magnitude;
  }
  return target;
}
