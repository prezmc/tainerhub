import { useEffect, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowUpCircle, CircleStop, LoaderCircle, TriangleAlert, X } from 'lucide-react'
import { api, errorText, timeAgo } from '../api'
import { Badge, Button, ErrorNote, Modal, cx, useToast } from '../ui'
import { ACTIVE, osRollCandidates, rollCandidates, rollSummary, showRoll, stateBadge, type Roll, type RollKind } from '../rollout'

const DISMISSED = 'th.rollDismissed'

type Host = {
  id: string
  name: string
  online: boolean
  docker: string
  dockerStatus?: string
  dockerCandidate?: string
  hubHost?: boolean
  os?: {
    packages: unknown[]
    security: number
    can_install: boolean
    refresh_failed?: boolean
    upgrade_running?: boolean
    restarts_docker?: boolean
    manager: string
    systemd: boolean
  }
}

/** The hub's one-at-a-time run (Docker or OS): polled quickly while one runs. */
export function useRoll() {
  return useQuery({
    queryKey: ['rollout'],
    queryFn: () => api<Roll | null>('/api/rollout'),
    refetchInterval: (q) => (q.state.data?.running ? 3000 : false),
  })
}

const what = (kind: RollKind) => (kind === 'os' ? 'OS updates' : 'Docker')

/**
 * "Update all, one at a time": picks the servers and asks for the same
 * explicit OK as updating one, since containers can restart on each.
 */
export function RollDialog({ kind, hosts, onClose }: { kind: RollKind; hosts: Host[]; onClose: () => void }) {
  const qc = useQueryClient()
  const toast = useToast()
  const { offer, left } = kind === 'os' ? osRollCandidates(hosts) : rollCandidates(hosts)
  const [picked, setPicked] = useState<Set<string>>(() => new Set(offer.map((h) => h.id)))
  const [ok, setOk] = useState(false)
  const [stopOnStopped, setStopOnStopped] = useState(true)
  const [reboot, setReboot] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const chosen = offer.filter((h) => picked.has(h.id))
  const hub = chosen.find((h) => h.hubHost)
  const servers = (n: number) => `${n} ${n === 1 ? 'server' : 'servers'}`
  // OS updates restart containers only where they include Docker; a server
  // not checked yet might.
  const restarts = kind === 'docker' || (kind === 'os' && reboot) || chosen.some((h) => !h.os || h.os.restarts_docker)

  const start = async () => {
    setBusy(true)
    setError(null)
    try {
      await api('/api/rollout', { method: 'POST', body: { kind, hosts: chosen.map((h) => h.id), confirm: chosen.length, stopOnStopped, reboot: kind === 'os' && reboot } })
      localStorage.removeItem(DISMISSED)
      await qc.invalidateQueries({ queryKey: ['rollout'] })
      toast('good', `${kind === 'os' ? 'Installing OS updates' : 'Updating Docker'} on ${servers(chosen.length)}, one at a time`)
      onClose()
    } catch (e) {
      setError(errorText(e))
      setBusy(false)
    }
  }

  return (
    <Modal open onClose={busy ? () => {} : onClose} title={kind === 'os' ? 'Install OS updates on all servers, one at a time' : 'Update Docker on all servers, one at a time'} wide>
      <div className="space-y-4 text-sm text-ink-100/80">
        {offer.length === 0 ? (
          <p>
            {kind === 'os'
              ? 'No online server has updates TainerHub can install. Check all to look again.'
              : 'Every online server is up to date, or needs its Docker repository fixed first.'}
          </p>
        ) : (
          <>
            <p>
              {kind === 'os'
                ? "TainerHub installs one server's updates, waits until the install has finished and the containers that were running are running again, then moves on to the next. Each server is checked first: one that's up to date is left alone."
                : 'TainerHub updates one server, waits until its Docker is back on the new version and its containers are running again, then moves on to the next. Each server is checked first: one whose package repository has nothing newer is left alone.'}
            </p>
            <ul className="divide-y divide-line rounded-[3px] ring-1 ring-line">
              {offer.map((h, i) => (
                <li key={h.id}>
                  <label className="flex cursor-pointer flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2">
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
                    {kind === 'docker' ? (
                      <>
                        <span className="mono text-xs text-ink-100/60">Docker {h.docker}</span>
                        {h.dockerStatus === 'available' && h.dockerCandidate && <span className="mono text-xs text-lime-200">→ {h.dockerCandidate}</span>}
                      </>
                    ) : !h.os ? (
                      <span className="text-xs text-ink-100/50">not checked yet</span>
                    ) : (
                      <>
                        <span className="text-xs text-ink-100/60">
                          {h.os.packages.length} update{h.os.packages.length === 1 ? '' : 's'}
                          {h.os.security > 0 && <span className="text-rose-300">, {h.os.security} security</span>}
                        </span>
                        {h.os.restarts_docker && <span className="text-xs text-rose-200">includes Docker: every container restarts</span>}
                      </>
                    )}
                    {h.hubHost && <span className="text-xs text-amber-200">runs TainerHub: goes last</span>}
                  </label>
                </li>
              ))}
            </ul>
            {left.length > 0 && <p className="text-xs text-ink-100/50">Not included: {left.map((l) => `${l.host.name} (${l.why})`).join('; ')}.</p>}
            <div
              className={cx(
                'space-y-2 rounded-[3px] border-l-4 p-3 ring-1 ring-inset',
                restarts ? 'border-rose-400 bg-rose-500/[0.08] ring-rose-400/25' : 'border-amber-400 bg-amber-500/[0.06] ring-amber-400/25',
              )}
            >
              <div className={cx('flex items-center gap-2 font-semibold', restarts ? 'text-rose-200' : 'text-amber-200')}>
                <TriangleAlert className="size-4" /> What happens
              </div>
              <ul className="list-disc space-y-1 pl-5">
                {kind === 'docker' ? (
                  <li>
                    On each server in turn, Docker restarts: <strong className="text-white">every container there stops and starts again</strong>, usually within a minute. The other
                    servers keep running meanwhile.
                  </li>
                ) : (
                  <>
                    <li>Each server installs every pending update from its package manager, in the background; the log is /var/log/tainerhub-os-upgrade.log on the server.</li>
                    <li>
                      Where the updates include Docker or containerd, <strong className="text-white">every container on that server stops and starts again</strong>.
                    </li>
                    {reboot ? (
                      <li>
                        Servers that ask for a reboot afterwards <strong className="text-white">reboot, and every container on them stops</strong> until it's back;
                        TainerHub waits up to 15 minutes for each before moving on. {hub ? `${hub.name} runs TainerHub, so it's only marked: reboot it yourself.` : ''}
                      </li>
                    ) : (
                      <li>Nothing reboots: servers that ask for a reboot afterwards are marked, for you to reboot when it suits.</li>
                    )}
                  </>
                )}
                <li>Containers without a restart policy (restart: no) stay stopped until you start them; the results list any that didn't come back.</li>
                <li>
                  It stops by itself, leaving the rest alone, if a server's update fails or {kind === 'os' ? "its install hasn't finished within 45 minutes" : "it isn't back within 10 minutes"}.
                </li>
                {hub && (
                  <li>
                    <strong className="text-white">{hub.name} runs TainerHub itself</strong>, so it goes last
                    {kind === 'docker' || hub.os?.restarts_docker ? ', and TainerHub is unavailable for a minute or two then' : ''}.
                  </li>
                )}
                <li>It carries on if you close this page. You can stop it after the server it's on.</li>
              </ul>
            </div>
            {kind === 'os' && (
              <label className="flex items-start gap-2">
                <input type="checkbox" checked={reboot} onChange={(e) => setReboot(e.target.checked)} className="mt-0.5 accent-lime-400" />
                <span>
                  Reboot servers that ask for it after their updates
                  <span className="block text-xs text-ink-100/50">A new kernel or C library takes effect only after a reboot. The server running TainerHub is left to you.</span>
                </span>
              </label>
            )}
            <label className="flex items-start gap-2">
              <input type="checkbox" checked={stopOnStopped} onChange={(e) => setStopOnStopped(e.target.checked)} className="mt-0.5 accent-lime-400" />
              <span>
                Also stop if a container that was running isn't running again afterwards
                <span className="block text-xs text-ink-100/50">So you can look at that server before the next one is touched.</span>
              </span>
            </label>
            <label className="flex items-start gap-2">
              <input type="checkbox" checked={ok} onChange={(e) => setOk(e.target.checked)} className="mt-0.5 accent-rose-500" />
              <span>
                {restarts
                  ? kind === 'docker'
                    ? 'I understand every container on these servers restarts, one server at a time.'
                    : reboot
                      ? 'I understand containers stop and start again on servers that reboot or whose updates include Docker, one server at a time.'
                      : 'I understand containers restart on servers whose updates include Docker, one server at a time.'
                  : 'I understand these servers install their updates, one at a time.'}
              </span>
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
              {kind === 'os' ? 'Install updates on' : 'Update Docker on'} {servers(chosen.length)}
            </Button>
          )}
        </div>
      </div>
    </Modal>
  )
}

/** A server as the Updates page last saw it: what the run's report is brought up to date with. */
type LiveHost = { id: string; os?: { reboot_required: boolean; checkedAt: string } }

/**
 * Progress while it runs, and how it went until dismissed; only for runs of
 * this kind. Once it's over, "reboot needed" follows each server's latest
 * check (`live`) rather than how it was when the run got to it, so a server
 * rebooted since doesn't still show it.
 */
export function RollPanel({ kind, live }: { kind: RollKind; live?: LiveHost[] }) {
  const qc = useQueryClient()
  const toast = useToast()
  const q = useRoll()
  const [dismissed, setDismissed] = useState(() => localStorage.getItem(DISMISSED))
  const [stopping, setStopping] = useState(false)
  const run = q.data
  // When it finishes, the hosts' versions and pending updates have changed.
  const was = useRef(false)
  useEffect(() => {
    if (was.current && run && !run.running) qc.invalidateQueries({ queryKey: ['updates'] })
    was.current = !!run?.running
  }, [run, qc])
  if (!showRoll(run, dismissed) || (run.kind ?? 'docker') !== kind) return null

  const stop = async () => {
    setStopping(true)
    try {
      await api('/api/rollout/stop', { method: 'POST' })
      await qc.invalidateQueries({ queryKey: ['rollout'] })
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
        <span className="font-semibold text-white">
          {run.running ? (kind === 'os' ? 'Installing OS updates' : 'Updating Docker') : what(kind)}, one server at a time
        </span>
        <span className="text-xs text-ink-100/60">
          {rollSummary(run)}
          {!run.running && run.finishedAt && <span title={new Date(run.finishedAt).toLocaleString()}>, finished {timeAgo(run.finishedAt)}</span>}
        </span>
        <span className="ml-auto" />
        {run.running ? (
          <Button
            variant="danger"
            icon={CircleStop}
            loading={stopping}
            disabled={stopping || run.stopping}
            title="Finishes the server it's on (stopping partway through an install could leave it broken), then leaves the rest alone"
            onClick={stop}
          >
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
      {run.halted && (
        <p className="mt-2 flex items-start gap-1.5 text-sm text-rose-200">
          <TriangleAlert className="mt-0.5 size-4 shrink-0" />
          <span>Stopped, leaving the rest alone: {run.halted}. Look at that server, then start again for the rest.</span>
        </p>
      )}
      <ol className="mt-2 space-y-1">
        {run.hosts.map((h) => {
          const b = stateBadge(h, run.running, kind)
          const active = ACTIVE.includes(h.state) && run.running
          // The server's own check, if it's newer than the run's look at it.
          const now = live?.find((l) => l.id === h.hostId)?.os
          const since = h.at ?? run.finishedAt
          const fresh = !run.running && now && (!since || new Date(now.checkedAt) >= new Date(since)) ? now : undefined
          const reboot = fresh ? fresh.reboot_required : h.reboot
          return (
            <li key={h.hostId} className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-sm">
              <span className={cx('font-semibold', active ? 'text-lime-200' : 'text-white')}>{h.name}</span>
              <Badge tone={b.tone}>{b.label}</Badge>
              {kind === 'os' && reboot && <Badge tone="warn">reboot needed</Badge>}
              {kind === 'os' && h.reboot && fresh && !fresh.reboot_required && !h.rebooted && <span className="text-xs text-lime-200/80">rebooted since</span>}
              {kind === 'docker' && h.from && (
                <span className="mono text-xs text-ink-100/60">
                  {h.from}
                  {(h.version || (h.to && h.to !== h.from && h.state !== 'current')) && ` → ${h.version || h.to}`}
                </span>
              )}
              {kind === 'os' && !!h.packages && (
                <span className="text-xs text-ink-100/60">
                  {h.packages} package{h.packages === 1 ? '' : 's'}
                  {!!h.security && `, ${h.security} security`}
                  {h.restartsDocker && ', includes Docker'}
                  {h.rebooted && ', rebooted'}
                </span>
              )}
              {h.reason && <span className={cx('text-xs', h.state === 'failed' ? 'text-rose-200' : 'text-ink-100/55')}>{h.reason}</span>}
              {h.stopped && h.stopped.length > 0 && <span className="text-xs text-amber-200">not running again: {h.stopped.join(', ')}</span>}
            </li>
          )
        })}
      </ol>
      {run.stoppedBy && !run.running && <p className="mt-2 text-xs text-ink-100/50">Stopped by {run.stoppedBy}.</p>}
    </div>
  )
}
