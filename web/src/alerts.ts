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
