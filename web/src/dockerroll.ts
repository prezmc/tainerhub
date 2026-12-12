// Updating Docker Engine on several servers, one at a time: what the
// Updates page shows about it. The hub runs it (see internal/api/dockerroll.go).

export type RollState = 'waiting' | 'checking' | 'updating' | 'settling' | 'done' | 'current' | 'skipped' | 'failed' | 'not started'

export type RollHost = {
  hostId: string
  name: string
  hubHost?: boolean
  state: RollState
  from?: string
  to?: string
  version?: string
  reason?: string
  /** Running before, not running again when the run moved on. */
  stopped?: string[]
  at?: string
}

export type DockerRoll = {
  id: string
  startedBy: string
  startedAt: string
  finishedAt?: string
  running: boolean
  stopping: boolean
  stoppedBy?: string
  hosts: RollHost[]
}

type Candidate = { id: string; name: string; online: boolean; docker: string; dockerStatus?: string; hubHost?: boolean }

/**
 * Servers to offer, in the order they'd go (the hub's own last): online, and
 * not known to be up to date or to have Docker's repository turned off.
 * Each is checked again before it's updated, so one whose repository turns
 * out to have nothing newer is left alone.
 */
export function rollCandidates<T extends Candidate>(hosts: T[]): { offer: T[]; left: { host: T; why: string }[] } {
  const offer: T[] = []
  const left: { host: T; why: string }[] = []
  for (const h of hosts) {
    if (!h.online || !h.docker) continue
    if (h.dockerStatus === 'current') left.push({ host: h, why: 'up to date' })
    else if (h.dockerStatus === 'no-repo') left.push({ host: h, why: "its Docker repository is off: use Check… for the fix" })
    else offer.push(h)
  }
  offer.sort((a, b) => Number(!!a.hubHost) - Number(!!b.hubHost))
  return { offer, left }
}

export type Tone = 'good' | 'warn' | 'bad' | 'info' | 'idle'

export function stateBadge(h: Pick<RollHost, 'state'>, running: boolean): { label: string; tone: Tone } {
  switch (h.state) {
    case 'waiting':
      return { label: running ? 'next' : 'not started', tone: 'idle' }
    case 'checking':
      return { label: 'checking', tone: 'info' }
    case 'updating':
      return { label: running ? 'updating' : 'restarting', tone: 'warn' }
    case 'settling':
      return { label: 'containers starting', tone: 'warn' }
    case 'done':
      return { label: 'updated', tone: 'good' }
    case 'current':
      return { label: 'up to date', tone: 'good' }
    case 'skipped':
      return { label: 'skipped', tone: 'idle' }
    case 'failed':
      return { label: 'failed', tone: 'bad' }
    case 'not started':
      return { label: 'not started', tone: 'idle' }
  }
}

/** One line about the run: where it is, or how it went. */
export function rollSummary(run: DockerRoll): string {
  const n = run.hosts.length
  if (run.running) {
    const i = run.hosts.findIndex((h) => ['checking', 'updating', 'settling'].includes(h.state))
    const at = i >= 0 ? `${run.hosts[i].name} (${i + 1} of ${n})` : `${n} servers`
    return run.stopping ? `Stopping after ${at}` : `Updating ${at}`
  }
  const count = (s: RollState) => run.hosts.filter((h) => h.state === s).length
  const parts = [
    [count('done'), 'updated'],
    [count('current'), 'already up to date'],
    [count('skipped'), 'skipped'],
    [count('failed'), 'failed'],
    [count('not started'), 'not started'],
  ]
    .filter(([c]) => (c as number) > 0)
    .map(([c, what]) => `${c} ${what}`)
  return parts.join(', ')
}

/** Shown while it runs, and afterwards until dismissed. */
export function showRoll(run: DockerRoll | null | undefined, dismissed: string | null): run is DockerRoll {
  return !!run && (run.running || run.id !== dismissed)
}
