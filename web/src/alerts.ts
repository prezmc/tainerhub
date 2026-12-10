// Alerts: incidents, the rules that raise them and where they're sent
// (see internal/monitor and internal/api/alerts.go). Pure helpers here.

export interface Incident {
  id: number
  rule: string
  severity: 'problem' | 'info'
  level?: Level
  hostId?: string
  host?: string
  target?: string
  title: string
  detail?: string
  openedAt: string
  updatedAt: string
  resolvedAt: string | null
  resolvedBy?: string
  reopened?: number
}

export type Level = 'info' | 'warning' | 'error' | 'critical'

/** The levels, lowest first, with how each looks. */
export const LEVELS: { level: Level; label: string; tone: 'info' | 'warn' | 'bad' | 'accent' }[] = [
  { level: 'info', label: 'Info', tone: 'accent' },
  { level: 'warning', label: 'Warning', tone: 'warn' },
  { level: 'error', label: 'Error', tone: 'bad' },
  { level: 'critical', label: 'Critical', tone: 'bad' },
]

export const levelRank = (l?: string) => LEVELS.findIndex((x) => x.level === l)
export const levelInfo = (l?: string) => LEVELS.find((x) => x.level === l) ?? LEVELS[1]
/** Whether an incident at level shows when only min and above are wanted. */
export const atLeast = (level: string | undefined, min: Level) => levelRank(level ?? 'warning') >= levelRank(min)

export interface Rule {
  on: boolean
  value?: number
  level?: Level
}

export type RuleName =
  | 'offline'
  | 'diskLow'
  | 'diskForecast'
  | 'storageGrowth'
  | 'restartLoop'
  | 'unhealthy'
  | 'stopped'
  | 'updateFailed'
  | 'updateApplied'
  | 'moveFailed'
  | 'deployFailed'
  | 'manualUpdateFailed'
  | 'securityChange'
  | 'signInFailures'
  | 'stackActivity'
  | 'containerActivity'
  | 'moveActivity'
  | 'hostActivity'
  | 'userActivity'
  | 'settingsActivity'
  | 'cpuHigh'
  | 'memLow'
  | 'memLimit'

export type Rules = Record<RuleName, Rule>

export const RULE_GROUPS = ['Hosts', 'Containers', 'Updates and deploys', 'Moves', 'Security', 'Activity'] as const
export type RuleGroup = (typeof RULE_GROUPS)[number]

export interface RuleInfo {
  name: RuleName
  label: string
  /** What it watches, with {n} for the number. */
  text: string
  /** The number's unit and range, for rules that have one. */
  unit?: string
  min?: number
  max?: number
  group: RuleGroup
}

export const RULES: RuleInfo[] = [
  { name: 'offline', label: 'Host offline', text: "TainerHub hasn't heard from a host's agent for {n} minutes.", unit: 'minutes', min: 1, max: 1440, group: 'Hosts' },
  { name: 'diskLow', label: 'Disk almost full', text: 'Less than {n}% free on the disk with the stacks folder, for 10 minutes.', unit: '% free', min: 1, max: 50, group: 'Hosts' },
  { name: 'diskForecast', label: 'Disk filling up', text: 'At the last 3 days’ rate, the disk will be full within {n} days.', unit: 'days', min: 1, max: 90, group: 'Hosts' },
  { name: 'cpuHigh', label: 'Host CPU busy', text: 'CPU averages over {n}% for 15 minutes.', unit: '%', min: 50, max: 100, group: 'Hosts' },
  { name: 'memLow', label: 'Host low on memory', text: 'Less than {n}% of memory available, on average over 15 minutes.', unit: '% available', min: 1, max: 50, group: 'Hosts' },
  { name: 'restartLoop', label: 'Restart loop', text: 'A container stops 3 times in 10 minutes, or Docker keeps restarting it.', group: 'Containers' },
  { name: 'unhealthy', label: 'Unhealthy', text: 'A container’s health check fails for {n} minutes.', unit: 'minutes', min: 1, max: 1440, group: 'Containers' },
  { name: 'stopped', label: 'Stopped unexpectedly', text: 'A running container exits with an error, and nobody stopped it through TainerHub.', group: 'Containers' },
  { name: 'storageGrowth', label: 'Storage growing fast', text: 'A container’s storage grows by {n} GB in 24 hours, or doubles to over 5 GB.', unit: 'GB', min: 1, max: 10000, group: 'Containers' },
  { name: 'memLimit', label: 'Near memory limit', text: 'A container uses over {n}% of its memory limit for 15 minutes.', unit: '%', min: 50, max: 100, group: 'Containers' },
  { name: 'updateFailed', label: 'Update failed', text: 'An automatic update fails or is rolled back, or updating an agent, Docker Engine or OS packages fails.', group: 'Updates and deploys' },
  { name: 'updateApplied', label: 'Automatic update done', text: 'A message each time an automatic update replaces a container.', group: 'Updates and deploys' },
  { name: 'deployFailed', label: 'Deploy failed', text: 'Deploying, redeploying, stopping, removing or rolling back a stack someone started fails. It clears when the next one works.', group: 'Updates and deploys' },
  { name: 'manualUpdateFailed', label: 'Manual update failed', text: 'Updating a container with Pull & recreate fails. It clears when the next update works.', group: 'Updates and deploys' },
  { name: 'moveFailed', label: 'Move failed', text: 'Moving a stack or container to another host fails or is interrupted by a hub restart.', group: 'Moves' },
  { name: 'moveActivity', label: 'Move activity', text: 'A move starts or finishes, or an old copy is deleted.', group: 'Moves' },
  { name: 'securityChange', label: 'Security change', text: 'A role, a user’s hosts, a passkey, password or recovery codes change, an API token is made or revoked, sign-in or HTTPS settings change, or a host is enrolled again.', group: 'Security' },
  { name: 'signInFailures', label: 'Failed sign-ins', text: '{n} failed sign-ins within 10 minutes.', unit: 'sign-ins', min: 2, max: 100, group: 'Security' },
  { name: 'stackActivity', label: 'Stack activity', text: 'Someone creates, edits, deploys, stops, removes or rolls back a stack.', group: 'Activity' },
  { name: 'containerActivity', label: 'Container activity', text: 'Someone starts, stops, restarts, updates, creates or removes a container, or removes an image, volume or network; and what each automatic prune freed or why it failed.', group: 'Activity' },
  { name: 'hostActivity', label: 'Host changes', text: 'A host is added, removed or renamed, or its agent, Docker Engine or OS packages are updated.', group: 'Activity' },
  { name: 'userActivity', label: 'User changes', text: 'Someone is invited, joins or is removed.', group: 'Activity' },
  { name: 'settingsActivity', label: 'Settings changes', text: 'Alert rules or channels, registry logins, automatic update or prune settings, or other settings change.', group: 'Activity' },
]

/** The rule's sentence with its number filled in. */
export function ruleText(info: RuleInfo, r?: Rule): string {
  return info.text.replace('{n}', String(r?.value ?? ''))
}

/** Checks the numbers before saving; returns the first problem, or ''. */
export function checkRules(rules: Rules): string {
  for (const info of RULES) {
    const r = rules[info.name]
    if (!r?.on || info.min === undefined || info.max === undefined) continue
    const v = r.value
    if (v === undefined || !Number.isFinite(v) || v < info.min || v > info.max) return `${info.label}: enter a number from ${info.min} to ${info.max}.`
  }
  return ''
}

export const ruleLabel = (name: string) => RULES.find((r) => r.name === name)?.label ?? name

export type ChannelKind = 'ntfy' | 'gotify' | 'discord' | 'slack' | 'apprise' | 'json'

export interface Channel {
  id: string
  name: string
  kind: ChannelKind
  target: string
  hasToken: boolean
  recoveries: boolean
  enabled: boolean
  minLevel?: Level
  createdBy?: string
  createdAt: string
  lastSentAt: string | null
  lastError?: string
}

export interface KindInfo {
  kind: ChannelKind
  label: string
  url: { label: string; placeholder: string; hint: string }
  token?: { label: string; hint: string; required?: boolean }
}

export const KINDS: KindInfo[] = [
  {
    kind: 'ntfy',
    label: 'ntfy',
    url: { label: 'Topic address', placeholder: 'https://ntfy.sh/my-servers', hint: 'The server and topic. On ntfy.sh, pick a long topic name nobody can guess.' },
    token: { label: 'Access token (optional)', hint: 'For a protected topic: an access token (tk_…), or user:password.' },
  },
  {
    kind: 'gotify',
    label: 'Gotify',
    url: { label: 'Server address', placeholder: 'http://192.168.1.10:8080', hint: 'Your Gotify server, without /message.' },
    token: { label: 'Application token', hint: 'In Gotify: Apps, Create application, then copy its token.', required: true },
  },
  {
    kind: 'discord',
    label: 'Discord',
    url: { label: 'Webhook URL', placeholder: 'https://discord.com/api/webhooks/…', hint: 'In the channel: Edit channel, Integrations, Webhooks, New webhook, Copy URL.' },
  },
  {
    kind: 'slack',
    label: 'Slack',
    url: { label: 'Webhook URL', placeholder: 'https://hooks.slack.com/services/…', hint: 'An incoming webhook. Mattermost’s incoming webhooks work too.' },
  },
  {
    kind: 'apprise',
    label: 'Apprise',
    url: { label: 'Apprise API address', placeholder: 'http://192.168.1.10:8000/notify/servers', hint: 'An Apprise API server’s /notify/<key> address. Apprise reaches email, Telegram, Pushover, Matrix and many more.' },
    token: { label: 'Bearer token (optional)', hint: 'If your Apprise API sits behind a proxy that wants one.' },
  },
  {
    kind: 'json',
    label: 'Webhook (JSON)',
    url: { label: 'URL', placeholder: 'https://example.com/hooks/tainerhub', hint: 'TainerHub posts JSON: event, title, message, rule, host, target, url, at.' },
    token: { label: 'Bearer token (optional)', hint: 'Sent as Authorization: Bearer <token>.' },
  },
]

export const kindInfo = (k: string) => KINDS.find((x) => x.kind === k) ?? KINDS[KINDS.length - 1]

/** How long something lasted (or has lasted): "45 s", "12 min", "3 h", "2 days". */
export function lasted(fromIso: string, toIso: string | null, now = Date.now()): string {
  const s = Math.max(0, Math.round(((toIso ? new Date(toIso).getTime() : now) - new Date(fromIso).getTime()) / 1000))
  if (s < 60) return `${s} s`
  if (s < 7200) return `${Math.floor(s / 60)} min`
  if (s < 172800) return `${Math.floor(s / 3600)} h`
  return `${Math.floor(s / 86400)} days`
}

/** Newest first: open ones on top. */
export function sortIncidents(is: Incident[]): Incident[] {
  return [...is].sort((a, b) => Number(!!a.resolvedAt) - Number(!!b.resolvedAt) || b.openedAt.localeCompare(a.openedAt))
}

/** The line under an incident's title (which already says where): for how long, and how it ended. */
export function incidentMeta(i: Incident, now = Date.now()): string {
  if (i.severity === 'info') return ''
  if (!i.resolvedAt) return `for ${lasted(i.openedAt, null, now)}${i.reopened ? ` · came back ${i.reopened}×` : ''}`
  const how = i.resolvedBy ? (i.resolvedBy === 'expired' || i.resolvedBy === 'alert turned off' || i.resolvedBy === 'host removed' ? `closed: ${i.resolvedBy}` : `dismissed by ${i.resolvedBy}`) : 'cleared'
  return `lasted ${lasted(i.openedAt, i.resolvedAt, now)} · ${how}`
}

// ---- one alert's page ----

/** What became of one message about an incident on one channel. */
export interface Delivery {
  channelId?: string
  channel: string
  kind: string
  event: 'problem' | 'recovery' | 'info'
  at: string
  outcome: 'sent' | 'failed' | 'skipped'
  reason?: string
}

/** A channel as it is now, and whether this alert's messages reach it (admins with every host only). */
export interface IncidentChannel {
  name: string
  kind: string
  enabled: boolean
  minLevel: Level
  reaches: boolean
  why?: string
}

export interface IncidentPage {
  incident: Incident
  deliveries: Delivery[]
  rule?: Rule
  channels?: IncidentChannel[]
  recorded: boolean
}

/** Which history to chart for an alert: a container's or a host's, and which measures, most telling first. */
export type ChartPlan = { of: 'container' | 'host'; metrics: ('cpu' | 'mem' | 'disk' | 'rx')[] }

export function chartsFor(i: Pick<Incident, 'rule' | 'hostId' | 'target'>): ChartPlan | null {
  if (!i.hostId) return null
  const container = (metrics: ChartPlan['metrics']): ChartPlan | null => (i.target ? { of: 'container', metrics } : null)
  switch (i.rule) {
    case 'storageGrowth':
      return container(['disk'])
    case 'memLimit':
      return container(['mem', 'cpu'])
    case 'restartLoop':
    case 'unhealthy':
    case 'stopped':
      return container(['cpu', 'mem'])
    case 'diskLow':
    case 'diskForecast':
      return { of: 'host', metrics: ['disk'] }
    case 'cpuHigh':
      return { of: 'host', metrics: ['cpu', 'mem'] }
    case 'memLow':
      return { of: 'host', metrics: ['mem', 'cpu'] }
    case 'offline':
      // Gaps in the lines are when it was away.
      return { of: 'host', metrics: ['cpu', 'rx'] }
  }
  return null
}

/** The shortest chart period that shows the alert from a while before it began. */
export function rangeFor(openedAt: string, now = Date.now()): '2d' | '30d' | '1y' {
  const age = now - new Date(openedAt).getTime()
  if (age < 36 * 3600e3) return '2d'
  if (age < 25 * 86400e3) return '30d'
  return '1y'
}

/**
 * How fast a measure grew over the last hours of a series: from the
 * lowest point in the window to the latest, per hour. Undefined without
 * two points an hour or more apart.
 */
export function growthRate(points: { t: number; disk?: number }[], hours = 24, nowSec = Date.now() / 1000): { from: number; to: number; perHour: number; hours: number } | undefined {
  const inWin = points.filter((p) => p.disk !== undefined && p.t >= nowSec - hours * 3600)
  if (inWin.length < 2) return undefined
  const last = inWin[inWin.length - 1]
  let low = inWin[0]
  for (const p of inWin) if (p.t < last.t && p.disk! < low.disk!) low = p
  const span = (last.t - low.t) / 3600
  if (span < 1) return undefined
  return { from: low.disk!, to: last.disk!, perHour: (last.disk! - low.disk!) / span, hours: span }
}

/** "about 2 days", "about 5 hours", "under an hour": how long until free space runs out at a rate per hour. */
export function timeToFill(free: number, perHour: number): string | undefined {
  if (!(perHour > 0) || !(free > 0)) return undefined
  const h = free / perHour
  if (h < 1) return 'under an hour'
  if (h < 48) return `about ${Math.round(h)} hours`
  if (h < 24 * 60) return `about ${Math.round(h / 24)} days`
  return 'months'
}

/** One line per channel for the latest message of each kind: the newest outcome wins. */
export function latestDeliveries(ds: Delivery[]): Delivery[] {
  const by = new Map<string, Delivery>()
  for (const d of ds) by.set(`${d.channel}\u0000${d.event}`, d) // oldest first, so later ones replace
  return [...by.values()].sort((a, b) => b.at.localeCompare(a.at) || a.channel.localeCompare(b.channel))
}

/** A short answer to "did this reach me?" from the deliveries on record. */
export function deliveryVerdict(p: Pick<IncidentPage, 'deliveries' | 'recorded' | 'channels'>): { tone: 'good' | 'warn' | 'bad' | 'idle'; text: string } {
  const starts = p.deliveries.filter((d) => d.event !== 'recovery')
  const sent = starts.filter((d) => d.outcome === 'sent')
  const failed = starts.filter((d) => d.outcome === 'failed')
  if (sent.length > 0) return { tone: failed.length ? 'warn' : 'good', text: `Sent to ${names(sent)}${failed.length ? `; failed on ${names(failed)}` : ''}.` }
  if (failed.length > 0) return { tone: 'bad', text: `Sending failed on ${names(failed)}.` }
  if (starts.length > 0) {
    const skipped = latestDeliveries(starts)
    return { tone: 'warn', text: skipped.length === 1 ? `Not sent to ${skipped[0].channel}: ${skipped[0].reason ?? 'skipped'}.` : 'Not sent to any channel: see why below.' }
  }
  if (p.channels && p.channels.length === 0) return { tone: 'warn', text: 'Not sent: no channels are set up.' }
  if (p.channels && !p.channels.some((c) => c.reaches)) return { tone: 'warn', text: 'No channel takes alerts at this level, so it would not have been sent.' }
  return { tone: 'idle', text: 'No record of sending it: TainerHub keeps one for alerts raised from this version on.' }
}

const names = (ds: Delivery[]) => [...new Set(ds.map((d) => d.channel))].join(', ')
