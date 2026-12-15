import { useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { ArrowRightLeft, ChartLine, Clock, Cpu, Database, Download, Eye, EyeOff, HardDrive, HeartPulse, Network, Play, Plug, RotateCw, ScrollText, Settings2, Square, SquareTerminal, Tag, Trash2, Variable, X, type LucideIcon } from 'lucide-react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { api, can, errorText, isStoppable, mem, timeAgo, type Container, type ContainerDetail, type Host } from '../api'
import { addressText, loopback, portMappings } from '../ports'
import { PublishedLink } from './HostPorts'
import { useContainerAction, useContainerDetail, useOpenLogs, useOpenTerminal } from '../fleet'
import { StackButton, StackLink, useStacks } from '../stacks'
import { canManageContainer, ownedProjects } from '../ownership'
import { useFleet } from '../fleet'
import { networkOwner, networkUsers } from '../sharednet'
import { Badge, Button, ErrorNote, IconButton, StatusDot, cx, toneOf, useLayer, useToast } from '../ui'
import { useMe } from './AppLayout'
import { useScreen } from '../screenui'
import { ContainerMoveNotes, MoveContainerDialog, movable } from './MoveContainer'
import { ContainerAutoUpdate } from '../autoupdatesui'
import { TrendCharts } from '../chart'
import { DISK_TIP, bytes, folderNotes, folderText, storageIsPartial, storageOf, storageRows } from '../storage'
import { coreCpu, coresText, cpuDetail, cpuText, hostShare } from '../cpu'
import { hasNet, netNote, netText, noNetText } from '../containernet'

/** Slide-over with everything Docker knows about one container. */
export function DetailsPanel({ container, onClose }: { container: Container; onClose: () => void }) {
  const me = useMe()
  const openLogs = useOpenLogs()
  const { run, pendingId } = useContainerAction()
  const fleet = useFleet()
  const host = fleet.hosts.find((h) => h.id === container.hostId)
  const ncpu = host?.hello?.ncpu
  const shared = { owner: container.networkOf ? (networkOwner(container, fleet.containers)?.name ?? container.networkOf.slice(0, 12)) : undefined, users: networkUsers(container, fleet.containers) }
  const note = netNote(container, shared.owner, shared.users)
  const netTip = 'Bytes per second received (↓) and sent (↑) over its own network interfaces, from the kernel counters. Loopback and VPN tunnels are left out.'
  const q = useContainerDetail(container, 15000)

  // Opened up (a foldable's inner screen, a tablet), the panel docks in the
  // right pane beside the page instead of covering it.
  const screen = useScreen()
  // Half open like a laptop (a fold across the screen): it docks below the
  // fold, with the page above it.
  const below = screen.stacked
  const docked = screen.twoPane || below
  const layer = useRef<HTMLDivElement>(null)
  useLayer(true, layer, onClose, { modal: !docked })

  const d = q.data?.detail
  const running = container.state === 'running'
  const stacks = useStacks()
  // Operators act on any container; power users on their own stacks' only.
  const operator = canManageContainer(me.user, container, ownedProjects(stacks.data, me.user))
  const admin = can(me.user, 'admin')
  const openTerminal = useOpenTerminal()
  const [moving, setMoving] = useState(false)

  return createPortal(
    <div
      ref={layer}
      className={cx('fixed z-40', below ? 'inset-x-0 bottom-0' : 'inset-y-0 right-0', !docked && 'left-0')}
      style={below ? { top: screen.paneTop } : docked ? { left: screen.paneStart } : undefined}
    >
      {!docked && <div className="absolute inset-0 bg-black/50" onClick={onClose} />}
      <aside
        role={docked ? 'complementary' : 'dialog'}
        aria-modal={docked ? undefined : true}
        tabIndex={-1}
        aria-label={`${container.name} details`}
        className={cx(
          'absolute inset-y-0 right-0 flex w-full flex-col bg-panel outline-none',
          below ? 'safe-bottom border-t border-line' : 'safe-top',
          below ? '' : docked ? 'border-l border-line' : 'max-w-xl shadow-2xl shadow-black/70 ring-1 ring-white/15 animate-[slide_180ms_ease-out]',
        )}
        style={{ paddingRight: 'var(--safe-right)' }}
      >
        {/* One scroll area for the whole panel, so on a short screen (a
            foldable opened up, a phone on its side) the actions, gauges and
            storage above don't squeeze History and the rest into a sliver.
            The name and close button stay at the top. */}
        <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
          <div className="sticky top-0 z-10 flex items-start gap-3 bg-panel px-6 pb-3 pt-6">
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2.5">
                <StatusDot tone={toneOf(container.state, container.status)} pulse={running} />
                <h2 className="truncate font-display text-2xl font-bold text-white">{container.name}</h2>
              </div>
              <p className="mt-1 truncate text-sm text-ink-100/60">
                {container.hostName} · {container.status}
              </p>
              {container.project && (
                <div className="mt-1 text-sm text-ink-100/60">
                  <StackLink c={container} onNavigate={onClose} />
                </div>
              )}
            </div>
            <IconButton icon={X} label="Close (Esc)" onClick={onClose} />
          </div>
          <header className="border-b border-white/10 px-6 pb-6">
            <div className="mt-1 flex flex-wrap gap-2">
              <Button icon={ScrollText} onClick={() => openLogs(container)}>
                Logs
              </Button>
              {admin && running && (
                <Button icon={SquareTerminal} onClick={() => openTerminal(container)}>
                  Terminal
                </Button>
              )}
              <StackButton c={container} onNavigate={onClose} />
              {operator &&
                (isStoppable(container) ? (
                  <Button icon={Square} loading={pendingId === container.id} onClick={() => run(container, 'stop')}>
                    Stop
                  </Button>
                ) : (
                  <Button icon={Play} loading={pendingId === container.id} onClick={() => run(container, 'start')}>
                    Start
                  </Button>
                ))}
              {/* A newer image (the UPDATE badge): Pull & recreate, or for
                  TainerHub's own containers, how to update them. */}
              {operator && container.update && (
                <Button
                  icon={Download}
                  disabled={pendingId === container.id}
                  onClick={async () => {
                    // TainerHub's own containers: the dialog may open the Hosts page; close to show it.
                    const from = window.location.pathname
                    await run(container, 'recreate')
                    if (window.location.pathname !== from) onClose()
                  }}
                >
                  Update
                </Button>
              )}
              {operator && (
                <Button icon={RotateCw} variant="primary" disabled={pendingId === container.id} onClick={() => run(container, 'restart')}>
                  Restart
                </Button>
              )}
              {operator && (
                <Button
                  icon={Trash2}
                  variant="dangerGhost"
                  disabled={pendingId === container.id}
                  onClick={async () => {
                    if (await run(container, 'remove')) onClose()
                  }}
                >
                  Remove
                </Button>
              )}
              {admin && movable(container) && (
                <Button icon={ArrowRightLeft} disabled={!host?.online} onClick={() => setMoving(true)}>
                  Move…
                </Button>
              )}
            </div>
            {admin && container.project && !container.name.startsWith('tainerhub') && (
              <p className="mt-3 text-xs text-ink-100/50">It belongs to the compose project {container.project}: to move it to another host, move its stack.</p>
            )}
            {admin && <ContainerMoveNotes c={container} />}
            {admin && (
              <div className="mt-3">
                <ContainerAutoUpdate c={container} />
              </div>
            )}
            {moving && <MoveContainerDialog c={container} onClose={() => setMoving(false)} />}
            {running && (
              <div className="mt-4 grid grid-cols-2 gap-3">
                <Gauge
                  icon={Cpu}
                  label="CPU"
                  value={cpuText(container, ncpu)}
                  pct={Math.min(hostShare(coreCpu(container), ncpu) ?? 0, 100)}
                  note={coreCpu(container) === undefined || !ncpu ? undefined : `${coresText(coreCpu(container))} of ${ncpu}`}
                  title={`${cpuDetail(container, ncpu)}. The share is of the whole host, like its own CPU figure; 1 core busy = 100% in docker stats.`}
                />
                <Gauge
                  icon={HardDrive}
                  label="Memory"
                  value={container.mem_limit ? `${mem(container.mem)} / ${mem(container.mem_limit)}` : mem(container.mem)}
                  pct={container.mem && container.mem_limit ? (container.mem / container.mem_limit) * 100 : 0}
                />
              </div>
            )}
            {running && (
              <div className="mt-3 rounded-md bg-white/[0.05] p-3 ring-1 ring-white/10" title={netTip}>
                <div className="flex items-center justify-between text-xs text-ink-100/60">
                  <span className="flex items-center gap-1.5">
                    <Network className="size-3.5" /> Network
                  </span>
                  <span className="mono text-white">{netText(container)}</span>
                </div>
                {(note || !hasNet(container)) && <p className="mt-1.5 text-xs text-ink-100/50">{note ?? noNetText(host?.load?.noNet)}</p>}
              </div>
            )}
            <div className="mt-3 rounded-md bg-white/[0.05] p-3 ring-1 ring-white/10" title={DISK_TIP}>
              <div className="flex items-center justify-between text-xs text-ink-100/60">
                <span className="flex items-center gap-1.5">
                  <Database className="size-3.5" /> Storage
                </span>
                <span className="mono text-white">
                  {container.size && storageIsPartial(container.size) ? 'at least ' : ''}
                  {bytes(storageOf(container))}
                </span>
              </div>
              <p className="mt-1.5 text-xs text-ink-100/50">
                {container.size
                  ? `Measured ${agoUnix(container.size.at)}`
                  : "Not measured yet. The agent measures a minute after it starts, then every half hour. If this stays, update the host's agent on the Hosts page."}
              </p>
              {container.size && <StorageBreakdown c={container} operator={can(me.user, 'operator')} />}
            </div>
          </header>

          {/* The home indicator's inset is padding inside the scroll area, not
              around it, so the panel reaches the bottom edge and its last
              section scrolls clear of the indicator. */}
          <div className="space-y-4 p-6" style={{ paddingBottom: 'calc(1.5rem + var(--safe-bottom))' }}>
            {q.isPending && <p className="text-sm text-ink-100/60">Loading details…</p>}
            <ErrorNote error={q.isError ? errorText(q.error) : null} />
            <Section icon={ChartLine} title="History" collapsible defaultOpen>
              <TrendCharts hostId={container.hostId} container={container.name} ncpu={ncpu} netNote={note} />
            </Section>
            {d && (
              <>
                <Section icon={Settings2} title="Overview">
                  <KV k="Image" v={<span className="mono break-all">{d.image}</span>} />
                  <KV k="Image ID" v={<span className="mono">{d.imageId.replace('sha256:', '').slice(0, 12)}</span>} />
                  <KV k="Created" v={`${new Date(d.created).toLocaleString()} (${timeAgo(d.created)})`} />
                  {d.state.startedAt && !d.state.startedAt.startsWith('0001') && <KV k="Started" v={timeAgo(d.state.startedAt)} />}
                  {!running && d.state.finishedAt && !d.state.finishedAt.startsWith('0001') && (
                    <KV k="Exited" v={`${timeAgo(d.state.finishedAt)} with code ${d.state.exitCode}${d.state.oomKilled ? ' (out of memory)' : ''}`} />
                  )}
                  <KV k="Restart policy" v={<Badge tone={d.restartPolicy === 'no' || !d.restartPolicy ? 'warn' : 'good'}>{d.restartPolicy || 'no'}{d.maxRetries ? ` · ${d.maxRetries} retries` : ''}</Badge>} />
                  {d.privileged && <KV k="Privileged" v={<Badge tone="bad">yes</Badge>} />}
                  {(d.memoryLimit || d.nanoCpus) && (
                    <KV k="Limits" v={[d.nanoCpus ? `${d.nanoCpus / 1e9} CPUs` : '', d.memoryLimit ? mem(d.memoryLimit) : ''].filter(Boolean).join(' · ')} />
                  )}
                  {(d.entrypoint?.length || d.cmd?.length) && (
                    <KV
                      k="Command"
                      v={
                        <span className="mono break-all text-xs">
                          {[...(d.entrypoint ?? []), ...(d.cmd ?? [])].join(' ')}
                          {!q.data?.envRevealed && (d.entrypoint?.length ?? 0) + (d.cmd?.length ?? 0) > 1 && (
                            <span className="ml-2 font-sans text-ink-100/50">(arguments hidden for your role)</span>
                          )}
                        </span>
                      }
                    />
                  )}
                  {d.state.error && <KV k="Error" v={<span className="text-rose-300">{d.state.error}</span>} />}
                </Section>

                {d.state.health && (
                  <Section icon={HeartPulse} title="Health check" right={<Badge tone={d.state.health.status === 'healthy' ? 'good' : d.state.health.status === 'starting' ? 'warn' : 'bad'}>{d.state.health.status}</Badge>}>
                    <HealthLog health={d.state.health} />
                  </Section>
                )}

                <PortsSection d={d} host={host} running={running} shared={shared} />

                <Section icon={Network} title="Networking" right={<span className="text-xs text-ink-100/50">{d.networkMode}</span>}>
                  {d.networks.map((n) => (
                    <KV key={n.name} k={n.name} v={<span className="mono text-xs">{n.ip || '–'}</span>} />
                  ))}
                  {d.networks.length === 0 && <p className="text-sm text-ink-100/50">No networks.</p>}
                </Section>

                <Section icon={HardDrive} title="Mounts">
                  {d.mounts.length === 0 && <p className="text-sm text-ink-100/50">No volumes or bind mounts.</p>}
                  <ul className="space-y-2">
                    {d.mounts.map((m, i) => (
                      <li key={i} className="rounded-[3px] bg-black/30 p-3 text-xs ring-1 ring-white/[0.07]">
                        <div className="flex items-center gap-2">
                          <Badge tone={m.type === 'volume' ? 'accent' : 'info'}>{m.type}</Badge>
                          {m.type === 'bind' && container.size?.folders?.find((f) => f.path === m.source)?.network && <Badge tone="info">network share</Badge>}
                          {!m.rw && <Badge tone="warn">read-only</Badge>}
                          <span className="mono ml-auto truncate text-white">{m.destination}</span>
                        </div>
                        <div className="mt-1.5 flex items-baseline gap-2">
                          <span className="mono min-w-0 flex-1 truncate text-ink-100/60" title={m.source}>
                            {m.name || m.source}
                          </span>
                          {m.type === 'bind' && <BindSize c={container} path={m.source} />}
                        </div>
                      </li>
                    ))}
                  </ul>
                </Section>

                <EnvSection env={d.env ?? []} revealed={!!q.data?.envRevealed} />

                {d.labels && Object.keys(d.labels).length > 0 && (
                  <Section icon={Tag} title="Labels" collapsible>
                    <div className="space-y-1">
                      {Object.entries(d.labels)
                        .sort(([a], [b]) => a.localeCompare(b))
                        .map(([k, v]) => (
                          <div key={k} className="mono text-[11px] leading-relaxed">
                            <span className="text-cyan-300">{k}</span>
                            <span className="text-ink-100/40">=</span>
                            <span className="break-all text-ink-100/80">{v}</span>
                          </div>
                        ))}
                    </div>
                    {!q.data?.envRevealed && <p className="mt-2 text-xs text-ink-100/40">Labels can hold credentials (e.g. reverse-proxy auth), so most values are hidden for your role; admins see them.</p>}
                  </Section>
                )}

                <p className="mono flex items-center gap-1.5 text-[11px] text-ink-100/40">
                  <Clock className="size-3" /> ID {d.id.slice(0, 12)} · refreshed every 15 s
                </p>
              </>
            )}
  </div>
        </div>
      </aside>
    </div>,
    document.body,
  )
}

function Gauge({ icon: Icon, label, value, pct, note, title }: { icon: LucideIcon; label: string; value: string; pct: number; note?: string; title?: string }) {
  return (
    <div className="flex flex-col rounded-md bg-white/[0.05] p-3 ring-1 ring-white/10" title={title}>
      {/* The value never breaks inside ("49 MB / 14.7 GB"): when the card is
          too narrow for both, it moves under the label. */}
      <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-0.5 text-xs text-ink-100/60">
        <span className="flex items-center gap-1.5">
          <Icon className="size-3.5" /> {label}
        </span>
        <span className="mono ml-auto whitespace-nowrap text-white">{value}</span>
      </div>
      {note && <div className="mono mt-0.5 text-right text-[11px] text-ink-100/50">{note}</div>}
      {/* At the bottom, so side-by-side gauges line up when one value wrapped. */}
      <div className="mt-auto pt-2">
        <div className="h-1.5 overflow-hidden rounded-[2px] bg-white/10">
          <div className="h-full bg-lime-400 transition-all duration-700" style={{ width: `${Math.max(pct, 2)}%` }} />
        </div>
      </div>
    </div>
  )
}

function Section({ icon: Icon, title, right, children, collapsible, defaultOpen }: { icon: LucideIcon; title: string; right?: ReactNode; children: ReactNode; collapsible?: boolean; defaultOpen?: boolean }) {
  const [open, setOpen] = useState(!collapsible || !!defaultOpen)
  return (
    <section className="rounded-md bg-white/[0.04] p-4 ring-1 ring-white/10">
      {/* The header's own controls (e.g. "Show values") sit beside the toggle,
          not inside it: clicks inside a disabled button never fire. */}
      <div className="flex w-full items-center gap-2">
        <button disabled={!collapsible} onClick={() => setOpen((o) => !o)} className="flex min-w-0 flex-1 items-center gap-2 text-left">
          <Icon className="size-4 shrink-0 text-lime-300" />
          <h3 className="font-display font-bold text-white">{title}</h3>
          {!right && collapsible && <span className="ml-auto text-xs text-ink-100/50">{open ? 'hide' : 'show'}</span>}
        </button>
        {right && <span className="shrink-0">{right}</span>}
      </div>
      {open && <div className="mt-3">{children}</div>}
    </section>
  )
}

/** The container's published ports (host address and port → its port) and the ones it only exposes. */
function PortsSection({ d, host, running, shared }: { d: ContainerDetail; host?: Host; running: boolean; shared: { owner?: string; users: string[] } }) {
  const all = portMappings(d.ports)
  const published = all.filter((m) => m.hostPort)
  const exposed = all.filter((m) => !m.hostPort)
  return (
    <Section icon={Plug} title="Ports" right={published.length > 0 && <span className="text-xs text-ink-100/50">{published.length} published</span>}>
      {d.networkMode === 'host' && <p className="mb-2 text-sm text-ink-100/60">It uses the host's network, so it listens on the host's ports directly, without publishing them.</p>}
      {shared.owner && (
        <p className="mb-2 text-sm text-ink-100/60">
          It runs in <span className="text-white">{shared.owner}</span>'s network, so it's reached on the ports published on {shared.owner} and its traffic goes wherever {shared.owner} sends it (a VPN, say).
        </p>
      )}
      {shared.users.length > 0 && (
        <p className="mb-2 text-sm text-ink-100/60">
          {shared.users.join(', ')} {shared.users.length === 1 ? 'runs' : 'run'} in this container's network: {shared.users.length === 1 ? 'its' : 'their'} ports are published here.
        </p>
      )}
      {published.length > 0 && (
        <ul className="divide-y divide-white/[0.05]">
          {published.map((m) => (
            <li key={m.container + m.hostPort} className="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 py-1.5 text-sm">
              <span className="mono text-lime-200">
                {m.addresses.length === 1 && <span className="text-ink-100/70">{m.addresses[0].includes(':') ? `[${m.addresses[0]}]` : m.addresses[0]}:</span>}
                <PublishedLink hostPort={m.hostPort!} addresses={m.addresses} host={host} /> <span className="text-ink-100/50">→</span> {m.container}
              </span>
              <span className="text-xs text-ink-100/55">{m.addresses.length === 1 ? (loopback(m.addresses[0]) ? 'this host only' : 'this address only') : addressText(m.addresses)}</span>
            </li>
          ))}
        </ul>
      )}
      {published.length > 0 && !running && <p className="mt-2 text-xs text-ink-100/50">Stopped: it takes these host ports when it starts.</p>}
      {exposed.length > 0 && (
        <p className={cx('text-xs text-ink-100/55', published.length > 0 && 'mt-2')}>
          {published.length > 0 ? 'Also exposed, not published: ' : 'Exposed, not published: '}
          <span className="mono">{exposed.map((m) => m.container).join(', ')}</span>
        </p>
      )}
      {all.length === 0 && d.networkMode !== 'host' && !shared.owner && <p className="text-sm text-ink-100/50">No published ports.</p>}
    </Section>
  )
}

function KV({ k, v }: { k: string; v: ReactNode }) {
  return (
    <div className="flex gap-4 border-b border-white/[0.05] py-1.5 text-sm last:border-0">
      <span className="w-32 shrink-0 text-ink-100/55">{k}</span>
      <span className="min-w-0 flex-1 text-ink-50">{v}</span>
    </div>
  )
}

function EnvSection({ env, revealed }: { env: string[]; revealed: boolean }) {
  const [show, setShow] = useState(false)
  if (env.length === 0) return null
  return (
    <Section
      icon={Variable}
      title="Environment"
      right={
        revealed ? (
          <button onClick={() => setShow((s) => !s)} className="flex items-center gap-1 text-xs text-lime-300 hover:text-lime-200">
            {show ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />} {show ? 'Hide values' : 'Show values'}
          </button>
        ) : (
          <span className="text-xs text-ink-100/50">values visible to admins</span>
        )
      }
    >
      <div className="space-y-1">
        {env.map((e, i) => {
          const [k, ...rest] = e.split('=')
          const v = rest.join('=')
          return (
            <div key={i} className="mono flex gap-1 text-[11px] leading-relaxed">
              <span className="shrink-0 text-emerald-300">{k}</span>
              <span className="text-ink-100/40">=</span>
              <span className={cx('break-all', show ? 'text-ink-100/80' : 'select-none text-ink-100/40')}>{show ? v : v ? '••••••••' : revealed ? '' : '••••••••'}</span>
            </div>
          )
        })}
      </div>
      {!revealed && <p className="mt-2 text-xs text-ink-100/40">Secrets often live in environment variables, so the hub only sends the values to admins.</p>}
    </Section>
  )
}


/** "3 minutes ago" from Unix seconds. */
function agoUnix(at: number): string {
  return timeAgo(new Date(at * 1000).toISOString())
}

/**
 * Every part of a container's storage, adding up to the total: what it
 * wrote, each volume and each host folder (with when folders were measured),
 * and a button to measure the folders now.
 */
function StorageBreakdown({ c, operator }: { c: Container; operator: boolean }) {
  const qc = useQueryClient()
  const toast = useToast()
  const measure = useMutation({
    mutationFn: () => api(`/api/hosts/${c.hostId}/containers/${encodeURIComponent(c.id)}/measure-folders`, { method: 'POST' }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['containers'] }),
    onError: (e) => toast('bad', `Couldn't measure: ${errorText(e)}`),
  })
  const rows = storageRows(c.size!)
  const hasFolders = rows.some((r) => r.kind === 'folder')
  return (
    <div className="mt-2 border-t border-white/[0.07] pt-2 text-xs">
      <ul className="space-y-1">
        {rows.map((r) => (
          <li key={r.key} className="flex flex-wrap items-baseline gap-x-2">
            <span className={cx('min-w-0 flex-1 truncate text-ink-100/70', r.kind !== 'rw' && 'mono')} title={r.label}>
              {r.label}
            </span>
            <span className={cx('mono', r.network ? 'text-ink-100/50' : 'text-white')}>{r.text}</span>
            {r.at ? <span className="w-full text-right text-ink-100/40 sm:w-auto">{r.network ? 'checked' : 'measured'} {agoUnix(r.at)}</span> : null}
            {r.path && (
              <span className="mono w-full break-all pl-3 text-ink-100/40" title="Where Docker keeps this volume's files on the host">
                {r.path}
              </span>
            )}
            {r.notes.map((n) => (
              <span key={n} className="w-full text-ink-100/50">
                {n}
              </span>
            ))}
          </li>
        ))}
      </ul>
      {hasFolders && (
        <div className="mt-2 flex flex-wrap items-center justify-between gap-2 text-ink-100/40">
          <span>Host folders are measured every 6 hours. Only this host's own disk counts, not network shares.</span>
          {operator && (
            <button
              onClick={() => measure.mutate()}
              disabled={measure.isPending}
              className="flex items-center gap-1 font-medium text-lime-300 hover:text-lime-200 disabled:opacity-60"
            >
              <RotateCw className={cx('size-3', measure.isPending && 'animate-spin')} />
              {measure.isPending ? 'Measuring…' : 'Measure now'}
            </button>
          )}
        </div>
      )}
    </div>
  )
}

/** A bind mount's measured size, if the agent measures it. */
function BindSize({ c, path }: { c: Container; path: string }) {
  const f = c.size?.folders?.find((x) => x.path === path)
  if (!f) return null
  return (
    <span className="mono shrink-0 text-ink-100/80" title={[f.at ? `Measured ${agoUnix(f.at)}` : '', ...folderNotes(f)].filter(Boolean).join(' ')}>
      {f.network ? 'not counted' : folderText(f)}
    </span>
  )
}

type Health = NonNullable<ContainerDetail['state']['health']>

/** "every 30s": the usual gap between the checks Docker kept, or nothing with fewer than two. */
function checkEvery(log: Health['log']): string | null {
  const t = log.map((p) => new Date(p.start).getTime()).filter((n) => !Number.isNaN(n)).sort((a, b) => a - b)
  const gaps = t.slice(1).map((n, i) => n - t[i]).sort((a, b) => a - b)
  if (gaps.length === 0) return null
  const s = Math.round(gaps[Math.floor(gaps.length / 2)] / 1000)
  if (s <= 0) return null
  return s < 120 ? `every ${s}s` : `every ${Math.round(s / 60)} min`
}

/**
 * Docker keeps a container's last five checks. While they all pass, one line
 * says so (tap to see them); when any failed, failures come first, with
 * their output, since that's what tells you why.
 */
function HealthLog({ health }: { health: Health }) {
  const [open, setOpen] = useState(false)
  const log = [...(health.log ?? [])].reverse()
  const failed = log.filter((p) => p.exitCode !== 0)
  const every = checkEvery(log)
  const shown = failed.length > 0 ? [...failed, ...(open ? log.filter((p) => p.exitCode === 0) : [])] : open ? log : []

  return (
    <div className="space-y-2">
      {health.failingStreak > 0 && <p className="text-sm text-rose-300">Failed {health.failingStreak} times in a row.</p>}
      {log.length === 0 ? (
        <p className="text-sm text-ink-100/50">No checks yet.</p>
      ) : (
        <button type="button" onClick={() => setOpen((o) => !o)} className="flex w-full flex-wrap items-center gap-x-2 gap-y-0.5 text-left text-sm" aria-expanded={open}>
          <span className={failed.length === 0 ? 'text-emerald-300' : 'text-rose-300'}>
            {failed.length === 0 ? `✓ Last ${log.length === 1 ? 'check' : `${log.length} checks`} passed` : `${failed.length} of last ${log.length} failed`}
          </span>
          <span className="text-xs text-ink-100/50">
            {[every, `last ${timeAgo(log[0].start)}`].filter(Boolean).join(' · ')}
          </span>
          {(failed.length === 0 || failed.length < log.length) && (
            <span className="ml-auto text-xs text-ink-100/50">{open ? 'Hide' : failed.length === 0 ? 'Show' : 'Show passed'}</span>
          )}
        </button>
      )}
      {shown.length > 0 && (
        <ul className="space-y-2">
          {shown.map((p) => (
            <li key={p.start} className="rounded-[3px] bg-black/30 p-3 ring-1 ring-white/[0.07]">
              <div className="flex items-center justify-between text-xs">
                <span className={p.exitCode === 0 ? 'text-emerald-300' : 'text-rose-300'}>{p.exitCode === 0 ? 'passed' : `failed (exit ${p.exitCode})`}</span>
                <span className="text-ink-100/50">{timeAgo(p.start)}</span>
              </div>
              {p.output.trim() && <pre className="mono mt-1.5 max-h-24 overflow-auto whitespace-pre-wrap break-all text-[11px] text-ink-100/70">{p.output.trim()}</pre>}
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
