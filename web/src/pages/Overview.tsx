import { useMemo, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { ArrowRight, Cpu, MemoryStick, PartyPopper, Plus, RotateCw, ScrollText, Server, WifiOff } from 'lucide-react'
import { can, hostAddress, isUnhealthy, mem, timeAgo, type Activity, type Container, type Host } from '../api'
import { loadPref, savePref, sortFns, useContainerAction, useOpenAlerts, useSteadySort, useFleet, useOpenDetails, useOpenLogs, type SortKey } from '../fleet'
import { DISK_TIP, bytes, short, storageOf } from '../storage'
import { coreCpu, coresText, cpuDetail, cpuToneClass, hostShare, shareText } from '../cpu'
import { Button, Card, EmptyState, ErrorNote, cx } from '../ui'
import { useMe } from './AppLayout'

const SORTS: { key: SortKey; label: string }[] = [
  { key: 'cpu', label: 'CPU' },
  { key: 'memory', label: 'Memory' },
  { key: 'storage', label: 'Storage' },
  { key: 'name', label: 'Name' },
  { key: 'status', label: 'Status' },
]

export function OverviewPage() {
  const me = useMe()
  const { containers, hosts, activity, loading, error } = useFleet()
  const [sort, setSort] = useState<SortKey>(() => loadPref('th.sort', ['cpu', 'memory', 'storage', 'name', 'status'] as const, 'cpu'))
  // Rows hold their order between live updates; tapping the sort again re-sorts.
  const [resorts, setResorts] = useState(0)

  const issues = containers.filter(isUnhealthy)
  const offline = hosts.filter((h) => !h.online)
  const running = containers.filter((c) => c.state === 'running').length
  const stopped = containers.length - running
  // The same count as the bell: open alerts, plus problems on screen that
  // no alert covers yet (an alert waits for its rule's time to pass).
  const open = useOpenAlerts()
  const covered = new Set(open.map((i) => `${i.hostId ?? ''}/${i.target ?? ''}`))
  const alerts =
    open.length +
    issues.filter((c) => !covered.has(`${c.hostId}/${c.name}`)).length +
    offline.filter((h) => h.enrolledAt && !covered.has(`${h.id}/`)).length

  if (error && hosts.length === 0) return <ErrorNote error={`Couldn't load the fleet: ${error}`} />
  if (!loading && hosts.length === 0) {
    return (
      <EmptyState icon={Server} title="Let's connect your first server">
        <p className="mb-6">Add a host and run the small TainerHub agent on it. The agent connects out to this hub, so the server needs no open ports.</p>
        <Link to="/hosts">
          <Button variant="primary" icon={Plus}>
            Add a host
          </Button>
        </Link>
      </EmptyState>
    )
  }

  return (
    <div className="animate-[rise_300ms_ease-out]">
      <section className="mb-8 flex flex-wrap items-end justify-between gap-6">
        <div>
          <div className="mono text-xs tracking-[0.3em] text-lime-300">FLEET STATUS · LIVE</div>
          <h1 className="mt-2 font-display text-4xl font-bold leading-[1.08] tracking-tight text-white sm:text-5xl">
            <Headline alerts={alerts} />
          </h1>
        </div>
        <div className="flex gap-8 text-right sm:gap-10">
          <Counter value={`${hosts.filter((h) => h.online).length}/${hosts.length}`} label="Hosts" color="text-emerald-300" />
          <Counter value={running} label="Running" color="text-lime-300" />
          <Counter value={stopped} label="Stopped" color="text-ink-300" />
          <Link to="/alerts" className="rounded-sm hover:opacity-80" title="Open alerts">
            <Counter value={alerts} label="Alerts" color={alerts ? 'text-rose-400' : 'text-ink-500'} />
          </Link>
        </div>
      </section>

      <div className="grid grid-cols-1 gap-5 @[76rem]:grid-cols-[minmax(0,2.3fr)_minmax(320px,1fr)]">
        <Card className="p-5 sm:p-6">
          <div className="mb-5 flex flex-wrap items-center gap-2">
            <h2 className="mr-auto font-display text-xl font-bold text-white">Fleet map</h2>
            <span className="mr-1 text-xs text-ink-100/60">Sort</span>
            {SORTS.map((s) => (
              <button
                key={s.key}
                onClick={() => {
                  if (s.key === sort) setResorts((n) => n + 1)
                  setSort(s.key)
                  savePref('th.sort', s.key)
                }}
                className={cx(
                  'rounded-[2px] px-3 py-1.5 font-display text-[11px] font-semibold uppercase tracking-[0.1em] transition',
                  sort === s.key ? 'bg-lime-400 text-ink-950' : 'text-ink-100/70 ring-1 ring-inset ring-line hover:text-white hover:ring-lime-400/40',
                )}
              >
                {s.label}
              </button>
            ))}
          </div>
          <div className="grid grid-cols-1 gap-4 @[44rem]:grid-cols-2 @[89rem]:grid-cols-3">
            {hosts.map((h) => (
              <Rack key={h.id} host={h} containers={containers.filter((c) => c.hostId === h.id)} sort={sort} again={`${sort}:${resorts}`} />
            ))}
          </div>
        </Card>

        <div className="flex flex-col gap-5">
          <Attention issues={issues} offline={offline.filter((h) => h.enrolledAt)} canAct={can(me.user, 'operator')} />
          <TopConsumers containers={containers} />
          <ActivityFeed activity={activity} />
        </div>
      </div>
    </div>
  )
}

function Headline({ alerts }: { alerts: number }) {
  if (alerts === 0)
    return (
      <>
        All systems <span className="text-aurora">nominal</span>.
      </>
    )
  if (alerts === 1)
    return (
      <>
        All systems <span className="text-aurora">nominal</span>,
        <br />
        one needs a look.
      </>
    )
  return (
    <>
      <span className="text-rose-300">{alerts} things</span> need
      <br />a look.
    </>
  )
}

function Counter({ value, label, color }: { value: number | string; label: string; color: string }) {
  return (
    <div>
      <div className={cx('font-display text-4xl font-bold tabular-nums sm:text-5xl', color)}>{value}</div>
      <div className="mt-1 text-[11px] font-medium uppercase tracking-[0.18em] text-ink-100/60">{label}</div>
    </div>
  )
}

const MAX_ROWS = 10

function Rack({ host, containers, sort, again }: { host: Host; containers: Container[]; sort: SortKey; again: string }) {
  const openDetails = useOpenDetails()
  const [all, setAll] = useState(false)
  const steady = useSteadySort(containers, sortFns[sort], again)
  const sorted = useMemo(() => {
    const list = steady
    // Stopped containers sink to the bottom except when sorting by name or
    // storage (a stopped container's files take space all the same).
    return sort === 'name' || sort === 'storage' ? list : [...list.filter((c) => c.state !== 'exited' && c.state !== 'created'), ...list.filter((c) => c.state === 'exited' || c.state === 'created')]
  }, [steady, sort])
  const shown = all ? sorted : sorted.slice(0, MAX_ROWS)
  const cpuTotal = containers.reduce((a, c) => a + (c.cpu ?? 0), 0) // % of one core
  const memTotal = containers.reduce((a, c) => a + (c.mem ?? 0), 0)
  const cores = host.hello?.ncpu ?? 1
  const addr = hostAddress(host)

  return (
    <div className={cx('rounded-md bg-white/[0.04] p-4 ring-1 ring-white/10', !host.online && 'opacity-60')}>
      <div className="flex items-center justify-between gap-2">
        <Link to="/containers" search={{ host: host.id }} className="truncate font-display text-base font-bold text-white hover:text-lime-200 hover:underline" title={`Show ${host.name}'s containers`}>
          {host.name}
        </Link>
        <span
          className={cx(
            'shrink-0 rounded-[2px] px-1.5 py-[3px] font-mono text-[10.5px] font-medium uppercase leading-none tracking-wider',
            host.online ? 'bg-emerald-400/15 text-emerald-300' : 'bg-white/10 text-ink-400',
          )}
        >
          {host.online ? '● online' : 'offline'}
        </span>
      </div>
      {host.online && host.hello ? (
        <div className="mt-1.5 flex flex-wrap justify-between gap-x-3 text-xs text-ink-100/60">
          <span className="min-w-0 truncate">
            {addr && <span className="mono text-ink-100/80" title={`${host.name}'s address`}>{addr}</span>}
            {addr && ' · '}
            {host.hello.os}
          </span>
          <span className="mono">
            <span title={`Its containers use ${shareText(hostShare(cpuTotal, cores))} of the CPU (${coresText(cpuTotal)} of ${cores}) and ${mem(memTotal)} of memory`}>
              CPU {shareText(hostShare(cpuTotal, cores))} of {cores} cores · {mem(memTotal)}
            </span>
          </span>
        </div>
      ) : (
        <div className="mt-1.5 text-xs text-ink-100/50">
          {addr && <span className="mono">{addr} · </span>}last seen {timeAgo(host.lastSeenAt)}
        </div>
      )}

      {host.online ? (
        <>
          <div className="mono mt-4 flex gap-2 px-3 text-[10px] tracking-[0.12em] text-ink-100/50">
            <span className="flex-1 pl-3.5">CONTAINER</span>
            <span className={cx('w-11 text-right', sort === 'cpu' && 'text-lime-300/80')} title={`Share of ${host.name}'s CPU (all ${cores} cores), like the host's own figure. The tooltip on a row also gives the cores it keeps busy.`}>
              CPU
            </span>
            <span className={cx('w-10 text-right', sort === 'memory' && 'text-lime-300/80')}>MEM</span>
            <span className={cx('w-10 text-right', sort === 'storage' && 'text-lime-300/80')} title={DISK_TIP}>
              DISK
            </span>
          </div>
          <div className="mt-1.5 space-y-1.5 rounded-[3px] bg-black/25 p-2 ring-1 ring-white/[0.07]">
            {shown.map((c) => (
              <Bar key={c.id} c={c} onClick={() => openDetails(c)} />
            ))}
            {containers.length === 0 && <div className="py-4 text-center text-xs text-ink-100/50">No containers</div>}
          </div>
          {sorted.length > MAX_ROWS && (
            <button onClick={() => setAll((a) => !a)} className="mt-2 w-full text-center text-xs font-medium text-lime-300 hover:text-lime-200">
              {all ? 'Show fewer' : `Show all ${sorted.length}`}
            </button>
          )}
        </>
      ) : (
        <div className="mt-4 flex h-24 items-center justify-center gap-2 rounded-[3px] bg-black/25 text-xs text-ink-100/50 ring-1 ring-white/[0.07]">
          <WifiOff className="size-4" /> no signal from the agent
        </div>
      )}
    </div>
  )
}

const barTone = {
  good: { line: 'bg-emerald-400', fill: 'bg-emerald-400/15', ring: 'ring-emerald-400/20', bg: 'bg-emerald-400/[0.05]' },
  bad: { line: 'bg-rose-400', fill: 'bg-rose-400/20', ring: 'ring-rose-400/40', bg: 'bg-rose-400/[0.08]' },
  warn: { line: 'bg-amber-400', fill: 'bg-amber-400/15', ring: 'ring-amber-400/30', bg: 'bg-amber-400/[0.05]' },
}

/**
 * One container: CPU, memory and disk side by side. Figures are compact
 * ("649M", "1.8G") so three columns fit a phone without cutting names more;
 * the full values are in the tooltip.
 */
function Bar({ c, onClick }: { c: Container; onClick: () => void }) {
  const stopped = c.state === 'exited' || c.state === 'created'
  const disk = storageOf(c)
  const tip = `${c.name} · ${c.status} · ${c.image}\nCPU ${cpuDetail(c, c.ncpu)} · memory ${mem(c.mem)} · disk ${bytes(disk)}`
  if (stopped && !isUnhealthy(c)) {
    return (
      <button onClick={onClick} title={tip} className="flex h-9 w-full items-center gap-2 rounded-[3px] border border-dashed border-white/15 px-3 text-left text-[13px] text-ink-100/50 transition hover:border-white/30">
        <span className="mr-0.5 h-4 w-[3px] shrink-0 bg-ink-500" />
        <span className="flex-1 truncate">{c.name}</span>
        <span className="w-[5.75rem] text-right text-[11px]">stopped</span>
        <span className="mono w-10 text-right text-[11px] tabular-nums">{short(disk, 1000)}</span>
      </button>
    )
  }
  const t = isUnhealthy(c) ? barTone.bad : c.state === 'paused' ? barTone.warn : barTone.good
  const share = hostShare(coreCpu(c), c.ncpu)
  return (
    <button
      onClick={onClick}
      title={tip}
      className={cx('group relative flex h-9 w-full items-center gap-2 overflow-hidden rounded-[3px] px-3 text-left ring-1 transition hover:brightness-125', t.ring, t.bg)}
    >
      <span className={cx('absolute inset-y-0 left-0 transition-all duration-700', t.fill)} style={{ width: `${Math.min(share ?? 0, 100)}%` }} />
      <span className={cx('relative mr-0.5 h-4 w-[3px] shrink-0', t.line)} />
      <span className="relative flex-1 truncate text-[13px] font-semibold text-white">{c.name}</span>
      <span className={cx('mono relative w-11 text-right text-[11px] tabular-nums', cpuToneClass(share, 'text-ink-200'))}>{shareText(share)}</span>
      <span className="mono relative w-10 text-right text-[11px] tabular-nums text-ink-100/70">{short(c.mem, 1024)}</span>
      <span className="mono relative w-10 text-right text-[11px] tabular-nums text-ink-100/70">{short(disk, 1000)}</span>
    </button>
  )
}

function Attention({ issues, offline, canAct }: { issues: Container[]; offline: Host[]; canAct: boolean }) {
  const openLogs = useOpenLogs()
  const { run, pendingId } = useContainerAction()
  if (issues.length === 0 && offline.length === 0) {
    return (
      <div className="rounded-md border-l-4 border-emerald-400 bg-emerald-400/[0.08] p-6 ring-1 ring-inset ring-emerald-400/20">
        <div className="mono text-[11px] tracking-[0.25em] text-emerald-300">ALL CLEAR</div>
        <div className="mt-2 flex items-center gap-2 font-display text-2xl font-bold text-white">
          Everything's healthy <PartyPopper className="size-6" />
        </div>
        <p className="mt-1 text-sm text-ink-100/75">No unhealthy containers and every host is connected.</p>
      </div>
    )
  }
  const first = issues[0]
  return (
    <div className="rounded-md border-l-4 border-rose-400 bg-rose-500/[0.09] p-6 ring-1 ring-inset ring-rose-400/25">
      <div className="mono text-[11px] tracking-[0.25em] text-rose-300">NEEDS ATTENTION</div>
      {first ? (
        <>
          <div className="mt-2 font-display text-2xl font-bold text-white">{first.name}</div>
          <div className="mt-0.5 text-sm text-ink-100/75">
            {first.hostName} · {first.status}
            {first.cpu !== undefined && ` · ${shareText(hostShare(first.cpu, first.ncpu))} CPU`}
          </div>
          <div className="mt-4 flex flex-wrap gap-2">
            {canAct && (
              <Button variant="danger" icon={RotateCw} loading={pendingId === first.id} onClick={() => run(first, 'restart')}>
                Restart
              </Button>
            )}
            <Button icon={ScrollText} onClick={() => openLogs(first)}>
              View logs
            </Button>
          </div>
        </>
      ) : null}
      {(issues.length > 1 || offline.length > 0) && (
        <ul className={cx('space-y-1.5 text-sm text-ink-100/80', first && 'mt-5 border-t border-rose-400/20 pt-4')}>
          {issues.slice(1, 5).map((c) => (
            <li key={c.hostId + c.id}>
              <button onClick={() => openLogs(c)} className="flex w-full items-center gap-2 text-left hover:underline">
                <span className="size-1.5 rounded-full bg-white" />
                <b>{c.name}</b> <span className="text-white/75">on {c.hostName}</span>
              </button>
            </li>
          ))}
          {offline.map((h) => (
            <li key={h.id}>
              <Link to="/hosts" className="flex items-center gap-2 hover:underline">
                <WifiOff className="size-3.5" />
                <b>{h.name}</b> <span className="text-white/75">is offline</span>
              </Link>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

function TopConsumers({ containers }: { containers: Container[] }) {
  const [by, setBy] = useState<'cpu' | 'mem'>('cpu')
  const openLogs = useOpenLogs()
  const top = [...containers]
    .filter((c) => c.state === 'running' && (by === 'cpu' ? c.cpu !== undefined : c.mem))
    .sort(by === 'cpu' ? sortFns.cpu : sortFns.memory)
    .slice(0, 5)
  // CPU as a share of each container's host, like the rest of the page.
  const value = (c: Container) => (by === 'cpu' ? hostShare(c.cpu ?? 0, c.ncpu) ?? 0 : c.mem ?? 0)
  const max = Math.max(...top.map(value), by === 'cpu' ? 1 : 1)
  return (
    <Card className="p-5">
      <div className="mb-3 flex items-center">
        <h2 className="mr-auto font-display text-lg font-bold text-white">Top consumers</h2>
        <div className="flex rounded-[3px] bg-ink-950/60 p-0.5 ring-1 ring-line">
          {(
            [
              ['cpu', Cpu],
              ['mem', MemoryStick],
            ] as const
          ).map(([k, Icon]) => (
            <button
              key={k}
              onClick={() => setBy(k)}
              aria-label={k === 'cpu' ? 'By CPU' : 'By memory'}
              className={cx('rounded-[2px] p-1.5 transition', by === k ? 'bg-lime-400 text-ink-950' : 'text-ink-100/50 hover:text-white')}
            >
              <Icon className="size-3.5" />
            </button>
          ))}
        </div>
      </div>
      {top.length === 0 && <p className="py-3 text-sm text-ink-100/50">Waiting for the first samples from your agents…</p>}
      <ul className="space-y-3">
        {top.map((c) => {
          const v = value(c)
          return (
            <li key={c.hostId + c.id}>
              <button onClick={() => openLogs(c)} className="w-full text-left">
                <div className="flex items-baseline justify-between gap-2 text-sm">
                  <span className="truncate font-medium text-white">
                    {c.name} <span className="text-xs font-normal text-ink-100/50">{c.hostName}</span>
                  </span>
                  <span className="mono shrink-0 text-xs tabular-nums text-ink-200" title={by === 'cpu' ? cpuDetail(c, c.ncpu) : undefined}>
                    {by === 'cpu' ? `${shareText(v)} · ${coresText(c.cpu)}` : mem(v)}
                  </span>
                </div>
                <div className="mt-1.5 h-1 overflow-hidden bg-white/[0.07]">
                  <div className="h-full bg-lime-400 transition-all duration-700" style={{ width: `${Math.max((v / max) * 100, 3)}%` }} />
                </div>
              </button>
            </li>
          )
        })}
      </ul>
    </Card>
  )
}

const userVerbs: Record<string, string> = {
  start: 'started',
  stop: 'stopped',
  restart: 'restarted',
  pause: 'paused',
  unpause: 'resumed',
  kill: 'killed',
  remove: 'removed',
  'stack.deploy': 'deployed stack',
  'stack.pull': 'pulled and redeployed stack',
  'stack.start': 'started stack',
  'stack.stop': 'stopped stack',
  'stack.restart': 'restarted stack',
  'stack.down': 'took down stack',
  'stack.remove': 'deleted stack',
  'stack.renamed': 'renamed a stack to',
  'update.auto_applied': 'updated',
  'update.auto_failed': 'failed to update',
}

function describe(a: Activity): { text: React.ReactNode; color: string } {
  const who = a.container ?? a.host
  switch (a.kind) {
    case 'host':
      return a.action === 'connected'
        ? { text: <><b>{a.host}</b> connected</>, color: 'bg-emerald-400' }
        : { text: <><b>{a.host}</b> went offline</>, color: 'bg-ink-400' }
    case 'user':
      return { text: <><b>{a.actor}</b> {userVerbs[a.action] ?? a.action} <b>{who}</b></>, color: 'bg-lime-400' }
    default: {
      const map: Record<string, [string, string]> = {
        start: ['started', 'bg-emerald-400'],
        die: ['exited', 'bg-ink-400'],
        stop: ['stopped', 'bg-ink-400'],
        restart: ['restarted', 'bg-lime-400'],
        kill: ['was killed', 'bg-amber-400'],
        oom: ['ran out of memory', 'bg-rose-400'],
        pause: ['paused', 'bg-amber-400'],
        unpause: ['resumed', 'bg-emerald-400'],
        destroy: ['was removed', 'bg-cyan-400'],
        'health_status: unhealthy': ['became unhealthy', 'bg-rose-400'],
        'health_status: healthy': ['is healthy again', 'bg-emerald-400'],
      }
      const [verb, color] = map[a.action] ?? [a.action, 'bg-ink-400']
      return { text: <><b>{who}</b> {verb} <span className="text-ink-100/50">on {a.host}</span></>, color }
    }
  }
}

function ActivityFeed({ activity }: { activity: Activity[] }) {
  return (
    <Card className="p-5">
      <div className="mb-3 flex items-center">
        <h2 className="mr-auto font-display text-lg font-bold text-white">Live activity</h2>
        <Link to="/audit" className="flex items-center gap-1 text-xs font-medium text-lime-300 hover:text-lime-200">
          Audit log <ArrowRight className="size-3" />
        </Link>
      </div>
      {activity.length === 0 && <p className="py-3 text-sm text-ink-100/50">Quiet so far. Container starts, stops and health changes appear here as they happen.</p>}
      <ul className="space-y-2.5">
        {activity.slice(0, 8).map((a, i) => {
          const d = describe(a)
          return (
            <li key={i} className="flex items-center gap-2.5 text-[13px] text-ink-50">
              <span className={cx('size-2 shrink-0 rounded-full', d.color)} />
              <span className="min-w-0 flex-1 truncate">{d.text}</span>
              <span className="mono shrink-0 text-[11px] text-ink-100/50">{timeAgo(a.at).replace(' ago', '')}</span>
            </li>
          )
        })}
      </ul>
    </Card>
  )
}
