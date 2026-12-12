import { useEffect, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowUpCircle, CircleStop, LoaderCircle, TriangleAlert, X } from 'lucide-react'
import { api, errorText } from '../api'
import { Badge, Button, ErrorNote, Modal, cx, useToast } from '../ui'
import { rollCandidates, rollSummary, showRoll, stateBadge, type DockerRoll } from '../dockerroll'

const DISMISSED = 'th.dockerRollDismissed'

type Host = { id: string; name: string; online: boolean; docker: string; dockerStatus?: string; dockerCandidate?: string; hubHost?: boolean }

/** The hub's Docker rollout: polled quickly while one runs. */
export function useDockerRoll() {
  return useQuery({
    queryKey: ['docker-rollout'],
    queryFn: () => api<DockerRoll | null>('/api/docker/rollout'),
    refetchInterval: (q) => (q.state.data?.running ? 3000 : false),
  })
}

/**
 * "Update all, one at a time": picks the servers and asks for the same
 * explicit OK as updating one, since every container on each restarts.
 */
export function DockerRollDialog({ hosts, onClose }: { hosts: Host[]; onClose: () => void }) {
  const qc = useQueryClient()
  const toast = useToast()
  const { offer, left } = rollCandidates(hosts)
  const [picked, setPicked] = useState<Set<string>>(() => new Set(offer.map((h) => h.id)))
  const [ok, setOk] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const chosen = offer.filter((h) => picked.has(h.id))
  const hub = chosen.find((h) => h.hubHost)

  const start = async () => {
    setBusy(true)
    setError(null)
    try {
      await api('/api/docker/rollout', { method: 'POST', body: { hosts: chosen.map((h) => h.id), confirm: chosen.length } })
      localStorage.removeItem(DISMISSED)
      await qc.invalidateQueries({ queryKey: ['docker-rollout'] })
      toast('good', `Updating Docker on ${chosen.length} ${chosen.length === 1 ? 'server' : 'servers'}, one at a time`)
      onClose()
    } catch (e) {
      setError(errorText(e))
      setBusy(false)
    }
  }

  return (
    <Modal open onClose={busy ? () => {} : onClose} title="Update Docker on all servers, one at a time" wide>
      <div className="space-y-4 text-sm text-ink-100/80">
        {offer.length === 0 ? (
          <p>Every online server is up to date, or needs its Docker repository fixed first.</p>
        ) : (
          <>
            <p>
              TainerHub updates one server, waits until its Docker is back on the new version and its containers are running again, then moves on to the next. Each server is
              checked first: one whose package repository has nothing newer is left alone.
            </p>
            <ul className="divide-y divide-line rounded-[3px] ring-1 ring-line">
              {offer.map((h, i) => (
                <li key={h.id}>
                  <label className="flex cursor-pointer items-center gap-3 px-3 py-2">
                    <input
                      type="checkbox"
                      checked={picked.has(h.id)}
                      onChange={(e) =>
                        setPicked((p) => {
                          const n = new Set(p)
                          if (e.target.checked) n.add(h.id)
                          else n.delete(h.id)
                          return n
                        })
                      }
                      className="accent-lime-400"
                    />
                    <span className="mono w-5 text-right text-xs text-ink-100/40">{i + 1}</span>
                    <span className="font-semibold text-white">{h.name}</span>
                    <span className="mono text-xs text-ink-100/60">Docker {h.docker}</span>
                    {h.dockerStatus === 'available' && h.dockerCandidate && <span className="mono text-xs text-lime-200">→ {h.dockerCandidate}</span>}
                    {h.hubHost && <span className="text-xs text-amber-200">runs TainerHub: goes last</span>}
                  </label>
                </li>
              ))}
            </ul>
            {left.length > 0 && (
              <p className="text-xs text-ink-100/50">
                Not included: {left.map((l) => `${l.host.name} (${l.why})`).join('; ')}.
              </p>
            )}
            <div className="space-y-2 rounded-[3px] border-l-4 border-rose-400 bg-rose-500/[0.08] p-3 ring-1 ring-inset ring-rose-400/25">
              <div className="flex items-center gap-2 font-semibold text-rose-200">
                <TriangleAlert className="size-4" /> What happens
              </div>
              <ul className="list-disc space-y-1 pl-5">
                <li>
                  On each server in turn, Docker restarts: <strong className="text-white">every container there stops and starts again</strong>, usually within a minute. The other
                  servers keep running meanwhile.
                </li>
                <li>Containers without a restart policy (restart: no) stay stopped until you start them; the results list any that didn't come back.</li>
                <li>If a server's update fails, or it isn't back within 10 minutes, TainerHub stops there and leaves the rest alone.</li>
                {hub && (
                  <li>
                    <strong className="text-white">{hub.name} runs TainerHub itself</strong>, so it goes last and TainerHub is unavailable for a minute or two then.
                  </li>
                )}
                <li>It carries on if you close this page. You can stop it after the server it's on.</li>
              </ul>
            </div>
            <label className="flex items-start gap-2">
              <input type="checkbox" checked={ok} onChange={(e) => setOk(e.target.checked)} className="mt-0.5 accent-rose-500" />
              <span>I understand every container on these servers restarts, one server at a time.</span>
            </label>
          </>
        )}
        {error && <ErrorNote error={error} />}
        <div className="flex justify-end gap-2">
          <Button variant="ghost" onClick={onClose} disabled={busy}>
            Cancel
          </Button>
          {offer.length > 0 && (
            <Button variant="danger" icon={ArrowUpCircle} loading={busy} disabled={busy || !ok || chosen.length === 0} onClick={start}>
              Update Docker on {chosen.length} {chosen.length === 1 ? 'server' : 'servers'}
            </Button>
          )}
        </div>
      </div>
    </Modal>
  )
}

/** Progress while it runs, and how it went until dismissed. */
export function DockerRollPanel() {
  const qc = useQueryClient()
  const toast = useToast()
  const q = useDockerRoll()
  const [dismissed, setDismissed] = useState(() => localStorage.getItem(DISMISSED))
  const [stopping, setStopping] = useState(false)
  const run = q.data
  // When it finishes, the hosts' Docker versions have changed.
  const was = useRef(false)
  useEffect(() => {
    if (was.current && run && !run.running) qc.invalidateQueries({ queryKey: ['updates'] })
    was.current = !!run?.running
  }, [run, qc])
  if (!showRoll(run, dismissed)) return null

  const stop = async () => {
    setStopping(true)
    try {
      await api('/api/docker/rollout/stop', { method: 'POST' })
      await qc.invalidateQueries({ queryKey: ['docker-rollout'] })
    } catch (e) {
      toast('bad', errorText(e))
    } finally {
      setStopping(false)
    }
  }

  return (
    <div className={cx('mb-3 rounded-[3px] p-3 ring-1', run.running ? 'bg-lime-400/[0.04] ring-lime-400/30' : 'bg-black/20 ring-line')} role="status">
      <div className="flex flex-wrap items-center gap-2">
        {run.running && <LoaderCircle className="size-4 animate-spin text-lime-300" />}
        <span className="font-semibold text-white">{run.running ? 'Updating Docker, one server at a time' : 'Docker update, one server at a time'}</span>
        <span className="text-xs text-ink-100/60">{rollSummary(run)}</span>
        <span className="ml-auto" />
        {run.running ? (
          <Button variant="ghost" icon={CircleStop} loading={stopping} disabled={stopping || run.stopping} onClick={stop}>
            {run.stopping ? 'Stopping…' : 'Stop after this server'}
          </Button>
        ) : (
          <Button
            variant="ghost"
            icon={X}
            onClick={() => {
              localStorage.setItem(DISMISSED, run.id)
              setDismissed(run.id)
            }}
          >
            Dismiss
          </Button>
        )}
      </div>
      <ol className="mt-2 space-y-1">
        {run.hosts.map((h) => {
          const b = stateBadge(h, run.running)
          const active = ['checking', 'updating', 'settling'].includes(h.state) && run.running
          return (
            <li key={h.hostId} className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-sm">
              <span className={cx('font-semibold', active ? 'text-lime-200' : 'text-white')}>{h.name}</span>
              <Badge tone={b.tone}>{b.label}</Badge>
              {h.from && (
                <span className="mono text-xs text-ink-100/60">
                  {h.from}
                  {(h.version || (h.to && h.to !== h.from && h.state !== 'current')) && ` → ${h.version || h.to}`}
                </span>
              )}
              {h.reason && <span className={cx('text-xs', h.state === 'failed' ? 'text-rose-200' : 'text-ink-100/55')}>{h.reason}</span>}
              {h.stopped && h.stopped.length > 0 && (
                <span className="text-xs text-amber-200">
                  not running again: {h.stopped.join(', ')}
                </span>
              )}
            </li>
          )
        })}
      </ol>
      {run.stoppedBy && !run.running && <p className="mt-2 text-xs text-ink-100/50">Stopped by {run.stoppedBy}.</p>}
    </div>
  )
}
