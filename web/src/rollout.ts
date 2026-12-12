// Updating several servers one at a time, Docker Engine or OS packages:
// what the Updates page shows about it. The hub runs it (see
// internal/api/rollout.go).

export type RollKind = 'docker' | 'os'

export type RollState = 'waiting' | 'checking' | 'updating' | 'rebooting' | 'settling' | 'done' | 'current' | 'skipped' | 'failed' | 'not started'

export type RollHost = {
  hostId: string
  name: string
  hubHost?: boolean
  state: RollState
  from?: string
  to?: string
  version?: string
  /** OS: how many packages, how many security updates, whether they include Docker, and whether the server asks for a reboot. */
  packages?: number
  security?: number
  restartsDocker?: boolean
  reboot?: boolean
  /** OS: TainerHub rebooted it after its updates. */
  rebooted?: boolean
  reason?: string
  /** Running before, not running again when the run moved on. */
  stopped?: string[]
  at?: string
}

export type Roll = {
  id: string
  kind: RollKind
  startedBy: string
  startedAt: string
  finishedAt?: string
  running: boolean
  /** Stop when containers that were running don't run again. */
  stopOnStopped?: boolean
  /** OS: reboot servers that ask for it after their updates. */
  reboot?: boolean
  stopping: boolean
  stoppedBy?: string
  /** Why it stopped by itself. */
  halted?: string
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

type OSCandidate = {
  id: string
  name: string
  online: boolean
  hubHost?: boolean
  os?: { packages: unknown[]; can_install: boolean; refresh_failed?: boolean; upgrade_running?: boolean; manager: string; systemd: boolean }
}

/**
 * Servers to offer for OS updates, the hub's own last: ones with updates
 * TainerHub can install, and ones not checked yet (each is checked first,
 * so one that turns out up to date is left alone).
 */
export function osRollCandidates<T extends OSCandidate>(hosts: T[]): { offer: T[]; left: { host: T; why: string }[] } {
  const offer: T[] = []
  const left: { host: T; why: string }[] = []
  for (const h of hosts) {
    if (!h.online) continue
    const os = h.os
    if (!os) offer.push(h)
    else if (os.upgrade_running) left.push({ host: h, why: 'installing now' })
    else if (!os.can_install) left.push({ host: h, why: os.systemd ? 'no apt, dnf or yum' : "doesn't use systemd" })
    else if (os.refresh_failed) left.push({ host: h, why: "couldn't refresh its package lists" })
    else if (os.packages.length === 0) left.push({ host: h, why: 'up to date' })
    else offer.push(h)
  }
  offer.sort((a, b) => Number(!!a.hubHost) - Number(!!b.hubHost))
  return { offer, left }
}

/** States of the server a run is on. */
export const ACTIVE: RollState[] = ['checking', 'updating', 'rebooting', 'settling']

export type Tone = 'good' | 'warn' | 'bad' | 'info' | 'idle'

export function stateBadge(h: Pick<RollHost, 'state'>, running: boolean, kind: RollKind = 'docker'): { label: string; tone: Tone } {
  switch (h.state) {
    case 'waiting':
      return { label: running ? 'next' : 'not started', tone: 'idle' }
    case 'checking':
      return { label: 'checking', tone: 'info' }
    case 'updating':
      return { label: running ? (kind === 'os' ? 'installing' : 'updating') : 'restarting', tone: 'warn' }
    case 'rebooting':
      return { label: 'rebooting', tone: 'warn' }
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
export function rollSummary(run: Roll): string {
  const n = run.hosts.length
  if (run.running) {
    const i = run.hosts.findIndex((h) => ACTIVE.includes(h.state))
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
export function showRoll(run: Roll | null | undefined, dismissed: string | null): run is Roll {
  return !!run && (run.running || run.id !== dismissed)
}
