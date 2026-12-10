import { useMemo, useState, type ReactNode } from 'react'
import { Link, useParams } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowLeft, BellOff, CircleCheck, CircleX, Info, PanelRight, Send, TriangleAlert, X } from 'lucide-react'
import { api, can, errorText, hostAddress, mem, timeAgo } from '../api'
import {
  RULES,
  chartsFor,
  deliveryVerdict,
  growthRate,
  incidentMeta,
  kindInfo,
  lasted,
  latestDeliveries,
  levelInfo,
  rangeFor,
  ruleLabel,
  ruleText,
  timeToFill,
  type ChartPlan,
  type Delivery,
  type IncidentPage as Page,
} from '../alerts'
import { pct, RangePicker, TrendChart, type ChartMark } from '../chart'
import { asHostShare, freshness, rate, type TrendRange, type TrendSeries } from '../trends'
import { bytes } from '../storage'
import { coresText } from '../cpu'
import { useFleet, useOpenDetails } from '../fleet'
import { Badge, Button, Card, ErrorNote, cx, useToast } from '../ui'
import { useMe } from './AppLayout'

const DISMISSABLE = new Set(['updateFailed', 'moveFailed', 'deployFailed', 'manualUpdateFailed'])

/** One alert: what it is, its history charts, and whether its message went out. */
export function IncidentPage() {
  const { incidentId } = useParams({ from: '/app/alerts/$incidentId' })
  const me = useMe()
  const qc = useQueryClient()
  const toast = useToast()
  const q = useQuery({ queryKey: ['incident', incidentId], queryFn: () => api<Page>(`/api/incidents/${incidentId}`), refetchInterval: 60000 })
  const dismiss = useMutation({
    mutationFn: (id: number) => api(`/api/incidents/${id}/dismiss`, { method: 'POST' }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['incident', incidentId] })
      qc.invalidateQueries({ queryKey: ['incidents'] })
      toast('good', 'Dismissed')
    },
    onError: (e) => toast('bad', errorText(e)),
  })

  return (
    <div className="space-y-5">
      <Link to="/alerts" className="inline-flex items-center gap-1.5 text-sm text-ink-100/70 hover:text-white">
        <ArrowLeft className="size-4" /> Alerts
      </Link>
      <ErrorNote error={q.isError ? errorText(q.error) : null} />
      {q.isPending && <p className="text-sm text-ink-100/60">Loading…</p>}
      {q.data && (
        <Body
          p={q.data}
          action={
            DISMISSABLE.has(q.data.incident.rule) && !q.data.incident.resolvedAt && can(me.user, 'admin') ? (
              <Button icon={X} loading={dismiss.isPending} onClick={() => dismiss.mutate(q.data.incident.id)}>
                Dismiss
              </Button>
            ) : null
          }
        />
      )}
    </div>
  )
}

function Body({ p, action }: { p: Page; action: ReactNode }) {
  const i = p.incident
  const open = !i.resolvedAt
  const Icon = i.severity === 'info' ? Info : open ? TriangleAlert : CircleCheck
  const { hosts, containers } = useFleet()
  const host = hosts.find((h) => h.id === i.hostId)
  const container = i.target ? containers.find((c) => c.hostId === i.hostId && c.name === i.target) : undefined
  const openDetails = useOpenDetails()
  const plan = chartsFor(i)
  const info = RULES.find((r) => r.name === i.rule)
  const addr = hostAddress(host)

  return (
    <>
      <header className={cx('rounded-md p-4', open && i.severity !== 'info' ? 'bg-amber-400/[0.06] ring-1 ring-amber-400/25' : 'bg-white/[0.03] ring-1 ring-white/10')}>
        <div className="flex items-start gap-3">
          <Icon className={cx('mt-1 size-5 shrink-0', i.severity === 'info' ? 'text-sky-300' : open ? 'text-amber-300' : 'text-emerald-300')} aria-hidden />
          <div className="min-w-0 flex-1">
            <h1 className="font-display text-xl font-bold text-white">{i.title}</h1>
            <div className="mt-2 flex flex-wrap gap-2">
              <Badge tone={levelInfo(i.level).tone}>{levelInfo(i.level).label}</Badge>
              <Badge tone={open ? 'warn' : 'idle'}>{ruleLabel(i.rule)}</Badge>
              {i.severity !== 'info' && <Badge tone={open ? 'warn' : 'good'}>{open ? 'open' : 'cleared'}</Badge>}
            </div>
            {i.detail && <p className="mt-2 break-words text-sm text-ink-100/75">{i.detail}</p>}
          </div>
        </div>
        {action && <div className="mt-3 flex justify-end">{action}</div>}
      </header>

      <Card className="divide-y divide-white/[0.05] text-sm">
        {i.host && (
          <Fact label="Host">
            {host ? (
              <Link to="/containers" search={{ host: host.id }} className="text-white hover:text-lime-200 hover:underline">
                {i.host}
              </Link>
            ) : (
              <span className="text-white">{i.host}</span>
            )}
            {addr && <span className="mono ml-2 text-ink-100/60">{addr}</span>}
          </Fact>
        )}
        {i.target && (
          <Fact label={plan?.of === 'container' || container ? 'Container' : 'What'}>
            <span className="mono text-white">{i.target}</span>
            {container && (
              <button onClick={() => openDetails(container)} className="ml-3 inline-flex items-center gap-1 text-xs text-lime-300 hover:text-lime-200">
                <PanelRight className="size-3.5" /> Details
              </button>
            )}
          </Fact>
        )}
        <Fact label={i.severity === 'info' ? 'When' : 'Started'}>
          <span className="text-white">{new Date(i.openedAt).toLocaleString()}</span> <span className="text-ink-100/50">({timeAgo(i.openedAt)})</span>
        </Fact>
        {i.severity !== 'info' && (
          <Fact label={open ? 'Open for' : 'Lasted'}>
            <span className="text-white">{lasted(i.openedAt, i.resolvedAt)}</span>
            {i.resolvedAt && <span className="text-ink-100/50"> · {incidentMeta(i).split(' · ').slice(1).join(' · ')}</span>}
            {open && i.reopened ? <span className="text-ink-100/50"> · came back {i.reopened}×</span> : null}
          </Fact>
        )}
        {info && (
          <Fact label="Rule">
            <span className="text-ink-100/80">{ruleText(info, p.rule)}</span>
            {p.rule && !p.rule.on && <span className="text-ink-100/50"> (now switched off)</span>}
          </Fact>
        )}
      </Card>

      {plan && i.hostId && <Charts plan={plan} p={p} hostId={i.hostId} ncpu={host?.hello?.ncpu} diskFree={host?.load?.diskFree} />}

      <Delivered p={p} />
    </>
  )
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex gap-3 px-4 py-2.5">
      <span className="w-20 shrink-0 text-xs uppercase tracking-wider text-ink-100/50">{label}</span>
      <span className="min-w-0 flex-1 break-words">{children}</span>
    </div>
  )
}

const TITLES = { cpu: 'CPU', mem: 'Memory', disk: 'Storage', rx: 'Network' } as const

/** The charts that tell the alert's story, with when it began (and ended) marked. */
function Charts({ plan, p, hostId, ncpu, diskFree }: { plan: ChartPlan; p: Page; hostId: string; ncpu?: number; diskFree?: number }) {
  const i = p.incident
  const [range, setRange] = useState<TrendRange>(() => rangeFor(i.openedAt))
  const container = plan.of === 'container' ? i.target : undefined
  const path = container ? `/api/hosts/${hostId}/containers/${encodeURIComponent(container)}/trends` : `/api/hosts/${hostId}/trends`
  const q = useQuery({
    queryKey: ['trend', hostId, container ?? '', range],
    queryFn: () => api<TrendSeries>(`${path}?range=${range}`),
    refetchInterval: range === '2d' ? 60000 : 600000,
  })
  const shared = !!container && !!ncpu
  const s = useMemo(() => (q.data && shared ? asHostShare(q.data, ncpu!) : q.data), [q.data, shared, ncpu])
  const marks: ChartMark[] = [{ t: new Date(i.openedAt).getTime() / 1000, label: i.severity === 'info' ? 'here' : 'began' }]
  if (i.resolvedAt) marks.push({ t: new Date(i.resolvedAt).getTime() / 1000, label: 'ended', tone: 'good' })
  // Storage growth: how fast, and how long the host's disk lasts at that pace.
  const grow = i.rule === 'storageGrowth' && q.data && range === '2d' ? growthRate(q.data.points) : undefined
  const fill = grow && diskFree ? timeToFill(diskFree, grow.perHour) : undefined

  const fmt = {
    cpu: shared ? (v: number) => `${pct(v)} · ${coresText(v * ncpu!)}` : pct,
    mem: (v: number) => mem(v),
    disk: (v: number) => (container ? bytes(v) : mem(v)),
    rx: rate,
  }

  return (
    <section aria-labelledby="alert-history" className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 id="alert-history" className="font-display text-lg font-bold text-white">
          Trend
        </h2>
        <RangePicker value={range} onChange={setRange} />
      </div>
      {grow && (
        <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
          <Stat label={`Grew in ${Math.round(grow.hours)} h`} value={`${bytes(grow.from)} → ${bytes(grow.to)}`} />
          <Stat label="Pace" value={`${grow.perHour >= 0 ? '+' : ''}${bytes(Math.abs(grow.perHour))}/h`} tone={grow.perHour > 0 ? 'warn' : undefined} />
          {diskFree !== undefined && <Stat label="Host disk free" value={mem(diskFree)} sub={fill ? `${fill} at this pace` : undefined} tone={fill === 'under an hour' || fill?.endsWith('hours') ? 'bad' : undefined} />}
        </div>
      )}
      <p className="text-xs text-ink-100/50">{q.isPending ? 'Loading…' : q.isError ? "Couldn't load the history" : `${container ? `${container} on ${i.host}` : i.host} · ${freshness(s)}`}</p>
      {s && (
        <div className="grid gap-2">
          {plan.metrics.map((m) => (
            <TrendChart
              key={m}
              s={s}
              metric={m}
              marks={marks}
              height={m === plan.metrics[0] ? 160 : 110}
              title={m === 'cpu' && container ? (shared ? `CPU (share of the host's ${ncpu} cores)` : 'CPU (% of one core)') : m === 'disk' && !container ? 'Disk used (stacks folder)' : TITLES[m]}
              fmt={fmt[m]}
              percent={m === 'cpu' && !container}
              capLabel={m === 'disk' ? 'disk size' : container ? 'limit' : 'total'}
              also={m === 'rx' ? { metric: 'tx', label: 'sent', first: 'received' } : undefined}
            />
          ))}
        </div>
      )}
    </section>
  )
}

function Stat({ label, value, sub, tone }: { label: string; value: string; sub?: string; tone?: 'warn' | 'bad' }) {
  return (
    <div className="rounded-md bg-white/[0.03] p-3 ring-1 ring-white/10">
      <div className="text-[10px] uppercase tracking-wider text-ink-100/50">{label}</div>
      <div className={cx('mono mt-1 text-sm', tone === 'bad' ? 'text-red-300' : tone === 'warn' ? 'text-amber-200' : 'text-white')}>{value}</div>
      {sub && <div className="mt-0.5 text-[11px] text-ink-100/60">{sub}</div>}
    </div>
  )
}

const EVENT = { problem: 'started', recovery: 'cleared', info: 'notice' } as const

/** Whether the alert's messages went out, per channel, and where it would go now. */
function Delivered({ p }: { p: Page }) {
  const verdict = deliveryVerdict(p)
  const rows = latestDeliveries(p.deliveries)
  const VIcon = verdict.tone === 'good' ? CircleCheck : verdict.tone === 'bad' ? CircleX : verdict.tone === 'warn' ? BellOff : Send
  return (
    <section aria-labelledby="alert-sent" className="space-y-2">
      <h2 id="alert-sent" className="font-display text-lg font-bold text-white">
        Notifications
      </h2>
      <div
        className={cx(
          'flex items-start gap-2 rounded-md p-3 text-sm ring-1',
          verdict.tone === 'good' ? 'bg-emerald-400/[0.06] text-emerald-100 ring-emerald-400/25' : verdict.tone === 'bad' ? 'bg-red-400/[0.06] text-red-100 ring-red-400/25' : verdict.tone === 'warn' ? 'bg-amber-400/[0.06] text-amber-100 ring-amber-400/25' : 'bg-white/[0.03] text-ink-100/75 ring-white/10',
        )}
      >
        <VIcon className="mt-0.5 size-4 shrink-0" aria-hidden />
        <span>{verdict.text}</span>
      </div>
      {rows.length > 0 && (
        <Card className="divide-y divide-white/[0.05] text-sm">
          {rows.map((d) => (
            <DeliveryRow key={`${d.channel}${d.event}`} d={d} />
          ))}
        </Card>
      )}
      {p.channels && p.channels.length > 0 && (
        <details className="rounded-md bg-white/[0.03] ring-1 ring-white/10" open={!p.recorded}>
          <summary className="cursor-pointer px-4 py-2.5 text-xs text-ink-100/70">Where this alert goes now</summary>
          <ul className="divide-y divide-white/[0.05] text-sm">
            {p.channels.map((c) => (
              <li key={c.name} className="flex items-start gap-2 px-4 py-2.5">
                {c.reaches ? <CircleCheck className="mt-0.5 size-4 shrink-0 text-emerald-300" /> : <BellOff className="mt-0.5 size-4 shrink-0 text-amber-300" />}
                <span className="min-w-0 flex-1">
                  <span className="text-white">{c.name}</span> <span className="text-ink-100/50">· {kindInfo(c.kind).label}</span>
                  {!c.reaches && c.why && <span className="block text-xs text-amber-200/80">Skipped: {c.why}.</span>}
                </span>
              </li>
            ))}
          </ul>
          <div className="px-4 pb-3">
            <Link to="/settings" hash="alerts" className="text-xs text-lime-300 hover:text-lime-200">
              Change channels and levels →
            </Link>
          </div>
        </details>
      )}
    </section>
  )
}

function DeliveryRow({ d }: { d: Delivery }) {
  const Icon = d.outcome === 'sent' ? CircleCheck : d.outcome === 'failed' ? CircleX : BellOff
  return (
    <div className="flex items-start gap-2 px-4 py-2.5">
      <Icon className={cx('mt-0.5 size-4 shrink-0', d.outcome === 'sent' ? 'text-emerald-300' : d.outcome === 'failed' ? 'text-red-300' : 'text-amber-300')} aria-hidden />
      <div className="min-w-0 flex-1">
        <div>
          <span className="text-white">{d.channel}</span> <span className="text-ink-100/50">· {kindInfo(d.kind).label}</span>
        </div>
        <div className="text-xs text-ink-100/60">
          {d.outcome === 'sent' ? 'Sent' : d.outcome === 'failed' ? 'Failed' : 'Skipped'} ({EVENT[d.event]}) <span title={new Date(d.at).toLocaleString()}>{timeAgo(d.at)}</span>
          {d.reason && <span className="block break-words text-ink-100/70">{d.reason}</span>}
        </div>
      </div>
    </div>
  )
}
