import { describe, expect, test } from 'bun:test';
import { fillBuckets, mergeSamples, niceMax, parseBucketKey, toHostSample, type HostSample } from './series';

const s = (t: number): HostSample => ({ t, cpu: 0, load: 0, heapMiB: 0, email: 0, push: 0 });

describe('mergeSamples', () => {
  test('appends only samples newer than the last held', () => {
    const prev = [s(1), s(2)];
    expect(mergeSamples(prev, [s(2), s(3)], 10, 1e9).map(x => x.t)).toEqual([1, 2, 3]);
  });
  test('returns the same array when nothing is new, so React skips a render', () => {
    const prev = [s(1), s(2)];
    expect(mergeSamples(prev, [s(1)], 10, 1e9)).toBe(prev);
  });
  test('keeps at most cap samples and none outside the window', () => {
    const prev = [s(1), s(2), s(3)];
    expect(mergeSamples(prev, [s(4), s(5)], 3, 1e9).map(x => x.t)).toEqual([3, 4, 5]);
    expect(mergeSamples(prev, [s(100)], 10, 50).map(x => x.t)).toEqual([100]);
  });
});

describe('toHostSample', () => {
  test('reports load as a percent of cores and heap in MiB', () => {
    const h = toHostSample({ unixMs: 1000n, cpuUsage: 0.4567, systemLoad15: 0.5, memoryUsage: 75n * 1024n * 1024n }, 4);
    expect(h).toEqual({ t: 1000, cpu: 0.46, load: 12.5, heapMiB: 75, email: 0, push: 0 });
  });

  test('carries each channel\'s send rate', () => {
    const h = toHostSample({ unixMs: 1n, cpuUsage: 0, systemLoad15: 0, memoryUsage: 0n, sentPerSecond: 4.256, pushPerSecond: 1.5 }, 1);
    expect([h.email, h.push]).toEqual([4.26, 1.5]);
  });
});

describe('parseBucketKey', () => {
  test('reads the server buckets as UTC', () => {
    expect(parseBucketKey('2026-12-12 14:05', 'minute')).toBe(Date.UTC(2026, 11, 12, 14, 5));
    expect(parseBucketKey('2026-12-12 14', 'hour')).toBe(Date.UTC(2026, 11, 12, 14));
    expect(parseBucketKey('2026-12-12', 'day')).toBe(Date.UTC(2026, 11, 12));
  });
});

describe('fillBuckets', () => {
  test('fills quiet buckets with zeros across the range', () => {
    const start = Date.UTC(2026, 11, 12, 14, 0);
    const end = Date.UTC(2026, 11, 12, 14, 4, 30);
    const out = fillBuckets({ '2026-12-12 14:02': { metrics: { SENT: 3n, INBOUND_RECEIVED: 1n } } }, 'minute', start, end);
    expect(out.map(p => p.Sent)).toEqual([0, 0, 3, 0, 0]);
    expect(out[2].Inbound).toBe(1);
    expect(out[0].t).toBe(start);
  });
  test('with no start keeps only the buckets returned, in order', () => {
    const out = fillBuckets({ '2026-12-12': { metrics: { SENT: 1 } }, '2026-12-10': { metrics: { SENT: 2 } } }, 'day', undefined, Date.now());
    expect(out.map(p => p.Sent)).toEqual([2, 1]);
  });
  test('never emits more than maxPoints', () => {
    const out = fillBuckets({}, 'minute', 0, 10_000 * 60_000, 100);
    expect(out.length).toBe(100);
  });
});

describe('niceMax', () => {
  test('keeps small values small against a floor', () => {
    expect(niceMax([0.4, 0.6], 5)).toBe(5);
  });
  test('rounds a peak up to a readable top', () => {
    expect(niceMax([37], 1)).toBe(50);
    expect(niceMax([180], 1)).toBe(250);
  });
});
