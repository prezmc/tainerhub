// Trend charts: one measure per chart (no second axis), with a crosshair
// and tooltip on hover, the period's peak in the tooltip, and a dashed line
// for a ceiling (a memory limit or the disk's size). The network chart draws
// two lines in the same unit: received and sent.
import { useId, useMemo, useState, type PointerEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api, mem } from './api'
import { bytes as size } from './storage'
import { coresText } from './cpu'
import { RANGES, asHostShare, capOf, freshness, hasData, linePath, nearest, peakOf, rate, timeLabel, valueOf, yTop, type Metric, type TrendRange, type TrendSeries } from './trends'
import { cx } from './ui'

const W = 600 // drawing units; the SVG scales to its box

/** A second line on a chart, in the same unit: its metric and what to call each line. */
export interface SecondLine {
  metric: Metric
  label: string // e.g. "sent"
  first: string // the main line's name, e.g. "received"
}

/** A moment marked on a chart. */
export interface ChartMark {
  t: number
  label: string
  tone?: 'warn' | 'good'
}

export function TrendChart({
  s,
  metric,
  title,
  fmt,
  percent,
  capLabel = 'limit',
  height = 120,
  also,
  marks,
}: {
  s: TrendSeries
  metric: Metric
  title: string
  fmt: (v: number) => string
  percent?: boolean
  capLabel?: string
  height?: number
  also?: SecondLine
  /** Moments to mark with a dashed upright line (unix seconds), e.g. when an alert began. */
  marks?: ChartMark[]
}) {
  const id = useId()
  const [hover, setHover] = useState<number | undefined>()
  const pts = s.points
  const h = height
  if (!hasData(s, metric) && !(also && hasData(s, also.metric))) {
    return (
      <figure className="rounded-md bg-white/[0.03] p-3 ring-1 ring-white/10">
        <figcaption className="text-xs font-semibold text-ink-100/80">{title}</figcaption>
        <p className="mt-2 text-xs text-ink-100/50">No data for this period yet.</p>
      </figure>
    )
  }
  const t0 = pts[0].t
  const t1 = Math.max(pts[pts.length - 1].t, t0 + s.step)
  const top = yTop(pts, metric, { percent, also: also?.metric })
  const cap = capOf(pts, metric)
  const box = { w: W, h, t0, t1, top, step: s.step }
  const d = linePath(pts, metric, box)
  const d2 = also ? linePath(pts, also.metric, box) : ''
  const capY = cap && cap <= top ? h - (cap / top) * h : undefined
  const hp = hover === undefined ? undefined : nearest(pts, hasData(s, metric) ? metric : also!.metric, hover)
  const hx = hp ? ((hp.t - t0) / Math.max(t1 - t0, 1)) * W : 0
  const hv = hp ? valueOf(hp, metric) : undefined
  const hv2 = hp && also ? valueOf(hp, also.metric) : undefined
  const dotY = (v: number) => h - (Math.min(v, top) / top) * h
  const shownMarks = (marks ?? []).filter((m) => m.t >= t0 && m.t <= t1 + s.step).map((m) => ({ ...m, x: (Math.min(m.t, t1) - t0) / Math.max(t1 - t0, 1) }))
  const latest = [...pts].reverse().find((p) => valueOf(p, metric) !== undefined)
  const latest2 = also && [...pts].reverse().find((p) => valueOf(p, also.metric) !== undefined)

  const onMove = (e: PointerEvent<SVGSVGElement>) => {
    const r = e.currentTarget.getBoundingClientRect()
    const f = Math.min(Math.max((e.clientX - r.left) / r.width, 0), 1)
    setHover(t0 + f * (t1 - t0))
  }

  return (
    <figure className="rounded-md bg-white/[0.03] p-3 ring-1 ring-white/10">
      <figcaption className="flex items-baseline justify-between gap-2 text-xs">
        <span className="font-semibold text-ink-100/80">{title}</span>
        {also ? (
          <span className="mono flex gap-3">
            <span className="text-lime-300" title={also.first}>
              ↓ {latest ? fmt(valueOf(latest, metric)!) : '–'}
            </span>
            <span className="text-cyan-300" title={also.label}>
              ↑ {latest2 ? fmt(valueOf(latest2, also.metric)!) : '–'}
            </span>
          </span>
        ) : (
          <span className="mono text-white">{latest ? fmt(valueOf(latest, metric)!) : '–'}</span>
        )}
      </figcaption>
      <div className="relative mt-2">
        <svg
          viewBox={`0 0 ${W} ${h}`}
          preserveAspectRatio="none"
          className="block w-full touch-none overflow-visible"
          style={{ height: h }}
          role="img"
          aria-labelledby={id}
          onPointerMove={onMove}
          onPointerDown={onMove}
          onPointerLeave={() => setHover(undefined)}
        >
          <title id={id}>{`${title} over ${RANGES.find((r) => r.id === s.range)?.label ?? s.range}`}</title>
          {[0.5, 1].map((f) => (
            <line key={f} x1={0} x2={W} y1={h - f * h} y2={h - f * h} className="stroke-white/[0.07]" strokeWidth={1} vectorEffect="non-scaling-stroke" />
          ))}
          <line x1={0} x2={W} y1={h} y2={h} className="stroke-white/20" strokeWidth={1} vectorEffect="non-scaling-stroke" />
          {capY !== undefined && <line x1={0} x2={W} y1={capY} y2={capY} className="stroke-ink-300/70" strokeWidth={1} strokeDasharray="4 4" vectorEffect="non-scaling-stroke" />}
          {shownMarks.map((m) => (
            <line key={`${m.t}${m.label}`} x1={m.x * W} x2={m.x * W} y1={0} y2={h} className={m.tone === 'good' ? 'stroke-emerald-400/70' : 'stroke-amber-400/80'} strokeWidth={1.5} strokeDasharray="3 3" vectorEffect="non-scaling-stroke" />
          ))}
          {d2 && <path d={d2} fill="none" className="stroke-cyan-400" strokeWidth={2} strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" />}
          <path d={d} fill="none" className="stroke-lime-400" strokeWidth={2} strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" />
          {hp && <line x1={hx} x2={hx} y1={0} y2={h} className="stroke-white/40" strokeWidth={1} vectorEffect="non-scaling-stroke" />}
        </svg>
        {hp && hv !== undefined && (
          <span
            className="pointer-events-none absolute size-2.5 -translate-x-1/2 -translate-y-1/2 rounded-full bg-lime-400 ring-2 ring-panel"
            style={{ left: `${(hx / W) * 100}%`, top: dotY(hv) }}
          />
        )}
        {hp && hv2 !== undefined && (
          <span
            className="pointer-events-none absolute size-2.5 -translate-x-1/2 -translate-y-1/2 rounded-full bg-cyan-400 ring-2 ring-panel"
            style={{ left: `${(hx / W) * 100}%`, top: dotY(hv2) }}
          />
        )}
        {hp && also && (hv !== undefined || hv2 !== undefined) && (
          <div
            className={cx(
              'pointer-events-none absolute top-0 z-10 rounded-[3px] bg-ink-950/95 px-2.5 py-1.5 text-[11px] shadow-lg ring-1 ring-white/15',
              hx / W > 0.6 ? '-translate-x-[calc(100%+8px)]' : 'translate-x-2',
            )}
            style={{ left: `${(hx / W) * 100}%` }}
          >
            <div className="text-ink-100/60">{timeLabel(hp.t, s.range, true)}</div>
            {(
              [
                [metric, hv, also.first, 'text-lime-300'],
                [also.metric, hv2, also.label, 'text-cyan-300'],
              ] as const
            ).map(([m, v, label, tint]) => (
              <div key={m} className="mono whitespace-nowrap">
                <div>
                  <span className={tint}>{label}</span> <span className="text-white">{v === undefined ? '–' : `${s.step > 300 ? 'avg ' : ''}${fmt(v)}`}</span>
                </div>
                {peakOf(hp, m) !== undefined && s.step > 60 && <div className="text-ink-100/60">peak {fmt(peakOf(hp, m)!)}</div>}
              </div>
            ))}
          </div>
        )}
        {hp && !also && hv !== undefined && (
          <div
            className={cx(
              'pointer-events-none absolute top-0 z-10 rounded-[3px] bg-ink-950/95 px-2.5 py-1.5 text-[11px] shadow-lg ring-1 ring-white/15',
              hx / W > 0.6 ? '-translate-x-[calc(100%+8px)]' : 'translate-x-2',
            )}
            style={{ left: `${(hx / W) * 100}%` }}
          >
            <div className="text-ink-100/60">{timeLabel(hp.t, s.range, true)}</div>
            <div className="mono text-white">
              {s.step > 300 ? 'avg ' : ''}
              {fmt(hv)}
            </div>
            {peakOf(hp, metric) !== undefined && s.step > 60 && <div className="mono text-ink-100/60">peak {fmt(peakOf(hp, metric)!)}</div>}
          </div>
        )}
        {shownMarks.map((m) => (
          <span
            key={`${m.t}${m.label}`}
            className={cx('pointer-events-none absolute bottom-0 whitespace-nowrap px-1 text-[10px] font-medium', m.tone === 'good' ? 'text-emerald-300' : 'text-amber-300', m.x > 0.6 ? '-translate-x-full' : '')}
            style={{ left: `${m.x * 100}%` }}
          >
            {m.label}
          </span>
        ))}
        <span className="pointer-events-none absolute right-0 top-0 -translate-y-0.5 text-[10px] text-ink-100/40">{fmt(top)}</span>
        {capY !== undefined && cap !== undefined && (
          <span className="pointer-events-none absolute left-0 text-[10px] text-ink-100/50" style={{ top: Math.max(capY - 13, 0) }}>
            {capLabel} {fmt(cap)}
          </span>
        )}
      </div>
      <div className="mt-1 flex justify-between text-[10px] text-ink-100/40">
        <span>{timeLabel(t0, s.range)}</span>
        <span>{s.live ? 'now' : timeLabel(t1, s.range)}</span>
      </div>
    </figure>
  )
}

/** A small line with no axes, for host cards; also: a second line (network sent) on the same scale. */
export function Sparkline({ s, metric, percent, label, also }: { s?: TrendSeries; metric: Metric; percent?: boolean; label: string; also?: Metric }) {
  const h = 28
  if (!s || (!hasData(s, metric) && !(also && hasData(s, also)))) return <div className="h-7 text-[10px] leading-7 text-ink-100/35">no history yet</div>
  const pts = s.points
  const t0 = pts[0].t
  const t1 = Math.max(pts[pts.length - 1].t, t0 + s.step)
  const top = yTop(pts, metric, { percent, also })
  const box = { w: W, h: h - 2, t0, t1, top, step: s.step }
  return (
    <svg viewBox={`0 0 ${W} ${h}`} preserveAspectRatio="none" className="block h-7 w-full" role="img" aria-label={label}>
      <line x1={0} x2={W} y1={h - 0.5} y2={h - 0.5} className="stroke-white/15" strokeWidth={1} vectorEffect="non-scaling-stroke" />
      {also && <path d={linePath(pts, also, box)} fill="none" className="stroke-cyan-400/80" strokeWidth={1.5} strokeLinejoin="round" vectorEffect="non-scaling-stroke" />}
      <path d={linePath(pts, metric, box)} fill="none" className="stroke-lime-400/90" strokeWidth={1.5} strokeLinejoin="round" vectorEffect="non-scaling-stroke" />
    </svg>
  )
}

export const pct = (v: number) => `${v < 10 ? v.toFixed(1) : Math.round(v)}%`

/** Range buttons. */
export function RangePicker({ value, onChange }: { value: TrendRange; onChange: (r: TrendRange) => void }) {
  return (
    <div className="flex gap-0.5 rounded-[3px] bg-black/30 p-0.5 ring-1 ring-white/10" role="group" aria-label="Period">
      {RANGES.map((r) => (
        <button
          key={r.id}
          onClick={() => onChange(r.id)}
          aria-pressed={value === r.id}
          title={r.detail}
          className={cx('rounded-[2px] px-2 py-0.5 text-xs transition', value === r.id ? 'bg-lime-400 font-semibold text-ink-950' : 'text-ink-100/70 hover:text-white')}
        >
          {r.label}
        </button>
      ))}
    </div>
  )
}

/**
 * History charts for a host (container undefined) or a container: CPU,
 * memory, storage and network (a container's once its agent measures it), with the period and how fresh
 * the data is.
 */
export function TrendCharts({ hostId, container, ncpu, netNote }: { hostId: string; container?: string; ncpu?: number; netNote?: string }) {
  const [range, setRange] = useState<TrendRange>('2d')
  const path = container ? `/api/hosts/${hostId}/containers/${encodeURIComponent(container)}/trends` : `/api/hosts/${hostId}/trends`
  const q = useQuery({
    queryKey: ['trend', hostId, container ?? '', range],
    queryFn: () => api<TrendSeries>(`${path}?range=${range}`),
    refetchInterval: range === '2d' ? 60000 : 600000,
  })
  // A container's CPU comes as % of one core; shown as a share of its host
  // (the host chart's scale) when the host's cores are known.
  const shared = !!container && !!ncpu
  const s = useMemo(() => (q.data && shared ? asHostShare(q.data, ncpu!) : q.data), [q.data, shared, ncpu])
  const cpuFmt = shared ? (v: number) => `${pct(v)} · ${coresText((v * ncpu!))}` : pct
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <RangePicker value={range} onChange={setRange} />
        <span className="text-xs text-ink-100/50" title="Built from the stats agents already send: a point every 5 minutes for 2 days, every hour for 30 days, every day for a year.">
          {q.isPending ? 'Loading…' : q.isError ? "Couldn't load the history" : freshness(s)}
        </span>
      </div>
      {s && (
        <div className="grid gap-2">
          <TrendChart s={s} metric="cpu" title={!container ? 'CPU' : shared ? `CPU (share of the host's ${ncpu} cores)` : 'CPU (% of one core)'} fmt={cpuFmt} percent={!container} />
          <TrendChart s={s} metric="mem" title={container ? 'Memory' : 'Memory in use'} fmt={(v) => mem(v)} capLabel={container ? 'limit' : 'total'} />
          <TrendChart s={s} metric="disk" title={container ? 'Storage' : 'Disk used (stacks folder)'} fmt={(v) => (container ? size(v) : mem(v))} capLabel="disk size" />
          {(!container || hasData(s, 'rx')) && <TrendChart s={s} metric="rx" also={{ metric: 'tx', label: 'sent', first: 'received' }} title="Network" fmt={rate} />}
          {container && netNote && <p className="text-xs text-ink-100/50">{netNote}</p>}
        </div>
      )}
    </div>
  )
}
