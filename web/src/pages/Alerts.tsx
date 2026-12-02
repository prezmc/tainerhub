import { useEffect, type ReactNode } from 'react'
import { Link } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { CircleCheck, Info, Settings, TriangleAlert, X } from 'lucide-react'
import { api, can, errorText, timeAgo } from '../api'
import { incidentMeta, ruleLabel, sortIncidents, type Incident } from '../alerts'
import { useOpenAlerts } from '../fleet'
import { hubAdmin } from '../hostscope'
import { Badge, Button, Card, EmptyState, ErrorNote, PageHeader, cx, useToast } from '../ui'
import { useMe } from './AppLayout'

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

  const all = sortIncidents(list.data ?? [])
  const current = all.filter((i) => !i.resolvedAt)
  const earlier = all.filter((i) => i.resolvedAt)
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
          TainerHub watches for hosts going offline, disks filling up, containers that keep restarting, stop unexpectedly or fail their health check, fast-growing storage and failed updates.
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
              {(i.rule === 'updateFailed' || i.rule === 'moveFailed') && admin && (
                <Button icon={X} loading={dismiss.isPending && dismiss.variables === i.id} onClick={() => dismiss.mutate(i.id)}>
                  Dismiss
                </Button>
              )}
            </Row>
          ))}
        </section>
      )}
      {earlier.length > 0 && (
        <section aria-labelledby="earlier-alerts" className="mt-8">
          <h2 id="earlier-alerts" className="mb-2 font-display text-lg font-bold text-white">
            Earlier
          </h2>
          <Card className="divide-y divide-white/[0.05]">
            {earlier.map((i) => (
              <Row key={i.id} i={i} flat />
            ))}
          </Card>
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
    <div className={cx('flex items-start gap-3 p-4', !flat && 'rounded-md bg-amber-400/[0.06] ring-1 ring-amber-400/25')}>
      <Icon className={cx('mt-0.5 size-4 shrink-0', i.severity === 'info' ? 'text-sky-300' : openNow ? 'text-amber-300' : 'text-emerald-300')} aria-hidden />
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span className={cx('font-semibold', openNow ? 'text-white' : 'text-ink-50')}>{i.title}</span>
          <Badge tone={i.severity === 'info' ? 'info' : openNow ? 'warn' : 'idle'}>{openNow ? ruleLabel(i.rule) : i.severity === 'info' ? 'notice' : 'cleared'}</Badge>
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
      {children && <div className="shrink-0">{children}</div>}
    </div>
  )
}

