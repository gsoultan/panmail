import React from 'react';
import { AreaChart, type AreaChartSeries } from '@mantine/charts';
import { formatInstant, formatTick, niceMax, type Granularity } from './series';

interface TimeAreaChartProps<T extends { t: number }> {
  data: T[];
  series: AreaChartSeries[];
  h: number;
  /** Lowest top for the y-axis, so near-zero values look near zero. */
  yFloor?: number;
  /** Fixed top for the y-axis, such as 100 for a percentage at its limit. */
  yCap?: number;
  unit?: string;
  granularity?: Granularity;
  withLegend?: boolean;
  type?: 'default' | 'stacked';
  valueFormatter?: (value: number) => string;
}

function formatAxis(v: number): string {
  if (v === 0) return '0';
  if (Math.abs(v) >= 100) return Math.round(v).toString();
  return Number(v.toPrecision(3)).toString();
}

/**
 * An area chart on a real time axis. Points are placed by their time, so a
 * gap in the data (a restart, say) shows as a gap rather than being closed
 * up; ticks and tooltips are in the viewer's time zone.
 *
 * Tuned for live data: no point markers (a day of five-minute points is 288
 * dots, which is what made the old chart unreadable), no animation (each
 * update would replay it, costing a frame budget every few seconds), and a
 * linear curve, which unlike monotone never invents a peak between samples.
 */
export function TimeAreaChart<T extends { t: number }>({
  data,
  series,
  h,
  yFloor = 1,
  yCap,
  unit,
  granularity,
  withLegend,
  type = 'default',
  valueFormatter,
}: TimeAreaChartProps<T>) {
  const first = data.length > 0 ? data[0].t : 0;
  const last = data.length > 0 ? data[data.length - 1].t : 0;
  const span = last - first;

  const top = React.useMemo(() => {
    const values: number[] = [];
    for (const d of data) {
      let stacked = 0;
      for (const s of series) {
        const v = Number((d as Record<string, unknown>)[s.name] ?? 0);
        if (type === 'stacked') stacked += v;
        else values.push(v);
      }
      if (type === 'stacked') values.push(stacked);
    }
    const nice = niceMax(values, yFloor);
    return yCap !== undefined ? Math.min(nice, yCap) : nice;
  }, [data, series, yFloor, yCap, type]);

  return (
    <AreaChart
      h={h}
      data={data}
      dataKey="t"
      series={series}
      type={type}
      curveType="linear"
      withDots={false}
      strokeWidth={1.5}
      fillOpacity={0.15}
      tickLine="none"
      gridAxis="y"
      strokeDasharray="3 3"
      withLegend={withLegend}
      valueFormatter={(v) => (valueFormatter ? valueFormatter(v) : formatAxis(v)) + (unit ?? '')}
      areaProps={{ isAnimationActive: false }}
      xAxisProps={{
        type: 'number',
        scale: 'time',
        domain: ['dataMin', 'dataMax'],
        tickFormatter: (v: number) => formatTick(v, span),
        minTickGap: 48,
      }}
      // Five even ticks from zero; the unit is in the title and the tooltip,
      // not on every tick, where it wrapped.
      yAxisProps={{
        domain: [0, top],
        ticks: [0, top / 4, top / 2, (top * 3) / 4, top],
        tickFormatter: formatAxis,
        interval: 0,
        width: 40,
      }}
      tooltipProps={{
        labelFormatter: (label: unknown) => formatInstant(Number(label), granularity),
      }}
      tooltipAnimationDuration={0}
    />
  );
}
