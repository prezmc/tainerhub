import type { PublicKeyCredentialCreationOptionsJSON, PublicKeyCredentialRequestOptionsJSON } from '@simplewebauthn/browser'
import type { ShareInfo } from './shares'
import type { StackFile } from './stackfiles'
import type { DetailPort, PortBinding } from './ports'
import type { ContainerSize } from './storage'

// The WebAuthn helpers are only needed during a passkey ceremony: load them then.
const webauthn = () => import('@simplewebauthn/browser')

export class ApiError extends Error {
  status: number
  data: Record<string, unknown>
  constructor(message: string, status: number, data: Record<string, unknown> = {}) {
    super(message)
    this.status = status
    this.data = data
  }
}

/** Calls the hub API. Every request carries the X-TainerHub header the hub requires (CSRF guard). */
export async function api<T = unknown>(path: string, opts: { method?: string; body?: unknown } = {}): Promise<T> {
  const res = await fetch(path, {
    method: opts.method ?? 'GET',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', 'X-TainerHub': '1' },
    body: opts.body === undefined ? undefined : JSON.stringify(opts.body),
  })
  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    const err = new ApiError((data as { error?: string }).error ?? res.statusText, res.status, data as Record<string, unknown>)
    if (needsReauth(err)) for (const fn of reauthListeners) fn()
    throw err
  }
  return data as T
}

const reauthListeners = new Set<() => void>()
/** Called whenever the hub refuses something until the user signs in again. */
export function onReauthNeeded(fn: () => void): () => void {
  reauthListeners.add(fn)
  return () => reauthListeners.delete(fn)
}

export type Role = 'owner' | 'admin' | 'operator' | 'power' | 'viewer'

export interface User {
  id: string
  username: string
  displayName: string
  role: Role
  createdAt: string
  /** Limited to `hosts`: the role applies there only, and other hosts are hidden. */
  scoped?: boolean
  /** Host IDs (only when scoped). */
  hosts?: string[]
}

export interface Passkey {
  id: string
  name: string
  createdAt: string
  lastUsedAt: string | null
}

export interface Me {
  user: User
  passkeys: Passkey[]
  recoveryCodesLeft: number
  hasPassword: boolean
  /** False until the hub has an https:// public URL (passkeys need HTTPS). */
  passkeysEnabled: boolean
  /** The https:// address passkeys work on ("" while HTTPS is off). */
  publicURL: string
}

export interface HubState {
  setupRequired: boolean
  version: string
  passkeys: boolean
  publicURL: string
}

/** Passkeys work only when the hub has them on and this page is open at the hub's secure address (they're tied to that name). */
export const passkeysUsable = (hubEnabled: boolean | undefined, publicURL: string | undefined) =>
  !!hubEnabled && window.isSecureContext && !!publicURL && window.location.origin === publicURL

export interface Hello {
  hostname: string
  docker_version: string
  os: string
  arch: string
  ncpu: number
  mem_total: number
  agent_version: string
  /** Missing on agents older than stack support. */
  stacks?: { dir: string; compose_version?: string; error?: string }
  /** The compose project the agent itself runs in (on the hub's server, also the hub's and its database's). */
  own_project?: string
  /** What the server runs on. Missing from older agents. */
  hardware?: Hardware
}

/** A server's machine as its agent reads it (internal/agent/hardware.go). */
export interface Hardware {
  /** Empty when nothing tells. */
  kind?: 'physical' | 'vm' | 'container'
  /** Hypervisor, cloud or container system, when known: "KVM / QEMU", "VMware", "LXC"… */
  platform?: string
  /** The machine's maker and model; a VM's describe the virtual machine, an LXC container's its host. */
  vendor?: string
  product?: string
  cpu_model?: string
  /** 0 or missing where the CPU doesn't say (ARM). */
  sockets?: number
  cores?: number
  threads?: number
  /** Display controllers; VMs' emulated displays left out. */
  gpus?: GPU[]
  /** Installed RAM per the firmware: physical servers only, with the read-only /sys/firmware mount. */
  memory?: MemoryModules
}

export interface GPU {
  vendor: string
  /** Where the driver names it (NVIDIA's driver, some AMD cards). */
  model?: string
  driver?: string
  /** Bytes, where the driver says. */
  vram?: number
  /** A server management controller's console display, not a GPU to compute on. */
  management?: boolean
}

export interface MemoryModules {
  type: string
  /** MT/s. */
  speed?: number
  modules: number
  slots?: number
  total: number
  form?: string
  ecc?: boolean
  manufacturer?: string
  part?: string
}

export interface Host {
  id: string
  name: string
  createdAt: string
  enrolledAt: string | null
  lastSeenAt: string | null
  online: boolean
  /** IP the host's agent connects from. */
  address?: string
  /** The host also runs the hub. */
  hubHost?: boolean
  hello?: Hello
  containers: number
  running: number
  unhealthy: number
  /** Recent CPU, memory and disk use; missing from older agents and offline hosts. */
  load?: HostLoad
  /** When the hub last had this host check its images for updates (scheduled or on request); unset until it has. */
  imagesCheckedAt?: string
}

/** A host's load: averages over the last 15 minutes, plus the latest sample. */
export interface HostLoad {
  /** Share of all cores busy, 0-100. */
  cpu?: number
  cpuNow?: number
  memAvailable: number
  memAvailableNow: number
  load1: number
  /** Free and total bytes on the stacks folder's disk. */
  diskFree?: number
  diskTotal?: number
  /** Network throughput in the latest sample, bytes per second received and sent. */
  netRx?: number
  netTx?: number
  /** The agent can't see the host's network (no /proc mount). */
  noNet?: boolean
  samples: number
  since: string
  at: string
}

/** How well a host fits some work, from /api/placement. */
export interface PlacementHost {
  hostId: string
  hostName: string
  eligible: boolean
  reason?: string
  /** The stack already runs here. */
  current?: boolean
  cpu?: number
  mem?: number
  cpuAfter?: number
  memAfter?: number
  diskFree?: number
  /** Headroom left after placing the work, 0-100: higher is better. */
  score?: number
  suggested?: boolean
}

export interface Placement {
  /** The stack's current use: CPU as % of one core, memory in bytes. */
  footprint?: { cpu: number; mem: number }
  hosts: PlacementHost[]
}

export interface Container {
  id: string
  name: string
  image: string
  state: string
  status: string
  created: number
  project?: string
  /** "8080->80/tcp", or "80/tcp" when not published. */
  ports?: string[]
  /** Each published port with its host address (from current agents). */
  published?: PortBinding[]
  /** Uses the host's network: it can listen on any host port without publishing it. */
  hostNetwork?: boolean
  /** Runs in another container's network (network_mode container:<x>): that container's name or ID. Its ports are published there. */
  networkOf?: string
  /** The only container of its compose project: updating it on its own updates the whole project (see updatesViaStack). */
  solo?: boolean
  hostId: string
  hostName: string
  /** A newer image is available for this container's tag. */
  update?: boolean
  cpu?: number // % of one core, as `docker stats` shows it (see cpu.ts for the UI's scale)
  /** Filled in by useFleet, not the API: the host's cores, to show cpu as a share of the host. */
  ncpu?: number
  mem?: number // bytes
  mem_limit?: number
  /** Its own network, bytes per second received and sent (see containernet.ts); missing when not measured. */
  net_rx?: number
  net_tx?: number
  /** Disk use as of the agent's last measurement (every half hour); missing from older agents. */
  size?: ContainerSize
}

export interface Activity {
  at: string
  kind: 'container' | 'host' | 'user'
  action: string
  hostId?: string
  host?: string
  container?: string
  actor?: string
}

export interface JoinTokenResponse {
  host: Host
  joinToken: string
  expiresAt: string
  agentAddr: string
  /** The hub's own web address (http://<agent host>:8585), to skip a reverse proxy. */
  directURL?: string
  compose: string
}

export interface AuditEntry {
  id: number
  at: string
  actor: string
  action: string
  target: string
  detail?: Record<string, string>
  ip: string
}

export const roleRank: Record<Role, number> = { viewer: 1, power: 2, operator: 3, admin: 4, owner: 5 }
export const can = (u: User | undefined, role: Role) => !!u && roleRank[u.role] >= roleRank[role]
/** A role's name for people: "power user" for power. */
export const roleLabel = (r: Role) => (r === 'power' ? 'power user' : r)

// ---- passkey ceremonies ----

export async function passkeySetup(input: { token: string; username: string; displayName: string; passkeyName: string }) {
  const opts = await api<{ publicKey: PublicKeyCredentialCreationOptionsJSON }>('/api/setup/begin', { method: 'POST', body: input })
  const cred = await (await webauthn()).startRegistration({ optionsJSON: opts.publicKey })
  return api<{ user: User; recoveryCodes: string[] }>('/api/setup/finish', { method: 'POST', body: cred })
}

export async function passkeyLogin() {
  const opts = await api<{ publicKey: PublicKeyCredentialRequestOptionsJSON }>('/api/login/begin', { method: 'POST', body: {} })
  const cred = await (await webauthn()).startAuthentication({ optionsJSON: opts.publicKey })
  return api<{ user: User }>('/api/login/finish', { method: 'POST', body: cred })
}

export async function passkeyAdd(name: string) {
  const opts = await api<{ publicKey: PublicKeyCredentialCreationOptionsJSON }>('/api/me/passkeys/begin', { method: 'POST', body: { name } })
  const cred = await (await webauthn()).startRegistration({ optionsJSON: opts.publicKey })
  await api('/api/me/passkeys/finish', { method: 'POST', body: cred })
}

/** True when the hub refused a change because it needs a recent sign-in. */
export const needsReauth = (e: unknown) => e instanceof ApiError && e.status === 403 && e.data.reauth === true

/**
 * A same-origin path to return to after signing in, or null. Only plain
 * paths like "/account" pass: not "//host", backslashes or control
 * characters, which browsers can read as another site.
 */
export function safeNext(raw: string | null | undefined): string | null {
  if (!raw || !/^\/(?![/\\])[^\\\u0000-\u001f\u007f]*$/.test(raw)) return null
  return raw
}

/** Turns WebAuthn/browser errors into something readable. */
export function errorText(e: unknown): string {
  if (e instanceof ApiError) return e.message
  if (e instanceof Error) {
    if (e.name === 'NotAllowedError') return 'Passkey prompt was cancelled or timed out.'
    if (e.name === 'InvalidStateError') return 'That passkey is already registered.'
    if (e.name === 'SecurityError') return 'Passkeys need HTTPS on the exact TainerHub address. Check TAINERHUB_PUBLIC_URL matches the URL in your browser.'
    return e.message
  }
  return String(e)
}

export function timeAgo(iso: string | null | undefined): string {
  if (!iso) return 'never'
  const s = Math.round((Date.now() - new Date(iso).getTime()) / 1000)
  if (s < 60) return 'just now'
  if (s < 3600) return `${Math.floor(s / 60)} min ago`
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`
  return `${Math.floor(s / 86400)} d ago`
}

export function mem(n?: number): string {
  if (!n) return '–'
  if (n >= 1024 ** 3) return `${(n / 1024 ** 3).toFixed(1)} GB`
  return `${Math.round(n / 1024 ** 2)} MB`
}

/**
 * Running, or in a restart loop (Docker's "restarting" state between
 * attempts): either way Stop is what stops it, and Start does nothing.
 */
export const isStoppable = (c: Pick<Container, 'state'>) => c.state === 'running' || c.state === 'restarting'

export const isUnhealthy = (c: Container) =>
  c.status.includes('(unhealthy)') || c.state === 'restarting' || c.state === 'dead' || (c.state === 'exited' && /Exited \((?!0\))\d+\)/.test(c.status))

export function bytes(n: number): string {
  if (!n) return '–'
  const gb = n / 1024 ** 3
  return gb >= 1 ? `${gb.toFixed(gb >= 10 ? 0 : 1)} GB` : `${Math.round(n / 1024 ** 2)} MB`
}

// ---- resources & details ----

export interface ContainerDetail {
  id: string
  name: string
  image: string
  imageId: string
  created: string
  state: {
    status: string
    startedAt: string
    finishedAt: string
    exitCode: number
    oomKilled: boolean
    error?: string
    health?: { status: string; failingStreak: number; log: { start: string; end: string; exitCode: number; output: string }[] }
  }
  cmd?: string[]
  entrypoint?: string[]
  workingDir?: string
  user?: string
  env?: string[]
  labels?: Record<string, string>
  restartPolicy: string
  maxRetries?: number
  privileged: boolean
  networkMode: string
  memoryLimit?: number
  nanoCpus?: number
  mounts: { type: string; name?: string; source: string; destination: string; rw: boolean }[]
  networks: { name: string; ip?: string; gateway?: string }[]
  ports: DetailPort[]
}

export interface DetailResponse {
  detail: ContainerDetail
  envRevealed: boolean
  hostId: string
  hostName: string
}

export interface ImageRes {
  id: string
  tags: string[]
  size: number
  created: number
  usedBy: string[]
  /** Stacks this image is kept for, to roll back to (a tainerhub-rollback/ tag). */
  keptFor?: string[]
}
export interface VolumeRes {
  name: string
  driver: string
  mountpoint: string
  created: string
  project?: string
  usedBy: string[]
  /** Set when the volume mounts a network share (SMB/NFS); never its options. */
  share?: ShareInfo
}
export interface NetworkRes {
  id: string
  name: string
  driver: string
  scope: string
  internal: boolean
  builtin: boolean
  project?: string
  usedBy: string[]
}
/** Docker's build cache on a host, in bytes. */
export interface BuildCacheRes {
  size: number
  /** What a prune frees: the cache no running build uses. */
  reclaimable: number
  entries: number
}
export interface PruneResult {
  deleted: number
  reclaimed: number
  /** Unused images Docker refused to remove, with its reason. */
  kept?: { name: string; reason: string }[]
}

export function size(n: number): string {
  if (!n) return '0 B'
  const u = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(Math.floor(Math.log(n) / Math.log(1024)), u.length - 1)
  return `${(n / 1024 ** i).toFixed(i >= 2 ? 1 : 0)} ${u[i]}`
}

// ---- compose stacks ----

export type StackStatus = 'running' | 'partial' | 'stopped' | 'down' | 'not deployed' | 'unknown'
export type StackAction = 'deploy' | 'pull' | 'start' | 'stop' | 'restart' | 'down'

export interface StackSummary {
  /** Missing for compose projects TainerHub doesn't manage. */
  id?: string
  name: string
  hostId: string
  hostName: string
  managed: boolean
  tainerhub?: boolean
  online: boolean
  status: StackStatus
  containers: number
  running: number
  unhealthy: number
  updatedAt?: string
  updatedBy?: string
  deployedAt?: string
  /** Saved changes that haven't been deployed yet. */
  pending: boolean
  /** Opted in to automatic updates. */
  autoUpdate?: boolean
  job?: { id: string; action: string }
  /** Containers with a newer image available. Counted in the browser from the live fleet (withLive). */
  updates?: number
  /** Who created it (missing for stacks from before owners were recorded). */
  ownerId?: string
  ownerName?: string
  /** A power user saved it: its deploys go through the agent's checks. */
  restricted?: boolean
}

export type { StackFile }

export interface Stack {
  id: string
  hostId: string
  name: string
  compose: string
  env: string
  /** Other files written next to compose.yaml (Dockerfile, scripts, config). Empty below admin. */
  files: StackFile[]
  createdAt: string
  updatedAt: string
  updatedBy: string
  deployedAt: string | null
  /** Set while the stack runs a rollback: when the rollback point it went back to was recorded. */
  rolledBackTo?: string | null
  ownerId?: string
  ownerName?: string
  restricted?: boolean
}

/** A stack's newest rollback point (what its services ran right before the last deploy, update or rollback). */
export interface RollbackPointSummary {
  id: string
  createdAt: string
  trigger: RollbackTrigger
  createdBy: string
  services: number
}

export type RollbackTrigger = 'deploy' | 'pull' | 'auto' | 'rollback'

export interface RollbackImage {
  ref: string
  imageId: string
  digest?: string
  created?: string
}

/** GET /api/stacks/{id}/rollback */
export interface RollbackPreview {
  point: { id: string; createdAt: string; trigger: RollbackTrigger; createdBy: string }
  services: { service: string; current: RollbackImage | null; previous: RollbackImage; same: boolean }[]
  rolledBackTo: string | null
  composeChanged: boolean
  currentError?: string
}

export interface StackDetail {
  stack: Stack
  summary: StackSummary
  /** Admins, and whoever created the stack, can read compose files and .env (they often hold passwords). */
  filesVisible: boolean
  /** Recent moves to other hosts, newest first. */
  moves: StackMove[]
  /** The newest rollback point; null when there is nothing to roll back to. */
  rollbackPoint: RollbackPointSummary | null
  /**
   * The next deploy is TainerHub's first of a project started outside it
   * (missing from older hubs).
   */
  takeover?: boolean
}

export interface StackMove {
  id: string
  /** A stack's move, or a single standalone container's (stackName is then the container's name). */
  kind: 'stack' | 'container'
  stackId: string | null
  stackName: string
  fromHost: string
  toHost: string
  state: 'running' | 'done' | 'failed' | 'interrupted'
  error?: string
  bytes: number
  /** Data the move left on a host: the old copy, or a partial one. */
  leftovers?: { host_id: string; volumes?: string[]; dir?: string; container?: string }
  leftoversRemovedAt?: string
  dismissedAt?: string
  startedBy: string
  startedAt: string
  finishedAt?: string
}

/** What moving a stack to a host would do, from GET /api/stacks/{id}/move. */
export interface MoveFolder {
  path: string
  copyable: boolean
  /** Why it can't be copied. */
  reason?: string
  /** The new host already has it, holding no files (only empty folders such as mount points). */
  ready?: boolean
}

export interface MoveReport {
  fromName: string
  toName: string
  blockers: string[]
  warnings: string[]
  /** Folders outside the stack's folder that aren't copied: the admin confirms them. */
  confirm: string[]
  copy: { kind: 'volume' | 'stackdir' | 'hostdir'; name: string; size: number; partial?: boolean }[]
  /** Container moves only: each host folder it mounts, and whether TainerHub can copy it (missing from older hubs). */
  folders?: MoveFolder[]
  /** Volumes compose recreates on the new host; their data stays where it is (NFS and the like). */
  recreated: string[]
  totalBytes: number
  sizeUnknown?: boolean
  diskFree?: number
  images: string[]
  /** Container moves only: its name, whether it runs, and networks created on the new host. */
  container?: string
  running?: boolean
  networks?: string[]
}

export interface StackSaveResult {
  stack: Stack
  jobId?: string
  deployError?: string
}

/**
 * The address to reach a host's published ports at. The hub's own server's
 * agent connects over Docker's internal network, so for it use the address
 * this page was opened on instead.
 */
export function hostAddress(h: Host | undefined): string | undefined {
  if (!h) return undefined
  if (h.hubHost) return window.location.hostname
  return h.address
}

/** "8080->80/tcp" or "0.0.0.0:8080" -> "8080"; null if not published. */
export function publishedPort(p: string): string | null {
  const m = p.includes('->') ? p.split('->')[0].match(/(\d+)$/) : p.match(/:(\d+)$/)
  return m ? m[1] : null
}

/** Why a host can't run stacks, or null if it can. */
export function stackProblem(h: Host | undefined): string | null {
  if (!h) return 'Unknown host.'
  if (!h.online || !h.hello) return `${h.name} is offline.`
  if (!h.hello.stacks) return `The agent on ${h.name} is too old for stacks. Update it to the latest tainerhub-agent image.`
  if (h.hello.stacks.error) return h.hello.stacks.error
  return null
}

// Messages Docker and registries give when a pull needs a login (or Docker
// Hub's anonymous rate limit is hit).
const registryAuthPattern = /unauthori[sz]ed|authentication required|pull access denied|access to the resource is denied|no basic auth credentials|denied: |toomanyrequests|rate limit/i

/** True when an error looks like a registry refusing an image pull without a login. */
export const isRegistryAuthError = (text: string | null | undefined) => !!text && registryAuthPattern.test(text)

export const registryHint = 'Private images need a registry login: an admin can add one under Settings → Container registries (a Docker Hub login also lifts its pull rate limits).'

/** errorText plus a pointer to registry logins when the error looks like one. */
export function pullErrorText(e: unknown): string {
  const t = errorText(e)
  return isRegistryAuthError(t) ? `${t}. ${registryHint}` : t
}
