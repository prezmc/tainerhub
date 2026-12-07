import { useEffect, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, Eraser, Play, Save, Server, Timer } from 'lucide-react'
import { api, can, errorText, needsReauth, timeAgo } from './api'
import { WEEK } from './autoupdates'
import { Switch } from './autoupdatesui'
import {
  freedText,
  hostLineText,
  outcomeText,
  outcomeTone,
  pruneProblem,
  pruneResources,
  resourceLabel,
  runSummary,
  scheduleText,
  type AutoPrune,
  type HostAutoPrune,
  type PruneSettings,
  type PruneStep,
  type PruneWindow,
} from './autoprune'
import { useHostsQuery } from './fleet'
import { hubAdmin, toggleHost } from './hostscope'
import { Badge, Button, Card, ErrorNote, Input, StatusDot, cx, useConfirm, useToast } from './ui'
import { useMe } from './pages/AppLayout'

/** Settings, the last run (admins with every host). Polls quickly while a run is going. */
function useAutoPrune() {
  return useQuery({
    queryKey: ['auto-prune'],
    queryFn: () => api<AutoPrune>('/api/auto-prune'),
    refetchInterval: (q) => (q.state.data?.run?.running ? 3000 : 60000),
  })
}

const durations = [30, 60, 90, 120, 180, 240]

function Check({ checked, onChange, title, help, danger }: { checked: boolean; onChange: (on: boolean) => void; title: string; help: string; danger?: boolean }) {
  return (
    <label className="flex cursor-pointer items-start gap-2.5 text-sm">
      <input type="checkbox" className={cx('mt-0.5', danger ? 'accent-rose-400' : 'accent-lime-400')} checked={checked} onChange={(e) => onChange(e.target.checked)} />
      <span>
        <span className={cx('block', danger ? 'text-rose-200' : 'text-white')}>{title}</span>
        <span className="block text-xs text-ink-100/55">{help}</span>
      </span>
    </label>
  )
}

/** Settings → Automatic prune: on/off, schedule, hosts, what to prune, Run now and the last run. */
export function AutoPruneCard() {
  const qc = useQueryClient()
  const toast = useToast()
  const confirm = useConfirm()
  const q = useAutoPrune()
  const hostsQ = useHostsQuery()
  const hosts = hostsQ.data ?? []
  const [draft, setDraft] = useState<PruneSettings | null>(null)
  const [error, setError] = useState<string | null>(null)
  const saved = q.data?.window.settings
  const form = draft ?? saved
  const browserZone = Intl.DateTimeFormat().resolvedOptions().timeZone

  const save = useMutation({
    mutationFn: (s: PruneSettings) => api<PruneWindow>('/api/auto-prune/settings', { method: 'PUT', body: s }),
    onSuccess: (w) => {
      toast('good', w.settings.enabled ? `Saved: automatic prune ${scheduleText(w)}` : 'Saved: automatic prune is off')
      setDraft(null)
      setError(null)
      qc.invalidateQueries({ queryKey: ['auto-prune'] })
      qc.invalidateQueries({ queryKey: ['host-auto-prune'] })
    },
    onError: (e) => setError(needsReauth(e) ? 'Sign in again, then save once more.' : errorText(e)),
  })
  const runNow = useMutation({
    mutationFn: () => api<{ runId: string }>('/api/auto-prune/run', { method: 'POST', body: {} }),
    onSuccess: () => {
      toast('good', 'Automatic prune is running now')
      qc.invalidateQueries({ queryKey: ['auto-prune'] })
    },
    onError: (e) => !needsReauth(e) && toast('bad', errorText(e)),
  })

  const set = (patch: Partial<PruneSettings>) => form && setDraft({ ...form, ...patch })
  const run = q.data?.run
  const loaded = !!q.data
  useEffect(() => {
    if (loaded && window.location.hash === '#auto-prune') document.getElementById('auto-prune')?.scrollIntoView({ block: 'start' })
  }, [loaded])
  const problem = form ? pruneProblem(form) : null

  // Turning volumes on asks first: pruning them deletes data.
  const setVolumes = async (on: boolean) => {
    if (on) {
      const ok = await confirm({
        title: 'Prune unused anonymous volumes automatically?',
        body: (
          <>
            On every run, each picked host loses the unnamed volumes no container uses right now, <b>with the data in them</b>. A container that was removed
            but meant to come back loses its data. Named volumes and network shares stay.
          </>
        ),
        confirm: 'Turn on',
        danger: true,
        ack: 'I understand the data in those volumes is deleted for good.',
      })
      if (!ok) return
    }
    set({ volumes: on })
  }

  const runConfirm = async () => {
    if (!saved) return
    const ok = await confirm({
      title: 'Run automatic prune now?',
      body: (
        <>
          Removes {resourceLabelList(saved)} on {saved.allHosts ? 'every host' : `${saved.hosts.length} ${saved.hosts.length === 1 ? 'host' : 'hosts'}`}, with the saved settings
          {draft ? ' (not the unsaved changes)' : ''}.{saved.volumes && <b> Data in unused anonymous volumes is deleted.</b>}
        </>
      ),
      confirm: 'Prune now',
      danger: true,
    })
    if (ok) runNow.mutate()
  }

  return (
    <Card className="px-5 py-4">
      <div id="auto-prune" className="mb-3 flex flex-wrap items-center gap-3 scroll-mt-24">
        <Eraser className="size-5 text-lime-300" />
        <div className="min-w-0 flex-1">
          <h2 className="font-display text-lg font-semibold text-white">Automatic prune</h2>
          <p className="text-sm text-ink-100/60">
            Runs the Resources page's prunes on a schedule. Images kept for a stack's rollback, network shares and anything a container uses are never
            removed. A host is skipped while a job runs there, and the run waits for automatic updates to finish.
          </p>
        </div>
        <Button icon={Play} loading={runNow.isPending} disabled={!!run?.running || !saved || !!pruneProblem(saved)} onClick={runConfirm} title="Prune now with the saved settings">
          {run?.running ? 'Running…' : 'Run now'}
        </Button>
      </div>
      <ErrorNote error={q.error ? errorText(q.error) : null} />
      {form && q.data && (
        <form
          className="space-y-4"
          onSubmit={(e) => {
            e.preventDefault()
            setError(null)
            if (problem) return setError(problem)
            save.mutate(form)
          }}
        >
          <label className="flex items-center gap-3 text-sm">
            <Switch on={form.enabled} onChange={(enabled) => set({ enabled })} label="Prune automatically on a schedule" />
            <span className="text-white">{form.enabled ? 'On: runs on the schedule below' : 'Off: no scheduled runs (Run now still works)'}</span>
          </label>

          <div>
            <span className="mb-1.5 block text-sm font-medium text-ink-100/80">Days</span>
            <div className="flex flex-wrap gap-1.5">
              {WEEK.map((d) => {
                const active = form.days.includes(d)
                return (
                  <button
                    key={d}
                    type="button"
                    aria-pressed={active}
                    onClick={() => set({ days: active ? form.days.filter((x) => x !== d) : [...form.days, d] })}
                    className={cx(
                      'rounded-[2px] px-2.5 py-1 font-mono text-xs uppercase ring-1 ring-inset transition',
                      active ? 'bg-lime-400/15 text-lime-200 ring-lime-400/40' : 'text-ink-100/50 ring-white/12 hover:text-white',
                    )}
                  >
                    {d}
                  </button>
                )
              })}
            </div>
          </div>
          <div className="grid gap-4 sm:grid-cols-3">
            <Input label="Start time" type="time" value={form.time} onChange={(e) => set({ time: e.target.value })} required />
            <Input
              label="Time zone"
              value={form.timeZone}
              placeholder={q.data.window.zone}
              onChange={(e) => set({ timeZone: e.target.value })}
              hint={form.timeZone ? undefined : "Empty: the hub's local time"}
            />
            <label className="block">
              <span className="mb-1.5 block text-sm font-medium text-ink-100/80">Stop starting hosts after</span>
              <select
                value={form.maxMinutes}
                onChange={(e) => set({ maxMinutes: Number(e.target.value) })}
                className="w-full rounded-[2px] bg-ink-950/70 px-3 py-2 text-sm text-white ring-1 ring-inset ring-white/12 outline-none focus:ring-lime-400/60"
              >
                {[...new Set([...durations, form.maxMinutes])]
                  .sort((a, b) => a - b)
                  .map((m) => (
                    <option key={m} value={m}>
                      {m % 60 === 0 ? `${m / 60} hour${m === 60 ? '' : 's'}` : `${m} minutes`}
                    </option>
                  ))}
              </select>
            </label>
          </div>
          {browserZone && form.timeZone !== browserZone && (
            <button type="button" className="text-xs text-lime-300 hover:text-lime-200" onClick={() => set({ timeZone: browserZone })}>
              Use my time zone ({browserZone})
            </button>
          )}

          <fieldset className="space-y-2">
            <legend className="mb-1.5 text-sm font-medium text-ink-100/80">Hosts</legend>
            <div className="flex flex-wrap gap-4 text-sm">
              <label className="flex items-center gap-2">
                <input type="radio" name="prune-hosts" className="accent-lime-400" checked={form.allHosts} onChange={() => set({ allHosts: true })} />
                <span className="text-white">All hosts</span>
                <span className="text-xs text-ink-100/50">including hosts added later</span>
              </label>
              <label className="flex items-center gap-2">
                <input type="radio" name="prune-hosts" className="accent-lime-400" checked={!form.allHosts} onChange={() => set({ allHosts: false })} />
                <span className="text-white">Only some hosts</span>
              </label>
            </div>
            {!form.allHosts && (
              <div className="max-h-56 space-y-1 overflow-y-auto rounded-[3px] p-1.5 ring-1 ring-inset ring-line">
                {hosts.length === 0 && <p className="p-2 text-xs text-ink-100/50">No hosts yet.</p>}
                {hosts.map((h) => (
                  <label key={h.id} className="flex cursor-pointer items-center gap-2.5 rounded-[2px] px-2 py-1.5 text-sm hover:bg-white/[0.04]">
                    <input type="checkbox" checked={form.hosts.includes(h.id)} onChange={() => set({ hosts: toggleHost(form.hosts, h.id) })} className="accent-lime-400" />
                    <Server className="size-3.5 shrink-0 text-ink-100/40" />
                    <span className="min-w-0 flex-1 truncate text-white">{h.name}</span>
                    <StatusDot tone={h.online ? 'good' : 'idle'} />
                  </label>
                ))}
              </div>
            )}
          </fieldset>

          <fieldset className="space-y-2.5">
            <legend className="mb-1.5 text-sm font-medium text-ink-100/80">What to prune</legend>
            <div className="flex flex-wrap items-center gap-3 text-sm">
              <span className="text-white">Images:</span>
              {(
                [
                  ['', 'leave them'],
                  ['dangling', 'dangling only'],
                  ['unused', 'all unused'],
                ] as const
              ).map(([v, label]) => (
                <label key={v} className="flex items-center gap-1.5">
                  <input type="radio" name="prune-images" className="accent-lime-400" checked={form.images === v} onChange={() => set({ images: v })} />
                  <span className="text-ink-100/85">{label}</span>
                </label>
              ))}
            </div>
            <p className="-mt-1 text-xs text-ink-100/55">
              Dangling: untagged leftovers from rebuilds and newer pulls. All unused: every image no container uses (pulled again when needed). Images kept
              for a stack's rollback always stay.
            </p>
            <Check checked={form.buildCache} onChange={(buildCache) => set({ buildCache })} title="Build cache" help="Layers docker build keeps to speed up the next build." />
            <Check checked={form.networks} onChange={(networks) => set({ networks })} title="Unused networks" help="Networks no container is attached to. Docker's built-in ones stay." />
            <div className="flex flex-wrap items-start gap-3">
              <Check
                checked={form.stoppedContainers}
                onChange={(stoppedContainers) => set({ stoppedContainers })}
                title="Stopped containers"
                help="Standalone containers stopped longer than this. Containers of a stack and TainerHub's own stay; their volumes stay too. Needs an up-to-date agent."
              />
              {form.stoppedContainers && (
                <label className="flex items-center gap-2 text-sm text-ink-100/80">
                  older than
                  <input
                    type="number"
                    min={1}
                    max={3650}
                    value={form.stoppedDays || ''}
                    onChange={(e) => set({ stoppedDays: Number(e.target.value) })}
                    className="w-20 rounded-[2px] bg-ink-950/70 px-2 py-1 text-sm text-white ring-1 ring-inset ring-white/12 outline-none focus:ring-lime-400/60"
                  />
                  days
                </label>
              )}
            </div>
            <div className={cx('rounded-[3px] p-2.5 ring-1 ring-inset', form.volumes ? 'bg-rose-500/[0.06] ring-rose-400/40' : 'ring-line')}>
              <Check
                danger
                checked={form.volumes}
                onChange={setVolumes}
                title="Unused anonymous volumes (deletes data)"
                help="Unnamed volumes no container uses. The data in them is deleted for good. Named volumes and network shares stay. Off by default."
              />
            </div>
          </fieldset>

          <ErrorNote error={error} />
          <div className="flex flex-wrap items-center gap-3">
            <Button variant="primary" icon={Save} loading={save.isPending} disabled={!draft}>
              Save
            </Button>
            {draft && (
              <Button type="button" variant="ghost" onClick={() => setDraft(null)}>
                Discard
              </Button>
            )}
            <span className="text-sm text-ink-100/55">
              <Timer className="mr-1 inline size-3.5" />
              {saved?.enabled ? <>Next run {q.data.window.nextText ?? '–'}</> : 'Off'}
            </span>
          </div>
        </form>
      )}

      <div className="mt-5 border-t border-line pt-4">
        <div className="mb-2 flex flex-wrap items-baseline gap-2">
          <h3 className="font-semibold text-white">Last run</h3>
          {run && (
            <span className="text-xs text-ink-100/50">
              {run.running ? 'running since' : ''} {timeAgo(run.startedAt)} ({run.trigger === 'manual' ? `Run now${run.startedBy ? ` by ${run.startedBy}` : ''}` : 'scheduled'}): {runSummary(run)}
            </span>
          )}
        </div>
        <ErrorNote error={run?.error} />
        {!run ? (
          <p className="text-sm text-ink-100/50">Not run yet. Every run is also in the Audit log.</p>
        ) : run.hosts.length === 0 ? (
          <p className="text-sm text-ink-100/50">{run.running ? 'Pruning…' : 'No hosts were picked.'}</p>
        ) : (
          <ul className="divide-y divide-line rounded-[3px] ring-1 ring-line">
            {run.hosts.map((o) => (
              <li key={o.hostId} className="px-3 py-2 text-sm">
                <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                  <span className="font-mono text-[13px] text-white">{o.host}</span>
                  <Badge tone={outcomeTone(o.result)} className="ml-auto">
                    {o.result === 'ok' ? `freed ${freedText(o.freed)}` : o.result}
                  </Badge>
                  <span className="text-xs text-ink-100/40">{timeAgo(o.at)}</span>
                </div>
                <div className={cx('mt-0.5 text-xs', o.result === 'failed' ? 'text-rose-200' : 'text-ink-100/55')}>
                  {o.result === 'ok' ? stepsText(o.steps) : outcomeText(o)}
                </div>
              </li>
            ))}
          </ul>
        )}
      </div>
    </Card>
  )
}

function resourceLabelList(s: PruneSettings): string {
  const names = pruneResources(s).map((r) => resourceLabel(r, s))
  return names.length > 1 ? `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}` : (names[0] ?? 'nothing')
}

/** "3 images (1.2 GB), 1 network". */
function stepsText(steps: PruneStep[] | undefined): string {
  if (!steps?.length) return 'nothing to remove'
  return steps
    .map((s) => `${resourceLabel(s.resource)}: ${s.deleted} removed${s.reclaimed ? ` (${freedText(s.reclaimed)})` : ''}${s.kept?.length ? `, ${s.kept.length} kept` : ''}`)
    .join(' · ')
}

/**
 * Resources page: whether automatic prune covers a host, when it runs
 * next and how its last run went there (operators and up).
 */
export function HostAutoPrune({ hostId }: { hostId: string }) {
  const me = useMe()
  const q = useQuery({
    queryKey: ['host-auto-prune', hostId],
    queryFn: () => api<HostAutoPrune>(`/api/hosts/${hostId}/auto-prune`),
    enabled: can(me.user, 'operator'),
    refetchInterval: (x) => (x.state.data?.running ? 5000 : 120000),
  })
  const h = q.data
  const line = h ? hostLineText(h) : null
  const admin = hubAdmin(me.user)
  if (!h || (!line && !admin)) return null
  return (
    <p className="mb-4 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-ink-100/60">
      <Eraser className="size-3.5 text-lime-300" />
      <span>{line ?? 'Automatic prune: not on for this host'}</span>
      {h.last && (
        <span className={h.last.result === 'failed' ? 'text-rose-200' : ''}>
          · last run {timeAgo(h.last.at)}: {outcomeText(h.last)}
        </span>
      )}
      {h.included && h.resources.includes('volumes') && (
        <span className="flex items-center gap-1 text-amber-200">
          <AlertTriangle className="size-3.5" /> includes anonymous volumes
        </span>
      )}
      {admin && (
        <Link to="/settings" hash="auto-prune" className="text-lime-300 underline-offset-2 hover:underline">
          Settings
        </Link>
      )}
    </p>
  )
}
