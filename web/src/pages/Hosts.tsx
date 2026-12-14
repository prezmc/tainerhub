import { lazy, Suspense, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ChartLine, Clock, Cpu, Ellipsis, KeyRound, Layers, MemoryStick, MonitorCog, Pencil, Plus, Server, ShieldCheck, Trash2 } from 'lucide-react'
import { api, bytes, can, errorText, hostAddress, stackProblem, timeAgo, type GPU, type Hardware, type Host, type MemoryModules, type JoinTokenResponse } from '../api'
import { Badge, Button, Card, CopyButton, EmptyState, ErrorNote, IconButton, Input, Menu, Modal, PageHeader, StatusDot, cx, useConfirm, useToast } from '../ui'
import { useMe } from './AppLayout'
import { hubAdmin } from '../hostscope'
import { useHostsQuery } from '../fleet'
import { HostPortsButton } from './HostPorts'

// Admins only: load the updates card when it's shown.
const UpdatesCard = lazy(() => import('./Updates').then((m) => ({ default: m.UpdatesCard })))
import { LoadBars } from '../placement'
import { NET_MOUNT, netMountAdded, offerNetMount } from '../netmount'
import { Sparkline, TrendCharts } from '../chart'
import { freshness, type TrendSeries } from '../trends'
import { directAlternative, joinCommand } from '../join'

export function HostsPage() {
  const me = useMe()
  const qc = useQueryClient()
  const toast = useToast()
  const confirm = useConfirm()
  const admin = can(me.user, 'admin')
  // Adding, renaming and removing hosts is hub-wide: admins with every host.
  const hostsAdmin = hubAdmin(me.user)
  const hosts = useHostsQuery()
  // Each host's last 2 days for the small charts (one request for all).
  const trends = useQuery({ queryKey: ['host-trends'], queryFn: () => api<Record<string, TrendSeries>>('/api/trends/hosts?range=2d&points=96'), refetchInterval: 300000 })
  const [adding, setAdding] = useState(false)
  const [name, setName] = useState('')
  // Agents dial the hub directly (not through a reverse proxy) on port 7443.
  // The hub lists the addresses it knows, best first: TAINERHUB_AGENT_ADDR,
  // the ones connected agents use, the last one chosen, this page's address
  // (never the reverse proxy). The best one is pre-selected.
  const [agentAddr, setAgentAddr] = useState('')
  const [addrOptions, setAddrOptions] = useState<AddrOption[] | null>(null)
  const [reissuing, setReissuing] = useState<Host | null>(null)
  const openAdd = async (forHost?: Host) => {
    if (forHost) setReissuing(forHost)
    else setAdding(true)
    setError(null)
    setAddrOptions(null)
    try {
      const d = await api<{ agentAddr: string; options: AddrOption[] }>('/api/hosts/agent-addr')
      setAddrOptions(d.options ?? [])
      setAgentAddr(d.agentAddr)
    } catch {
      setAddrOptions([])
    }
  }
  const [join, setJoin] = useState<JoinTokenResponse | null>(null)
  const [error, setError] = useState<string | null>(null)

  const create = useMutation({
    mutationFn: () => api<JoinTokenResponse>('/api/hosts', { method: 'POST', body: { name: name.trim(), agentAddr: agentAddr.trim() } }),
    onSuccess: (res) => {
      setAdding(false)
      setName('')
      setJoin(res)
      qc.invalidateQueries({ queryKey: ['hosts'] })
    },
    onError: (e) => setError(errorText(e)),
  })
  const reissue = useMutation({
    mutationFn: (h: Host) => api<JoinTokenResponse>(`/api/hosts/${h.id}/token`, { method: 'POST', body: { agentAddr: agentAddr.trim() } }),
    onSuccess: (res) => {
      setReissuing(null)
      setJoin(res)
    },
    onError: (e) => setError(errorText(e)),
  })
  const [renaming, setRenaming] = useState<Host | null>(null)
  const [newName, setNewName] = useState('')
  const [renameError, setRenameError] = useState<string | null>(null)
  const rename = useMutation({
    mutationFn: () => api(`/api/hosts/${renaming!.id}`, { method: 'PUT', body: { name: newName.trim() } }),
    onSuccess: () => {
      toast('good', `Renamed to ${newName.trim()}`)
      setRenaming(null)
      qc.invalidateQueries({ queryKey: ['hosts'] })
    },
    onError: (e) => setRenameError(errorText(e)),
  })
  const remove = useMutation({
    mutationFn: (h: Host) => api(`/api/hosts/${h.id}`, { method: 'DELETE' }),
    onSuccess: (_, h) => {
      toast('good', `${h.name} removed`)
      qc.invalidateQueries({ queryKey: ['hosts'] })
    },
    onError: (e) => toast('bad', errorText(e)),
  })

  const askRemove = async (h: Host) => {
    const ok = await confirm({
      title: `Remove ${h.name}?`,
      body: 'Its agent is disconnected immediately and its certificate stops working. Containers on the host keep running, but the stacks TainerHub saved for it are deleted from TainerHub. To add it back, create the host again and re-run the agent.',
      confirm: 'Remove host',
      danger: true,
    })
    if (ok) remove.mutate(h)
  }

  const online = hosts.data?.filter((h) => h.online).length ?? 0
  const addrInput = <AgentAddrPicker value={agentAddr} onChange={setAgentAddr} options={addrOptions} />

  return (
    <div>
      <PageHeader title="Hosts" subtitle={hosts.data ? `${online} of ${hosts.data.length} connected` : undefined}>
        {hostsAdmin && (
          <Button
            variant="primary"
            icon={Plus}
            onClick={() => openAdd()}
          >
            Add host
          </Button>
        )}
      </PageHeader>

      {admin && (
        <Suspense fallback={null}>
          <UpdatesCard />
        </Suspense>
      )}
      {hosts.isError && !hosts.data ? (
        <ErrorNote error={`Couldn't load hosts: ${errorText(hosts.error)}`} />
      ) : hosts.data?.length === 0 ? (
        <EmptyState icon={Server} title="No hosts yet">
          Add a host to get a one-time join token and a ready-made compose file for its agent.
        </EmptyState>
      ) : (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
          {hosts.data?.map((h) => (
            <HostCard
              key={h.id}
              h={h}
              trend={trends.data?.[h.id]}
              admin={hostsAdmin}
              onToken={() => openAdd(h)}
              onRemove={() => askRemove(h)}
              onRename={() => {
                setRenaming(h)
                setNewName(h.name)
                setRenameError(null)
              }}
            />
          ))}
        </div>
      )}

      <Modal open={adding} onClose={() => setAdding(false)} title="Add a host">
        <form
          className="space-y-4"
          onSubmit={(e) => {
            e.preventDefault()
            setError(null)
            create.mutate()
          }}
        >
          <Input label="Name" placeholder="server-2" value={name} onChange={(e) => setName(e.target.value)} autoFocus required maxLength={64} hint="How this server appears in TainerHub." />
          {addrInput}
          <ErrorNote error={error} />
          <div className="flex justify-end gap-2">
            <Button type="button" variant="ghost" onClick={() => setAdding(false)}>
              Cancel
            </Button>
            <Button variant="primary" icon={KeyRound} loading={create.isPending}>
              Create join token
            </Button>
          </div>
        </form>
      </Modal>

      <Modal open={!!reissuing} onClose={() => setReissuing(null)} title={reissuing ? `New join token for ${reissuing.name}` : ''}>
        <form
          className="space-y-4"
          onSubmit={(e) => {
            e.preventDefault()
            setError(null)
            if (reissuing) reissue.mutate(reissuing)
          }}
        >
          <p className="text-sm text-ink-100/70">The old token stops working. Run the new command on {reissuing?.name}.</p>
          {addrInput}
          <ErrorNote error={error} />
          <div className="flex justify-end gap-2">
            <Button type="button" variant="ghost" onClick={() => setReissuing(null)}>
              Cancel
            </Button>
            <Button variant="primary" icon={KeyRound} loading={reissue.isPending}>
              Create join token
            </Button>
          </div>
        </form>
      </Modal>

      <Modal open={!!renaming} onClose={() => setRenaming(null)} title={renaming ? `Rename ${renaming.name}` : ''}>
        <form
          className="space-y-4"
          onSubmit={(e) => {
            e.preventDefault()
            setRenameError(null)
            rename.mutate()
          }}
        >
          <Input label="Name" value={newName} onChange={(e) => setNewName(e.target.value)} autoFocus required maxLength={64} hint="Only changes how it's shown in TainerHub; nothing changes on the server." />
          <ErrorNote error={renameError} />
          <div className="flex justify-end gap-2">
            <Button type="button" variant="ghost" onClick={() => setRenaming(null)}>
              Cancel
            </Button>
            <Button variant="primary" icon={Pencil} loading={rename.isPending} disabled={!newName.trim() || newName.trim() === renaming?.name}>
              Rename
            </Button>
          </div>
        </form>
      </Modal>

      <Modal open={!!join} onClose={() => setJoin(null)} title={join ? `Connect ${join.host.name}` : ''} wide>
        {join && <JoinInstructions join={join} />}
      </Modal>
    </div>
  )
}

function HostCard({ h, trend, admin, onToken, onRemove, onRename }: { h: Host; trend?: TrendSeries; admin: boolean; onToken: () => void; onRemove: () => void; onRename: () => void }) {
  const [history, setHistory] = useState(false)
  const addNetMount = useNetMount(h)
  const stopped = h.containers - h.running
  const pct = h.containers ? Math.round((h.running / h.containers) * 100) : 0
  return (
    <Card className={cx('@container relative p-5 transition hover:ring-lime-400/30', !h.online && 'opacity-80')}>
      <div className={cx('pointer-events-none absolute left-0 top-0 h-[2px] w-16', h.online ? 'bg-lime-400' : 'bg-ink-600')} />
      <div className="flex items-start gap-3">
        <div className={cx('rounded-[3px] p-2.5 ring-1 ring-inset', h.online ? 'bg-emerald-500/10 text-emerald-300 ring-emerald-500/20' : 'bg-white/[0.04] text-ink-100/50 ring-white/10')}>
          <Server className="size-5" />
        </div>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <Link to="/containers" search={{ host: h.id }} className="min-w-0 hover:text-lime-200 hover:underline" title={`Show ${h.name}'s containers`}>
              <h2 className="truncate text-base font-semibold text-white hover:text-lime-200">{h.name}</h2>
            </Link>
            <StatusDot tone={h.online ? 'good' : 'idle'} pulse={h.online} />
            <KindBadge hw={h.hello?.hardware} />
          </div>
          <p className="truncate text-xs text-ink-100/50">
            {h.hello ? [hostAddress(h), h.hello.os, h.hello.arch].filter(Boolean).join(' · ') : h.enrolledAt ? `Last seen ${timeAgo(h.lastSeenAt)}` : 'Waiting for its agent to connect'}
          </p>
        </div>
        {admin && (
          <Menu
            trigger={(toggle, menu) => <IconButton {...menu} icon={Ellipsis} label="Host actions" onClick={toggle} />}
            items={[
              { label: 'Rename', icon: Pencil, onClick: onRename },
              { label: 'New join token', icon: KeyRound, onClick: onToken },
              { label: 'Remove host', icon: Trash2, onClick: onRemove, danger: true },
            ]}
          />
        )}
      </div>

      {h.online && h.hello ? (
        <>
          <div className="mt-5 flex items-center gap-4">
            <Link to="/containers" search={{ host: h.id }} title={`Show ${h.name}'s containers`} className="rounded-full transition hover:brightness-125">
              <Ring pct={pct} />
            </Link>
            <div className="space-y-1 text-sm">
              <div>
                <Link to="/containers" search={{ host: h.id, view: 'running' }} className="hover:underline">
                  <span className="font-semibold tabular-nums text-white">{h.running}</span> <span className="text-ink-100/60">running</span>
                </Link>
              </div>
              <div className="text-ink-100/50">
                <Link to="/containers" search={{ host: h.id, view: 'stopped' }} className="hover:text-white hover:underline">
                  <span className="tabular-nums">{stopped}</span> stopped
                </Link>
                {h.unhealthy > 0 && (
                  <Badge tone="bad" className="ml-2">
                    {h.unhealthy} unhealthy
                  </Badge>
                )}
              </div>
              <div className="text-ink-100/50">
                <HostPortsButton h={h} />
              </div>
            </div>
          </div>
          <dl className="mt-5 grid grid-cols-3 gap-2 border-t border-white/[0.06] pt-4 text-xs">
            <Fact icon={Cpu} tint="text-lime-400" label="CPU" value={`${h.hello.ncpu} cores`} />
            <Fact icon={MemoryStick} tint="text-cyan-400" label="Memory" value={bytes(h.hello.mem_total)} />
            <Fact icon={ShieldCheck} tint="text-emerald-400" label="Docker" value={h.hello.docker_version} />
          </dl>
          <HardwareLines hw={h.hello.hardware} />
          {h.load && (
            <LoadBars
              load={h.load}
              memTotal={h.hello.mem_total}
              onAddNetMount={offerNetMount(admin, h.online, h.load) ? addNetMount.run : undefined}
              addingNetMount={addNetMount.busy}
            />
          )}
          <HostSparks h={h} trend={trend} onOpen={() => setHistory(true)} />
          {stackProblem(h) && (
            <p className="mt-4 flex items-start gap-2 rounded-[3px] bg-amber-500/10 px-3 py-2 text-xs leading-relaxed text-amber-100 ring-1 ring-inset ring-amber-500/20">
              <Layers className="mt-0.5 size-3.5 shrink-0" />
              <span>Stacks unavailable: {stackProblem(h)}</span>
            </p>
          )}
        </>
      ) : (
        <div className="mt-5 flex items-center gap-2 rounded-[3px] bg-white/[0.03] px-3 py-2.5 text-xs text-ink-100/60 ring-1 ring-inset ring-white/[0.06]">
          <Clock className="size-3.5 shrink-0" />
          {h.enrolledAt ? 'Agent offline. Check docker logs tainerhub-agent on this host.' : 'Run the agent with its join token to connect.'}
        </div>
      )}
      {!h.online && h.enrolledAt && trend && <HostSparks h={h} trend={trend} onOpen={() => setHistory(true)} />}
      <Modal open={history} onClose={() => setHistory(false)} title={`${h.name}: history`} wide>
        {history && <TrendCharts hostId={h.id} />}
      </Modal>
    </Card>
  )
}

/**
 * Adds the host's /proc, read-only, to a host's agent (in a
 * compose.override.yml TainerHub writes, next to the agent's compose file),
 * then waits for the agent to come back seeing the host's network.
 */
function useNetMount(h: Host) {
  const qc = useQueryClient()
  const toast = useToast()
  const confirm = useConfirm()
  const [busy, setBusy] = useState(false)
  const run = async () => {
    const ok = await confirm({
      title: `Show ${h.name}'s network?`,
      body: (
        <>
          The agent runs in a container with its own network, so it can't see the host's traffic. This adds one read-only mount (
          <code className="mono text-lime-300">/proc</code>, where the kernel keeps the host's network counters) in a <code className="mono text-lime-300">compose.override.yml</code> next to the agent's
          compose file, keeping any mount TainerHub added there before, then restarts only the agent. It first checks that this server's Docker allows the mount, and puts things back if the agent doesn't start with it. Your other containers aren't touched.
        </>
      ),
      confirm: 'Add the mount',
    })
    if (!ok) return
    setBusy(true)
    const requestedAt = Date.now()
    try {
      await api(`/api/hosts/${h.id}/network-mount`, { method: 'POST' })
      const deadline = Date.now() + 90_000
      while (Date.now() < deadline) {
        await new Promise((r) => setTimeout(r, 3000))
        const now = await api<Host[]>('/api/hosts').catch(() => null)
        if (now && netMountAdded(now.find((x) => x.id === h.id)?.load, requestedAt)) {
          qc.setQueryData(['hosts'], now)
          toast('good', `${h.name} now sees its network; figures appear with the next sample`)
          return
        }
      }
      toast('bad', `${h.name}'s agent didn't come back with the mount. If compose.override.yml was already there, add "- ${NET_MOUNT}" under the agent's volumes yourself.`)
    } catch (e) {
      toast('bad', errorText(e))
    } finally {
      setBusy(false)
    }
  }
  return { run, busy }
}

/**
 * The last 2 days of CPU, memory, disk and network, and a button for the
 * full charts. Four across on a wide card, two by two on a narrow one.
 */
function HostSparks({ h, trend, onOpen }: { h: Host; trend?: TrendSeries; onOpen: () => void }) {
  return (
    <div className="mt-4 border-t border-white/[0.06] pt-3">
      <div className="flex items-center justify-between text-xs text-ink-100/50">
        <span title={trend ? freshness(trend) : undefined}>Last 2 days</span>
        <button onClick={onOpen} className="flex items-center gap-1 text-lime-300 hover:text-lime-200 hover:underline" aria-label={`${h.name}: history charts`}>
          <ChartLine className="size-3.5" /> History
        </button>
      </div>
      <div className="mt-1.5 grid grid-cols-2 gap-x-3 gap-y-2 text-[10px] text-ink-100/50 @sm:grid-cols-4">
        {(
          [
            ['cpu', 'CPU', true, undefined],
            ['mem', 'Memory', false, undefined],
            ['disk', 'Disk used', false, undefined],
            ['rx', 'Network', false, 'tx'],
          ] as const
        ).map(([m, label, percent, also]) => (
          <div key={m} className="min-w-0">
            <div className="flex items-baseline justify-between gap-1">
              {label}
              {also && (
                <span className="truncate" aria-hidden>
                  <span className="text-lime-300">↓</span> <span className="text-cyan-300">↑</span>
                </span>
              )}
            </div>
            <Sparkline
              s={trend}
              metric={m}
              also={also}
              percent={percent}
              label={also ? `${h.name} network received and sent over the last 2 days` : `${h.name} ${label.toLowerCase()} over the last 2 days`}
            />
          </div>
        ))}
      </div>
    </div>
  )
}

const KIND: Record<NonNullable<Hardware['kind']>, string> = { physical: 'Physical', vm: 'VM', container: 'Container' }

/** Physical, VM or container, at a glance beside the name. */
function KindBadge({ hw }: { hw?: Hardware }) {
  if (!hw?.kind) return null
  const label = hw.kind === 'container' && hw.platform ? hw.platform : KIND[hw.kind]
  const title =
    hw.kind === 'physical'
      ? 'Runs directly on its own hardware'
      : hw.kind === 'vm'
        ? `A virtual machine${hw.platform ? ` on ${hw.platform}` : ''}`
        : `A ${hw.platform ?? 'system'} container sharing its host's kernel`
  return (
    <span className="shrink-0" title={title}>
      <Badge tone={hw.kind === 'physical' ? 'accent' : 'idle'}>{label}</Badge>
    </span>
  )
}

/** "Intel(R) Core(TM) i5-8500T CPU @ 2.10GHz" → "Intel Core i5-8500T @ 2.10GHz". */
export const cpuName = (s: string) =>
  s
    .replace(/\((R|TM|tm)\)/g, '')
    .replace(/\s+\d+-Core Processor$/, '')
    .replace(/\s+(CPU|Processor)(?=\s+@|$)/, '')
    .replace(/\s+/g, ' ')
    .trim()

const FIRMWARE_MOUNT = '/sys/firmware:/host/sys/firmware:ro'

/** "DDR4-3200 · 2 × 16 GB SO-DIMM · 2 of 2 slots · ECC". */
export function memoryText(m: MemoryModules): string {
  const each = m.total / m.modules
  const even = Number.isInteger(each) && m.modules > 1
  return [
    m.speed ? `${m.type}-${m.speed}` : m.type,
    [even ? `${m.modules} × ${bytes(each)}` : `${plural(m.modules, 'module')}, ${bytes(m.total)}`, m.form].filter(Boolean).join(' '),
    m.slots ? `${m.modules} of ${plural(m.slots, 'slot')}` : '',
    m.ecc ? 'ECC' : '',
  ]
    .filter(Boolean)
    .join(' · ')
}

/** "NVIDIA GeForce RTX 3060", "Intel graphics (i915)", "ASPEED (management console)". */
export function gpuText(g: GPU): string {
  if (g.management) return `${g.vendor} (management console)`
  const name = g.model || `${g.vendor} graphics`
  return [name, g.driver && !g.model ? `(${g.driver})` : '', g.vram ? `· ${bytes(g.vram)}` : ''].filter(Boolean).join(' ')
}

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? '' : 's'}`

/** The machine and its CPU, under the figures. */
function HardwareLines({ hw }: { hw?: Hardware }) {
  if (!hw) return null
  const model = [hw.vendor, hw.product].filter(Boolean).join(' ')
  const machine =
    hw.kind === 'vm'
      ? ['Virtual machine', hw.platform].filter(Boolean).join(' · ')
      : hw.kind === 'container'
        ? [`${hw.platform ?? 'System'} container`, model && `on ${model}`].filter(Boolean).join(' · ')
        : [hw.kind === 'physical' ? 'Physical' : '', model].filter(Boolean).join(' · ')
  const counts = [
    hw.sockets && hw.sockets > 1 ? plural(hw.sockets, 'socket') : '',
    hw.cores ? plural(hw.cores, 'core') : '',
    hw.threads && hw.threads !== hw.cores ? plural(hw.threads, hw.cores ? 'thread' : 'CPU') : '',
  ].filter(Boolean)
  const cpu = [hw.cpu_model && cpuName(hw.cpu_model), counts.join(', ')].filter(Boolean).join(' · ')
  const memory = hw.memory ? memoryText(hw.memory) : ''
  const gpus = (hw.gpus ?? []).map(gpuText)
  if (!machine && !cpu && !memory && gpus.length === 0) return null
  return (
    <dl className="mt-3 space-y-1 text-xs">
      {machine && (
        <div className="flex min-w-0 gap-2">
          <dt className="flex w-16 shrink-0 items-center gap-1 text-ink-100/50">
            <Server className="size-3 text-sky-400" />
            Machine
          </dt>
          <dd className="min-w-0 text-ink-50">
            {machine}
          </dd>
        </div>
      )}
      {cpu && (
        <div className="flex min-w-0 gap-2">
          <dt className="flex w-16 shrink-0 items-center gap-1 text-ink-100/50">
            <Cpu className="size-3 text-lime-400" />
            Processor
          </dt>
          <dd className="min-w-0 text-ink-50" title={hw.cpu_model}>
            {cpu}
          </dd>
        </div>
      )}
      {(memory || hw.kind === 'physical') && (
        <div className="flex min-w-0 gap-2">
          <dt className="flex w-16 shrink-0 items-center gap-1 text-ink-100/50">
            <MemoryStick className="size-3 text-cyan-400" />
            Memory
          </dt>
          {memory ? (
            <dd className="min-w-0 text-ink-50" title={[hw.memory?.manufacturer, hw.memory?.part].filter(Boolean).join(' ') || undefined}>
              {memory}
            </dd>
          ) : (
            <dd className="min-w-0 text-ink-100/50" title={`Docker hides the firmware's tables from containers. Add ${FIRMWARE_MOUNT} under the agent's volumes: to see the memory's type and speed.`}>
              type unknown: needs the read-only /sys/firmware mount
            </dd>
          )}
        </div>
      )}
      {gpus.length > 0 && (
        <div className="flex min-w-0 gap-2">
          <dt className="flex w-16 shrink-0 items-center gap-1 text-ink-100/50">
            <MonitorCog className="size-3 text-violet-400" />
            Graphics
          </dt>
          <dd className="min-w-0 text-ink-50">
            {gpus.map((g, i) => (
              <div key={i}>{g}</div>
            ))}
          </dd>
        </div>
      )}
    </dl>
  )
}

function Fact({ icon: Icon, label, value, tint }: { icon: typeof Cpu; label: string; value: string; tint: string }) {
  return (
    <div className="min-w-0">
      <dt className="flex items-center gap-1 text-ink-100/50">
        <Icon className={cx('size-3', tint)} />
        {label}
      </dt>
      <dd className="mt-0.5 truncate font-medium text-ink-50">{value}</dd>
    </div>
  )
}

/** Small donut showing the share of running containers. */
function Ring({ pct }: { pct: number }) {
  const r = 22
  const c = 2 * Math.PI * r
  return (
    <div className="relative size-14 shrink-0" role="img" aria-label={`${pct}% running`}>
      <svg viewBox="0 0 56 56" className="size-14 -rotate-90">
        <defs>
          <linearGradient id="ring-g">
            <stop offset="0" stopColor="#d4f77a" />
            <stop offset=".6" stopColor="#c4f04a" />
            <stop offset="1" stopColor="#7fa81a" />
          </linearGradient>
        </defs>
        <circle cx="28" cy="28" r={r} fill="none" stroke="rgb(255 255 255 / 0.07)" strokeWidth="6" />
        <circle cx="28" cy="28" r={r} fill="none" stroke="url(#ring-g)" strokeWidth="6" strokeLinecap="butt" strokeDasharray={`${(pct / 100) * c} ${c}`} className="transition-all duration-700" />
      </svg>
      <span className="absolute inset-0 flex items-center justify-center text-[12px] font-semibold tabular-nums text-white">{pct}%</span>
    </div>
  )
}

function JoinInstructions({ join }: { join: JoinTokenResponse }) {
  // One line to paste on the new server: the hub serves a script that writes
  // the agent's compose file, starts it and waits until it's connected.
  // Behind a reverse proxy, the proxy's access list may refuse a server on
  // another subnet (curl: 403), so offer the hub's own address too.
  const page = window.location.origin
  const direct = directAlternative(page, join.directURL)
  // Default to the hub directly: the new server must reach the hub's address
  // anyway (for port 7443), while a proxy's access list may refuse it.
  const [useDirect, setUseDirect] = useState(true)
  const base = useDirect && direct ? direct : page
  const command = joinCommand(base, join.joinToken, join.agentAddr)
  return (
    <div className="space-y-5 text-sm text-ink-100/80">
      <p>
        On <strong className="text-white">{join.host.name}</strong>, paste this into a terminal (as root, or a user in the <code className="mono text-lime-300">docker</code> group):
      </p>
      {direct && (
        <div role="radiogroup" aria-label="Download the installer from" className="flex flex-wrap items-center gap-2 text-xs">
          <span className="text-ink-100/50">Download the installer from</span>
          {[
            { on: false, label: 'this page’s address', url: page },
            { on: true, label: 'the hub directly', url: direct },
          ].map((o) => (
            <button
              key={o.label}
              type="button"
              role="radio"
              aria-checked={useDirect === o.on}
              title={o.url}
              onClick={() => setUseDirect(o.on)}
              className={cx('rounded-[3px] px-2.5 py-1 ring-1 ring-inset transition', useDirect === o.on ? 'bg-lime-400/10 text-lime-200 ring-lime-400/40' : 'text-ink-100/70 ring-line hover:text-white')}
            >
              {o.label}
            </button>
          ))}
        </div>
      )}
      <pre className="mono overflow-x-auto whitespace-pre-wrap break-all rounded-[3px] bg-black/50 p-4 text-xs leading-relaxed text-lime-200 ring-1 ring-line">{command}</pre>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <span className="text-xs text-ink-100/50">
          Works once, until {new Date(join.expiresAt).toLocaleTimeString()}. It installs the agent in <code className="mono">~/tainerhub-agent</code>, and the host turns green here when it's connected.
        </span>
        <CopyButton text={command} label="Copy command" variant="primary" />
      </div>
      <p className="text-xs text-ink-100/50">
        The server must reach <code className="mono text-ink-100/80">{join.agentAddr}</code> (agents connect there) and <code className="mono text-ink-100/80">{base}</code> (to download the installer).
        {direct && !useDirect && (
          <>
            {' '}
            If curl answers <code className="mono text-ink-100/80">403</code>, your reverse proxy's access list doesn't admit this server's network: choose <em>the hub directly</em> above, add the server's subnet to the access list, or set it up by hand below.
          </>
        )}
        {direct && useDirect && <> The installer link carries the one-time token over plain HTTP on your network; choose <em>this page's address</em> to download it over HTTPS through your proxy instead.</>}
      </p>
      <details className="rounded-[3px] ring-1 ring-line">
        <summary className="cursor-pointer select-none px-4 py-2.5 text-xs text-ink-100/70 hover:text-white">Set it up by hand instead</summary>
        <div className="space-y-3 border-t border-line p-4">
          <p className="text-xs">
            Save this as <code className="mono text-lime-300">~/tainerhub-agent/compose.yml</code> on {join.host.name}, then run <code className="mono text-lime-300">docker compose up -d</code> in that folder.
          </p>
          <pre className="mono max-h-64 overflow-auto rounded-[3px] bg-black/50 p-3 text-xs leading-relaxed text-ink-100/80 ring-1 ring-line">{join.compose}</pre>
          <div className="flex justify-end">
            <CopyButton text={join.compose} label="Copy compose file" />
          </div>
        </div>
      </details>
    </div>
  )
}

interface AddrOption {
  addr: string
  note: string
}

const OTHER = '__other__'

/** "Hub address for agents": a list of the addresses the hub knows, or your own. */
function AgentAddrPicker({ value, onChange, options }: { value: string; onChange: (v: string) => void; options: AddrOption[] | null }) {
  const [other, setOther] = useState(false)
  const known = options?.some((o) => o.addr === value) ?? false
  const typing = options !== null && (other || options.length === 0 || (!known && value !== ''))
  const hint = 'The agent connects to the hub here, directly on port 7443, never through your reverse proxy.'
  return (
    <div className="space-y-2">
      <label className="block">
        <span className="mb-1.5 block text-sm font-medium text-ink-100/80">Hub address for agents</span>
        {options === null ? (
          <span className="block rounded-[2px] bg-ink-950/70 px-3 py-2 text-sm text-ink-100/50 ring-1 ring-inset ring-white/12">Finding the hub's addresses…</span>
        ) : options.length > 0 ? (
          <select
            className="mono w-full rounded-[2px] bg-ink-950/70 px-3 py-2 text-sm text-white ring-1 ring-inset ring-white/12 outline-none focus:ring-lime-400/60"
            value={typing ? OTHER : value}
            onChange={(e) => {
              if (e.target.value === OTHER) {
                setOther(true)
                onChange('')
              } else {
                setOther(false)
                onChange(e.target.value)
              }
            }}
          >
            {options.map((o) => (
              <option key={o.addr} value={o.addr}>
                {o.addr} ({o.note})
              </option>
            ))}
            <option value={OTHER}>Another address…</option>
          </select>
        ) : null}
      </label>
      {typing && (
        <Input
          aria-label="Hub address for agents"
          value={value}
          onChange={(e) => onChange(e.target.value)}
          placeholder="192.168.1.10:7443"
          required
          autoFocus={options.length > 0}
          className="mono"
          hint={options.length === 0 ? `Type the hub server's LAN IP or name with :7443. ${hint}` : hint}
        />
      )}
      {!typing && options !== null && <p className="text-xs text-ink-100/50">{hint}</p>}
    </div>
  )
}
