// Trends: charts of a host's or container's CPU, memory and storage (and a
// host's network) over time (see internal/monitor). Pure helpers here; the chart is chart.tsx.

/** One period of a chart. Missing fields weren't known then. */
export interface TrendPoint {
  t: number // unix seconds, the period's start
  cpu?: number
  cpuMax?: number
  mem?: number
  memMax?: number
  memTotal?: number
  disk?: number
  diskTotal?: number
  /** A host's network throughput, bytes per second received and sent, with the period's peaks. */
  netRx?: number
  netRxMax?: number
  netTx?: number
  netTxMax?: number
}

export interface TrendSeries {
  range: TrendRange
  step: number // seconds each point covers
  points: TrendPoint[]
  live?: boolean // the last point is the current, unfinished period
}

export type TrendRange = '2d' | '30d' | '1y'

export const RANGES: { id: TrendRange; label: string; detail: string }[] = [
  { id: '2d', label: '2 days', detail: '5-minute points' },
  { id: '30d', label: '30 days', detail: 'hourly points' },
  { id: '1y', label: '1 year', detail: 'daily points' },
]

/** A value in a chart: what to plot, and its peak in the same period. */
export type Metric = 'cpu' | 'mem' | 'disk' | 'rx' | 'tx'

export function valueOf(p: TrendPoint, m: Metric): number | undefined {
  switch (m) {
    case 'cpu':
      return p.cpu
    case 'mem':
      return p.mem
    case 'disk':
      return p.disk
    case 'rx':
      return p.netRx
    case 'tx':
      return p.netTx
  }
}

export function peakOf(p: TrendPoint, m: Metric): number | undefined {
  return m === 'cpu' ? p.cpuMax : m === 'mem' ? p.memMax : m === 'rx' ? p.netRxMax : m === 'tx' ? p.netTxMax : undefined
}

/** A rate in bytes per second: "1.2 MB/s", "340 KB/s" (decimal units, like disk sizes). */
export function rate(n?: number): string {
  if (n === undefined || !Number.isFinite(n)) return '–'
  const units = ['B/s', 'KB/s', 'MB/s', 'GB/s']
  let i = 0
  let v = Math.max(n, 0)
  while (v >= 999.5 && i < units.length - 1) {
    v /= 1000
    i++
  }
  return `${i > 0 && v < 9.95 ? v.toFixed(1) : Math.round(v)} ${units[i]}`
}

/** The ceiling drawn as a dashed line: a memory limit or a disk's size. */
export function capOf(points: TrendPoint[], m: Metric): number | undefined {
  for (let i = points.length - 1; i >= 0; i--) {
    const v = m === 'mem' ? points[i].memTotal : m === 'disk' ? points[i].diskTotal : undefined
    if (v) return v
  }
  return undefined
}

/**
 * A container's series with CPU as a share of its host's ncpu cores
 * (0-100) instead of % of one core, the scale the host's own chart uses.
 */
export function asHostShare(s: TrendSeries, ncpu: number): TrendSeries {
  const n = Math.max(ncpu || 1, 1)
  const div = (v: number | undefined) => (v === undefined ? undefined : v / n)
  return { ...s, points: s.points.map((p) => ({ ...p, cpu: div(p.cpu), cpuMax: div(p.cpuMax) })) }
}

/** A round top for the y axis at or above v: 1, 2, 2.5 or 5 times a power of ten. */
export function niceMax(v: number): number {
  if (!(v > 0)) return 1
  const p = 10 ** Math.floor(Math.log10(v))
  for (const f of [1, 2, 2.5, 5, 10]) if (f * p >= v) return f * p
  return 10 * p
}

/**
 * The y axis's top. CPU on a host is out of 100; a container's CPU (a
 * small share of its host, see asHostShare), sizes and network rates scale
 * to the data. A cap (limit or disk size) is
 * included only when the data reaches half of it, so a small container
 * under a big limit still shows its shape.
 */
export function yTop(points: TrendPoint[], m: Metric, opts: { percent?: boolean; also?: Metric } = {}): number {
  let hi = 0
  // Network peaks (one burst can be 100 times the period's average) would
  // flatten the line, so its axis fits the averages; tooltips give the peaks.
  const top = (p: TrendPoint, x: Metric) => Math.max(valueOf(p, x) ?? 0, x === 'rx' || x === 'tx' ? 0 : (peakOf(p, x) ?? 0))
  for (const p of points) {
    hi = Math.max(hi, top(p, m))
    // A second line on the same chart (network sent beside received) shares the axis.
    if (opts.also) hi = Math.max(hi, top(p, opts.also))
  }
  if (opts.percent) return Math.max(100, niceMax(hi))
  const cap = capOf(points, m)
  return niceMax(Math.max(hi * 1.05, cap && hi >= cap / 2 ? cap : 0))
}

/**
 * The SVG path through the points that have a value, in a w×h box with
 * the y axis from 0 to top. A gap longer than two steps (the host was off,
 * or the container didn't exist) breaks the line.
 */
export function linePath(points: TrendPoint[], m: Metric, box: { w: number; h: number; t0: number; t1: number; top: number; step: number }): string {
  const { w, h, t0, t1, top, step } = box
  const span = Math.max(t1 - t0, 1)
  const x = (t: number) => ((t - t0) / span) * w
  const y = (v: number) => h - (Math.min(v, top) / top) * h
  let d = ''
  let last: number | undefined
  for (const p of points) {
    const v = valueOf(p, m)
    if (v === undefined) continue
    const cmd = last === undefined || p.t - last > step * 2 ? 'M' : 'L'
    d += `${cmd}${x(p.t).toFixed(1)},${y(v).toFixed(1)}`
    last = p.t
  }
  return d
}

/** The point nearest to time t, if any has a value for the metric. */
export function nearest(points: TrendPoint[], m: Metric, t: number): TrendPoint | undefined {
  let best: TrendPoint | undefined
  for (const p of points) {
    if (valueOf(p, m) === undefined) continue
    if (!best || Math.abs(p.t - t) < Math.abs(best.t - t)) best = p
  }
  return best
}

/** How old the newest point is, in words: "updated 3 min ago". */
export function freshness(s: TrendSeries | undefined, now = Date.now() / 1000): string {
  const last = s?.points.at(-1)
  if (!last) return 'no data yet'
  // A finished point is as new as its period's end; the live one, as now.
  const end = s?.live ? now : last.t + (s?.step ?? 0)
  const ago = Math.max(0, Math.round(now - end))
  if (ago < 90) return 'up to date'
  if (ago < 3600) return `updated ${Math.round(ago / 60)} min ago`
  if (ago < 86400 * 2) return `updated ${Math.round(ago / 3600)} h ago`
  return `updated ${Math.round(ago / 86400)} days ago`
}

/** A time on the x axis or in a tooltip: hours for short ranges, dates for long. */
export function timeLabel(t: number, range: TrendRange, withTime = false): string {
  const d = new Date(t * 1000)
  if (range === '1y') return d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: withTime ? 'numeric' : undefined })
  if (range === '30d' && !withTime) return d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' })
  return d.toLocaleString(undefined, { weekday: range === '2d' ? 'short' : undefined, day: range === '30d' ? 'numeric' : undefined, month: range === '30d' ? 'short' : undefined, hour: '2-digit', minute: '2-digit' })
}

/** Whether a series has anything to plot for a metric. */
export const hasData = (s: TrendSeries | undefined, m: Metric) => !!s?.points.some((p) => valueOf(p, m) !== undefined)
