// Automatic prune: types for /api/auto-prune and small helpers (kept free
// of React so `npm test` can check them).
import { daysText, type AutoSettings } from './autoupdates.ts'

export type PruneResource = 'containers' | 'images' | 'networks' | 'buildCache' | 'volumes'
export type PruneResult = 'ok' | 'failed' | 'skipped'

export interface PruneSettings extends AutoSettings {
  /** Every host, also those added later; otherwise `hosts` (IDs). */
  allHosts: boolean
  hosts: string[]
  /** '' leaves images alone. */
  images: '' | 'dangling' | 'unused'
  buildCache: boolean
  networks: boolean
  stoppedContainers: boolean
  stoppedDays: number
  /** Unused anonymous volumes: off unless an admin turns it on. */
  volumes: boolean
}

export interface PruneWindow {
  settings: PruneSettings
  zone: string
  next: string | null
  nextText?: string
}

export interface PruneStep {
  resource: PruneResource
  deleted: number
  reclaimed: number
  error?: string
  kept?: { name: string; reason: string }[]
}

export interface PruneOutcome {
  hostId: string
  host: string
  result: PruneResult
  reason?: string
  freed: number
  deleted: number
  steps?: PruneStep[]
  at: string
}

export interface PruneRun {
  id: string
  trigger: 'window' | 'manual'
  startedBy?: string
  startedAt: string
  deadline: string
  finishedAt: string | null
  running: boolean
  error?: string
  resources: PruneResource[]
  freed: number
  hosts: PruneOutcome[]
}

export interface AutoPrune {
  window: PruneWindow
  run: PruneRun | null
}

/** GET /api/hosts/{id}/auto-prune: the Resources page's line. */
export interface HostAutoPrune {
  enabled: boolean
  included: boolean
  resources: PruneResource[]
  images: PruneSettings['images']
  stoppedDays: number
  nextText?: string
  running?: boolean
  last: PruneOutcome | null
}

/** "1.2 GB", "340 MB", "0 B" (binary units, as the Prune menu's toasts). */
export function freedText(n: number): string {
  if (!n || n < 0) return '0 B'
  const u = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(Math.floor(Math.log(n) / Math.log(1024)), u.length - 1)
  return `${(n / 1024 ** i).toFixed(i >= 2 ? 1 : 0)} ${u[i]}`
}

/** The resources a choice prunes, in the order the hub prunes them (mirrors pruneSettings.resources). */
export function pruneResources(s: Pick<PruneSettings, 'images' | 'buildCache' | 'networks' | 'stoppedContainers' | 'volumes'>): PruneResource[] {
  const out: PruneResource[] = []
  if (s.stoppedContainers) out.push('containers')
  if (s.images) out.push('images')
  if (s.networks) out.push('networks')
  if (s.buildCache) out.push('buildCache')
  if (s.volumes) out.push('volumes')
  return out
}

/** One resource for people: "dangling images", "stopped containers (30+ days)". */
export function resourceLabel(r: PruneResource, s?: { images?: PruneSettings['images']; stoppedDays?: number }): string {
  switch (r) {
    case 'containers':
      return s?.stoppedDays ? `stopped containers (${s.stoppedDays}+ days)` : 'stopped containers'
    case 'images':
      return s?.images === 'unused' ? 'all unused images' : s?.images === 'dangling' ? 'dangling images' : 'images'
    case 'networks':
      return 'unused networks'
    case 'buildCache':
      return 'build cache'
    case 'volumes':
      return 'anonymous volumes'
  }
}

/** "dangling images, unused networks and build cache". */
export function resourcesText(rs: PruneResource[], s?: { images?: PruneSettings['images']; stoppedDays?: number }): string {
  const names = rs.map((r) => resourceLabel(r, s))
  if (names.length === 0) return 'nothing'
  if (names.length === 1) return names[0]
  return `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}`
}

/** The schedule in one line: "Sundays… at 04:00 (UTC)". */
export function scheduleText(w: PruneWindow): string {
  return `${daysText(w.settings.days)} at ${w.settings.time} (${w.zone})`
}

/** What's wrong with a choice before it's saved, as the hub would say it; null when it will do. */
export function pruneProblem(s: PruneSettings): string | null {
  if (!s.allHosts && s.hosts.length === 0) return 'Pick at least one host, or all hosts.'
  if (pruneResources(s).length === 0) return 'Pick at least one thing to prune.'
  if (s.stoppedContainers && !(Number.isInteger(s.stoppedDays) && s.stoppedDays >= 1 && s.stoppedDays <= 3650)) return 'Stopped containers: give a number of days from 1 to 3650.'
  if (s.days.length === 0) return 'Choose at least one day.'
  return null
}

/** A run in one line: "freed 1.2 GB on 2 hosts", "1 failed", "running". */
export function runSummary(run: PruneRun): string {
  if (run.running) return 'running now'
  if (run.error) return `failed: ${run.error}`
  const done = run.hosts.filter((h) => h.result !== 'skipped')
  const failed = run.hosts.filter((h) => h.result === 'failed').length
  const skipped = run.hosts.length - done.length
  const parts = [done.length ? `freed ${freedText(run.freed)} on ${done.length} ${done.length === 1 ? 'host' : 'hosts'}` : 'nothing pruned']
  if (failed) parts.push(`${failed} failed`)
  if (skipped) parts.push(`${skipped} skipped`)
  return parts.join(', ')
}

/** One host's outcome: "freed 1.2 GB (12 removed)", "skipped: host offline", "failed: …". */
export function outcomeText(o: PruneOutcome): string {
  switch (o.result) {
    case 'skipped':
      return o.reason ? `skipped: ${o.reason}` : 'skipped'
    case 'failed':
      return `freed ${freedText(o.freed)}, but some failed: ${o.reason ?? ''}`.trim()
    default:
      return `freed ${freedText(o.freed)} (${o.deleted} removed)${o.reason ? `; ${o.reason}` : ''}`
  }
}

export const outcomeTone = (r: PruneResult): 'good' | 'bad' | 'idle' => (r === 'ok' ? 'good' : r === 'failed' ? 'bad' : 'idle')

/** The Resources page's line for one host, or null when automatic prune doesn't cover it. */
export function hostLineText(h: HostAutoPrune): string | null {
  if (!h.included) return null
  const what = resourcesText(h.resources, h)
  const when = !h.enabled ? 'off' : h.nextText ? `next ${h.nextText}` : 'on'
  return `Automatic prune (${what}): ${when}`
}
