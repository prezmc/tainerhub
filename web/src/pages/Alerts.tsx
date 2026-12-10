import { useEffect, useState, type ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronRight, CircleCheck, Info, Settings, TriangleAlert, X } from 'lucide-react'
import { api, can, errorText, timeAgo } from '../api'
import { LEVELS, atLeast, incidentMeta, levelInfo, ruleLabel, sortIncidents, type Incident, type Level } from '../alerts'
import { loadPref, savePref, useOpenAlerts } from '../fleet'
import { hubAdmin } from '../hostscope'
import { Badge, Button, Card, EmptyState, ErrorNote, PageHeader, cx, useToast } from '../ui'
import { useMe } from './AppLayout'

const DISMISSABLE = new Set(['updateFailed', 'moveFailed', 'deployFailed', 'manualUpdateFailed'])

/** Problems TainerHub noticed, open ones first, and what happened earlier. */
export function AlertsPage() {
  const me = useMe()
  const qc = useQueryClient()
  const toast = useToast()
  const open = useOpenAlerts()
  const list = useQuery({ queryKey: ['incidents'], queryFn: () => api<Incident[]>('/api/incidents?limit=200'), refetchInterval: 60000 })
  // The live stream says when open problems change: reload the full list then.
  const openKey = open.map((i) => `${i.id}:${i.updatedAt}`).join(',')
  useEffect(() => {
    qc.invalidateQueries({ queryKey: ['incidents'] })
  }, [openKey, qc])
  const dismiss = useMutation({
    mutationFn: (id: number) => api(`/api/incidents/${id}/dismiss`, { method: 'POST' }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['incidents'] })
      toast('good', 'Dismissed')
    },
    onError: (e) => toast('bad', errorText(e)),
  })

  // Earlier ones can be many notices of what people did: show from a level up.
  const [min, setMin] = useState<Level>(() => loadPref('th.alertlevel', ['info', 'warning', 'error', 'critical'] as const, 'info'))
  const all = sortIncidents(list.data ?? [])
  const current = all.filter((i) => !i.resolvedAt)
  const earlier = all.filter((i) => i.resolvedAt && atLeast(i.level, min))
  const admin = can(me.user, 'admin')

  return (
    <div>
      <PageHeader title="Alerts" subtitle="Problems TainerHub noticed on your hosts, and what happened earlier">
        {hubAdmin(me.user) && (
          <Link to="/settings" hash="alerts">
            <Button icon={Settings}>Rules and where alerts go</Button>
          </Link>
        )}
      </PageHeader>
      <ErrorNote error={list.isError ? errorText(list.error) : null} />
      {list.isPending && <p className="text-sm text-ink-100/60">Loading…</p>}
      {list.data && current.length === 0 && (
        <EmptyState icon={CircleCheck} title="Nothing wrong right now">
          TainerHub watches for hosts going offline, disks filling up, containers that keep restarting, stop unexpectedly or fail their health check, fast-growing storage, failed updates, deploys and moves, and security changes.
          {hubAdmin(me.user) ? ' Choose where alerts are sent under Settings.' : ''}
        </EmptyState>
      )}
      {current.length > 0 && (
        <section aria-labelledby="open-alerts" className="space-y-2">
          <h2 id="open-alerts" className="mb-2 font-display text-lg font-bold text-white">
            Open now <span className="text-ink-100/50">({current.length})</span>
          </h2>
          {current.map((i) => (
            <Row key={i.id} i={i}>
              {DISMISSABLE.has(i.rule) && admin && (
                <Button icon={X} loading={dismiss.isPending && dismiss.variables === i.id} onClick={() => dismiss.mutate(i.id)}>
                  Dismiss
                </Button>
              )}
            </Row>
          ))}
        </section>
      )}
      {all.some((i) => i.resolvedAt) && (
        <section aria-labelledby="earlier-alerts" className="mt-8">
          <div className="mb-2 flex flex-wrap items-center gap-3">
            <h2 id="earlier-alerts" className="flex-1 font-display text-lg font-bold text-white">
              Earlier
            </h2>
            <label className="flex items-center gap-2 text-xs text-ink-100/60">
              Show
              <select
                value={min}
                onChange={(e) => {
                  setMin(e.target.value as Level)
                  savePref('th.alertlevel', e.target.value)
                }}
                className="rounded-[3px] bg-white/[0.04] px-2 py-1 text-xs text-white ring-1 ring-inset ring-white/15 outline-none focus:ring-2 focus:ring-lime-500/70"
              >
                {LEVELS.map((l) => (
                  <option key={l.level} value={l.level} className="bg-ink-900">
                    {l.level === 'info' ? 'Everything' : l.level === 'critical' ? 'Critical only' : `${l.label} and above`}
                  </option>
                ))}
              </select>
            </label>
          </div>
          {earlier.length === 0 ? (
            <p className="text-sm text-ink-100/50">Nothing at this level.</p>
          ) : (
            <Card className="divide-y divide-white/[0.05]">
              {earlier.map((i) => (
                <Row key={i.id} i={i} flat />
              ))}
            </Card>
          )}
          <p className="mt-2 text-xs text-ink-100/50">Kept for 90 days.</p>
        </section>
      )}
    </div>
  )
}

function Row({ i, flat, children }: { i: Incident; flat?: boolean; children?: ReactNode }) {
  const openNow = !i.resolvedAt
  const Icon = i.severity === 'info' ? Info : openNow ? TriangleAlert : CircleCheck
  return (
    <div className={cx('relative flex items-start gap-3 p-4 transition hover:bg-white/[0.03]', !flat && 'rounded-md bg-amber-400/[0.06] ring-1 ring-amber-400/25 hover:bg-amber-400/[0.09]')}>
      <Icon className={cx('mt-0.5 size-4 shrink-0', i.severity === 'info' ? 'text-sky-300' : openNow ? 'text-amber-300' : 'text-emerald-300')} aria-hidden />
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          {/* The whole card opens the alert's page; buttons beside it sit above the link. */}
          <Link to="/alerts/$incidentId" params={{ incidentId: String(i.id) }} className={cx('font-semibold after:absolute after:inset-0 after:content-[""] hover:underline', openNow ? 'text-white' : 'text-ink-50')}>
            {i.title}
          </Link>
          <Badge tone={levelInfo(i.level).tone}>{levelInfo(i.level).label}</Badge>
          <Badge tone={openNow ? 'warn' : 'idle'}>{openNow ? ruleLabel(i.rule) : i.severity === 'info' ? ruleLabel(i.rule) : 'cleared'}</Badge>
        </div>
        {i.detail && <p className="mt-1 break-words text-sm text-ink-100/70">{i.detail}</p>}
        <p className="mt-1 text-xs text-ink-100/50">
          <span title={new Date(i.openedAt).toLocaleString()}>
            {openNow ? 'Started ' : ''}
            {timeAgo(i.openedAt)}
          </span>
          {incidentMeta(i) && ` · ${incidentMeta(i)}`}
        </p>
      </div>
      {children && <div className="relative z-10 shrink-0">{children}</div>}
      <ChevronRight className="mt-0.5 size-4 shrink-0 self-center text-ink-100/40" aria-hidden />
    </div>
  )
}

