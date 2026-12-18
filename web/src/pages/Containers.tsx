import { memo, useMemo, useState } from 'react'
import { getRouteApi, useNavigate } from '@tanstack/react-router'
import { ArrowDown, ArrowRightLeft, Boxes, X, ChevronDown, Download, SquareTerminal, ChevronsDownUp, ChevronsUpDown, Ellipsis, Info, Pause, Play, Plus, RotateCw, ScrollText, Search, Square, Trash2, WifiOff, Zap } from 'lucide-react'
import { HostPortsButton } from './HostPorts'
import { hasNet, netNote, noNetText } from '../containernet'
import { rate } from '../trends'
import { can, hostAddress, isStoppable, isUnhealthy, mem, publishedPort, type Container, type Host } from '../api'
import { loadPref, savePref, sortFns, useContainerAction, useFleet, useOpenDetails, useOpenLogs, useOpenTerminal, type Action, type SortKey, useSteadySort } from '../fleet'
import { Button, ErrorNote, IconButton, Menu, StatusDot, cx, toneOf } from '../ui'
import { useMe } from './AppLayout'
import { StackLink, useUpdatesViaStack } from '../stacks'
import { MoveContainerDialog, movable } from './MoveContainer'
import { ownContainer } from '../own'
import { networkOwner } from '../sharednet'
import { DISK_TIP, bytes, storageDetail, storageOf } from '../storage'
import { coreCpu, cpuDetail, cpuToneClass, hostShare, shareText } from '../cpu'
import { CheckUpdatesButton, UpdateTag } from '../checkupdatesui'
import { useStacks } from '../stacks'
import { canCreate, canManageContainer, isMine, ownOnly, ownedProjects } from '../ownership'
import { HostPicker, MineToggle } from '../ownershipui'

const routeApi = getRouteApi('/app/containers')

type View = 'all' | 'running' | 'stopped' | 'issues' | 'updates'
type Group = 'host' | 'stack' | 'state'

type Section = { key: string; title: string; subtitle: string; items: Container[]; host?: Host; accent: string }

// One grid for the header and every row, so columns line up.
// Table from 67rem of list width (its columns need ~1070px); cards below, as on a phone.
const COLS = '@[67rem]:grid @[67rem]:grid-cols-[minmax(170px,1.5fr)_minmax(140px,1.3fr)_minmax(110px,1fr)_120px_64px_76px_76px_96px_168px] @[67rem]:items-center @[67rem]:gap-4'

/** Folded sections, remembered per browser (keys like "host:<id>", "stack:<name>"). */
function useCollapsed() {
  const [set, setSet] = useState<Set<string>>(() => {
    try {
      return new Set(JSON.parse(localStorage.getItem('th.collapsed') ?? '[]') as string[])
    } catch {
      return new Set()
    }
  })
  const save = (next: Set<string>) => {
    setSet(next)
    try {
      localStorage.setItem('th.collapsed', JSON.stringify([...next]))
    } catch {
      /* storage unavailable: fine */
    }
  }
  const toggle = (k: string) => {
    const next = new Set(set)
    if (next.has(k)) next.delete(k)
    else next.add(k)
    save(next)
  }
  return { collapsed: set, toggle, setAll: (keys: string[], on: boolean) => save(on ? new Set([...set, ...keys]) : new Set([...set].filter((k) => !keys.includes(k)))) }
}

export function ContainersPage() {
  const me = useMe()
  const navigate = useNavigate()
  const { containers, hosts, error } = useFleet()
  const { run, pendingId } = useContainerAction()
  const search = routeApi.useSearch()
  const views: View[] = ['all', 'running', 'stopped', 'issues', 'updates']
  const [view, setView] = useState<View>(views.includes(search.view as View) ? (search.view as View) : 'all')
  const onlyHost = hosts.find((h) => h.id === search.host)
  const [group, setGroup] = useState<Group>(() => loadPref('th.group', ['host', 'stack', 'state'] as const, 'host'))
  const [sort, setSort] = useState<SortKey>(() =>
    search.sort && search.sort in sortFns ? (search.sort as SortKey) : loadPref('th.csort', ['status', 'name', 'cpu', 'memory', 'storage', 'network'] as const, 'status'),
  )
  const [q, setQ] = useState('')
  // Rows hold their order between live updates; picking the sort again re-sorts.
  const [resorts, setResorts] = useState(0)
  const ordered = useSteadySort(containers, sortFns[sort], `${sort}:${resorts}`)
  const { collapsed, toggle, setAll } = useCollapsed()
  const operator = can(me.user, 'operator')
  const admin = can(me.user, 'admin')
  const stacks = useStacks()
  const owned = useMemo(() => ownedProjects(stacks.data, me.user), [stacks.data, me.user])
  // "Only mine": the containers of the stacks the caller created. On by
  // default for power users, who can't act on the rest.
  const offerMine = ownOnly(me.user) || owned.size > 0
  const [mineOnly, setMineOnly] = useState(() => loadPref('th.mine', ['on', 'off'] as const, ownOnly(me.user) ? 'on' : 'off') === 'on')
  const mine = offerMine && mineOnly

  const scoped = containers.filter((c) => (!onlyHost || c.hostId === onlyHost.id) && (!mine || isMine(c, owned)))
  const counts = {
    all: scoped.length,
    running: scoped.filter((c) => c.state === 'running').length,
    stopped: scoped.filter((c) => c.state !== 'running').length,
    issues: scoped.filter(isUnhealthy).length,
    updates: scoped.filter((c) => c.update).length,
  }

  const sections = useMemo<Section[]>(() => {
    const f = q.trim().toLowerCase()
    const list = ordered.filter((c) => {
        if (onlyHost && c.hostId !== onlyHost.id) return false
        if (mine && !isMine(c, owned)) return false
        if (view === 'running' && c.state !== 'running') return false
        if (view === 'stopped' && c.state === 'running') return false
        if (view === 'issues' && !isUnhealthy(c)) return false
        if (view === 'updates' && !c.update) return false
        return !f || [c.name, c.image, c.project ?? '', c.hostName].some((s) => s.toLowerCase().includes(f))
      })
    if (group === 'host') {
      return hosts.filter((h) => !onlyHost || h.id === onlyHost.id).map((h) => ({
        key: 'host:' + h.id,
        title: h.name,
        subtitle: h.online && h.hello ? [hostAddress(h), h.hello.os, `${h.hello.ncpu} cores`, mem(h.hello.mem_total)].filter(Boolean).join(' · ') : 'offline',
        items: list.filter((c) => c.hostId === h.id),
        host: h,
        accent: h.online ? 'bg-lime-400' : 'bg-ink-600',
      }))
    }
    if (group === 'stack') {
      const by = new Map<string, Container[]>()
      for (const c of list) by.set(c.project || '', [...(by.get(c.project || '') ?? []), c])
      return [...by.entries()]
        .sort(([a], [b]) => (a === '' ? 1 : b === '' ? -1 : a.localeCompare(b)))
        .map(([k, items]) => ({
          key: 'stack:' + (k || '_none'),
          title: k || 'Not in a stack',
          subtitle: k ? `on ${[...new Set(items.map((c) => c.hostName))].join(', ')}` : 'standalone containers',
          items,
          accent: k ? 'bg-cyan-400' : 'bg-ink-600',
        }))
    }
    const states: [string, string, string, (c: Container) => boolean][] = [
      ['issues', 'Needs attention', 'bg-rose-400', isUnhealthy],
      ['running', 'Running', 'bg-emerald-400', (c) => c.state === 'running' && !isUnhealthy(c)],
      ['stopped', 'Stopped and paused', 'bg-ink-500', (c) => c.state !== 'running' && !isUnhealthy(c)],
    ]
    return states.map(([key, title, accent, fn]) => ({ key: 'state:' + key, title, subtitle: '', items: list.filter(fn), accent })).filter((s) => s.items.length > 0)
  }, [ordered, hosts, view, group, q, onlyHost, mine, owned])

  const pickSort = (k: SortKey) => {
    if (k === sort) setResorts((n) => n + 1)
    setSort(k)
    savePref('th.csort', k)
  }
  const hostById = useMemo(() => new Map(hosts.map((h) => [h.id, h])), [hosts])
  // For containers in another container's network (a VPN gateway's apps): that container's name.
  const viaOf = useMemo(() => {
    const m = new Map<string, string>()
    for (const c of containers) if (c.networkOf) m.set(c.hostId + c.id, networkOwner(c, containers)?.name ?? c.networkOf.slice(0, 12))
    return m
  }, [containers])

  return (
    <div className="animate-[rise_300ms_ease-out]">
      <div className="mb-5 flex flex-wrap items-center gap-2.5">
        <h1 className="mr-3 font-display text-3xl font-bold tracking-tight text-white">Containers</h1>
        {/* Narrow (a phone, a folded screen, one side of a split): New container
            sits by the title and the views scroll in one row, so the list
            starts higher up. Wide: everything in one band, as before. */}
        {canCreate(me.user) && (
          <span className="ml-auto @3xl:hidden">
            <Button variant="primary" icon={Plus} onClick={() => navigate({ to: '/containers/new' })}>
              New
            </Button>
          </span>
        )}
        <div className="flex w-full gap-2.5 overflow-x-auto @3xl:contents">
        {(
          [
            ['all', 'All', ''],
            ['running', 'Running', 'text-emerald-300'],
            ['stopped', 'Stopped', 'text-ink-300'],
            ['issues', 'Issues', 'text-rose-300'],
            ['updates', 'Updates', 'text-lime-300'],
          ] as const
        )
          .filter(([k]) => k !== 'updates' || counts.updates > 0 || view === 'updates')
          .map(([k, label, dot]) => (
          <button
            key={k}
            onClick={() => setView(k)}
            className={cx(
              'flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-[2px] px-3 py-1.5 font-display text-[12px] font-semibold uppercase tracking-[0.08em] transition',
              view === k ? 'bg-lime-400 text-ink-950' : 'text-ink-100/75 ring-1 ring-inset ring-line hover:text-white hover:ring-lime-400/40',
            )}
          >
            {dot && <span className={cx('text-[10px]', view === k ? 'text-ink-950' : dot)}>●</span>}
            {label}
            <span className="tabular-nums opacity-80">{counts[k]}</span>
          </button>
        ))}
        </div>
        {hosts.length > 1 ? (
          <HostPicker hosts={hosts} value={onlyHost?.id ?? ''} onChange={(id) => navigate({ to: '/containers', search: { ...search, host: id || undefined } })} />
        ) : (
          onlyHost && (
            <button
              onClick={() => navigate({ to: '/containers', search: {} })}
              title="Show all hosts"
              className="flex items-center gap-1.5 rounded-[2px] bg-lime-400/10 px-3 py-1.5 font-display text-[12px] font-semibold uppercase tracking-[0.08em] text-lime-200 ring-1 ring-inset ring-lime-400/40 hover:bg-lime-400/20"
            >
              Host: {onlyHost.name}
              <X className="size-3.5" />
            </button>
          )
        )}
        {offerMine && (
          <MineToggle
            on={mine}
            onChange={(on) => {
              setMineOnly(on)
              savePref('th.mine', on ? 'on' : 'off')
            }}
          />
        )}
        {onlyHost && <HostPortsButton h={onlyHost} className="text-xs text-ink-100/70" />}
        <div className="flex w-full flex-wrap items-center gap-2.5 @3xl:ml-auto @3xl:w-auto">
          <div className="relative min-w-[8rem] flex-1 @xl:flex-none">
            <Search className="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-ink-100/50" />
            <input
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder="Filter"
              aria-label="Filter containers"
              className="w-full rounded-[2px] bg-ink-950/70 py-1.5 pl-9 pr-3 text-sm @xl:w-44 text-white ring-1 ring-inset ring-white/12 outline-none placeholder:text-ink-100/35 focus:ring-lime-400/60"
            />
          </div>
          <div role="group" aria-label="Group by" className="flex items-center gap-1 rounded-[3px] bg-ink-950/60 p-0.5 text-xs ring-1 ring-line">
            <span className="hidden px-2 text-ink-100/60 @xl:inline">Group by</span>
            {(['host', 'stack', 'state'] as const).map((g) => (
              <button
                key={g}
                onClick={() => {
                  setGroup(g)
                  savePref('th.group', g)
                }}
                className={cx('rounded-[2px] px-3 py-1 font-semibold capitalize transition', group === g ? 'bg-lime-400 text-ink-950' : 'text-ink-100/80 hover:text-white')}
              >
                {g}
              </button>
            ))}
          </div>
          {operator && <CheckUpdatesButton hosts={hosts} />}
          {canCreate(me.user) && (
            <span className="hidden @3xl:inline-flex">
              <Button variant="primary" icon={Plus} onClick={() => navigate({ to: '/containers/new' })}>
                New container
              </Button>
            </span>
          )}
        </div>
      </div>

      <div className="overflow-hidden rounded-md ring-1 ring-line">
        <div className={cx('hidden border-b border-line bg-ink-900/80 px-4 py-2 font-mono text-[10.5px] text-ink-100/50', COLS)}>
          <SortHead k="name" label="Container" sort={sort} onPick={pickSort} />
          <span className="uppercase tracking-wider">Image</span>
          <span className="uppercase tracking-wider">Ports</span>
          <SortHead k="status" label="Status" sort={sort} onPick={pickSort} />
          <SortHead k="cpu" label="CPU" right sort={sort} onPick={pickSort} title="Share of the host's CPU (all its cores), like the host's own figure. Hover a figure for the cores it keeps busy." />
          <SortHead k="memory" label="Memory" right sort={sort} onPick={pickSort} />
          <SortHead k="storage" label="Disk" right sort={sort} onPick={pickSort} title={DISK_TIP} />
          <SortHead k="network" label="Network" right sort={sort} onPick={pickSort} title="Each container's own traffic in the latest sample, received (↓) and sent (↑). Sort to see which containers a host's traffic is." />
          <span className="flex justify-end">
            {sections.length > 1 && (
              <button
                onClick={() => {
                  const keys = sections.map((s) => s.key)
                  setAll(keys, !keys.every((k) => collapsed.has(k)))
                }}
                className="flex items-center gap-1 uppercase tracking-wider hover:text-white"
              >
                {sections.every((s) => collapsed.has(s.key)) ? <ChevronsUpDown className="size-3" /> : <ChevronsDownUp className="size-3" />}
                {sections.every((s) => collapsed.has(s.key)) ? 'Expand all' : 'Collapse all'}
              </button>
            )}
          </span>
        </div>
        {error && containers.length === 0 ? (
          <div className="p-4">
            <ErrorNote error={`Couldn't load containers: ${error}`} />
          </div>
        ) : (
          sections.length === 0 && (
            <p className="px-4 py-10 text-center text-sm text-ink-100/50">
              {mine && !containers.some((c) => isMine(c, owned)) ? 'You haven’t created any containers yet.' : containers.length ? 'Nothing matches.' : 'No containers yet.'}
            </p>
          )
        )}
        {sections.map((s) => {
          const folded = collapsed.has(s.key)
          const issues = s.items.filter(isUnhealthy).length
          return (
          <section key={s.key}>
            <button
              onClick={() => toggle(s.key)}
              aria-expanded={!folded}
              className="flex w-full items-center gap-3 border-b border-line bg-ink-900/50 px-4 py-2.5 text-left transition hover:bg-ink-900/80"
            >
              <ChevronDown className={cx('size-4 shrink-0 text-ink-100/50 transition', folded && '-rotate-90')} />
              <span className={cx('h-4 w-[3px] shrink-0', s.accent)} />
              <h2 className="max-w-[60%] shrink-0 truncate font-display text-[15px] font-bold text-white">{s.title}</h2>
              {s.subtitle && <span className="hidden min-w-0 truncate text-xs text-ink-100/50 @[36rem]:inline">{s.subtitle}</span>}
              {folded && issues > 0 && <span className="shrink-0 font-mono text-[11px] uppercase text-rose-300">{issues} need attention</span>}
              <span className="ml-auto shrink-0 font-mono text-xs tabular-nums text-ink-100/60">
                {s.items.filter((c) => c.state === 'running').length}/{s.items.length} running
              </span>
            </button>
            {folded ? null : s.host && !s.host.online ? (
              <div className="flex items-center gap-2 border-b border-line px-4 py-4 text-sm text-ink-100/50">
                <WifiOff className="size-4" /> Agent offline: its containers aren't visible right now.
              </div>
            ) : s.items.length === 0 ? (
              <div className="border-b border-line px-4 py-4 text-sm text-ink-100/50">No containers{q || view !== 'all' ? ' match' : ''}.</div>
            ) : (
              s.items.map((c) => (
                <Row key={c.hostId + c.id} c={c} host={hostById.get(c.hostId)} operator={canManageContainer(me.user, c, owned)} admin={admin} showHost={group !== 'host'} busy={pendingId === c.id} run={run} via={viaOf.get(c.hostId + c.id)} />
              ))
            )}
          </section>
          )
        })}
      </div>
    </div>
  )
}

function stateLabel(c: Container) {
  if (isUnhealthy(c)) return c.status.includes('unhealthy') ? 'unhealthy' : c.state === 'exited' ? 'failed' : c.state
  if (c.state === 'running') return 'running'
  if (c.state === 'paused') return 'paused'
  return 'stopped'
}

function SortHead({ k, label, right, sort, onPick, title }: { k: SortKey; label: string; right?: boolean; sort: SortKey; onPick: (k: SortKey) => void; title?: string }) {
  return (
    <button onClick={() => onPick(k)} title={title} className={cx('flex items-center gap-1 uppercase tracking-wider hover:text-white', right && 'justify-end', sort === k && 'text-lime-300')}>
      {label}
      {sort === k && <ArrowDown className="size-3" />}
    </button>
  )
}

type RowProps = {
  c: Container
  host?: Host
  /** The caller may act on this container (operators: any; power users: their own). */
  operator: boolean
  admin: boolean
  showHost: boolean
  busy: boolean
  run: (c: Container, a: Action) => Promise<boolean>
  /** The container whose network it runs in, whose ports it's reached on. */
  via?: string
}

// The live stream replaces every container and host object on each tick, so
// compare what a row shows rather than object identity.
const sameContainer = (a: Container, b: Container) =>
  a.id === b.id &&
  a.hostId === b.hostId &&
  a.name === b.name &&
  a.image === b.image &&
  a.state === b.state &&
  a.status === b.status &&
  a.project === b.project &&
  a.hostName === b.hostName &&
  a.update === b.update &&
  a.cpu === b.cpu &&
  a.ncpu === b.ncpu &&
  a.size?.at === b.size?.at &&
  storageOf(a) === storageOf(b) &&
  a.mem === b.mem &&
  (a.ports ?? []).join() === (b.ports ?? []).join()
const sameHost = (a?: Host, b?: Host) => a === b || (!!a && !!b && a.id === b.id && a.online === b.online && hostAddress(a) === hostAddress(b))
const sameRow = (a: RowProps, b: RowProps) =>
  a.operator === b.operator && a.admin === b.admin && a.showHost === b.showHost && a.busy === b.busy && a.run === b.run && a.via === b.via && sameHost(a.host, b.host) && sameContainer(a.c, b.c)

const Row = memo(function Row({ c, host, operator, admin, showHost, busy, run, via }: RowProps) {
  const navigate = useNavigate()
  const openLogs = useOpenLogs()
  const openTerminal = useOpenTerminal()
  const openDetails = useOpenDetails()
  const [moving, setMoving] = useState(false)
  const bad = isUnhealthy(c)
  const running = c.state === 'running'
  const share = running ? hostShare(coreCpu(c), c.ncpu) : undefined
  const paused = c.state === 'paused'
  const stoppable = isStoppable(c)
  const act = (a: Action) => run(c, a)
  const viaStack = useUpdatesViaStack(c)
  // TainerHub's own containers update from the Hosts page; their menu entry says how.
  const own = !!ownContainer(c, host?.hello?.own_project)
  const ports = (c.ports ?? []).filter((p) => p.includes('->'))
  const uptime = c.status.replace(/\s*\((un)?healthy\)/, '')

  return (
    <div className={cx('group border-b border-line px-4 py-2.5 text-sm transition last:border-b-0 hover:bg-white/[0.025]', bad && 'bg-rose-500/[0.06]', COLS)}>
      {/* name, stack, host */}
      <div className="flex min-w-0 items-center gap-2.5">
        <StatusDot tone={toneOf(c.state, c.status)} />
        <div className="min-w-0">
          <button onClick={() => openDetails(c)} className="block max-w-full truncate text-left font-semibold text-white hover:text-lime-200">
            {c.name}
          </button>
          {(c.project || showHost) && (
            <div className="flex min-w-0 items-center gap-1 truncate text-xs text-ink-100/50">
              <StackLink c={c} />
              {showHost && <span className="truncate">{c.project ? ' · ' : ''}{c.hostName}</span>}
            </div>
          )}
        </div>
        {/* phones: state + actions on the first line */}
        <span className="ml-auto shrink-0 font-mono text-[11px] uppercase text-ink-100/60 @[67rem]:hidden">{stateLabel(c)}</span>
      </div>
      <div className="mt-1 flex min-w-0 items-center gap-1.5 @[67rem]:mt-0">
        <span className="mono truncate text-xs text-ink-100/60" title={c.image}>
          {c.image}
        </span>
        {c.update && <UpdateTag />}
      </div>
      <div className="mono hidden truncate text-xs text-ink-100/70 @[67rem]:block" title={ports.join(', ')}>
        {ports.length === 0 && via ? (
          <span className="font-sans text-ink-100/50" title={`It runs in ${via}'s network: its ports are published on ${via}.`}>
            via {via}
          </span>
        ) : ports.length === 0 ? (
          <span className="text-ink-100/30">–</span>
        ) : (
          <>
            {ports.slice(0, 2).map((p, i) => (
              <span key={p}>
                {i > 0 && ', '}
                <PortLink port={p} host={host} />
              </span>
            ))}
            {ports.length > 2 && ` +${ports.length - 2}`}
          </>
        )}
      </div>
      <div className="hidden min-w-0 @[67rem]:block">
        <div className={cx('font-mono text-[11px] uppercase', bad ? 'text-rose-300' : running ? 'text-emerald-300' : paused ? 'text-amber-300' : 'text-ink-100/50')}>{stateLabel(c)}</div>
        <div className="truncate text-xs text-ink-100/50">{uptime}</div>
      </div>
      <div className={cx('mono hidden text-right text-xs tabular-nums @[67rem]:block', cpuToneClass(share, 'text-ink-100/80'))} title={running ? cpuDetail(c, c.ncpu) : undefined}>
        {running ? shareText(share) : '–'}
      </div>
      <div className="mono hidden text-right text-xs tabular-nums text-ink-100/80 @[67rem]:block">{running ? mem(c.mem) : '–'}</div>
      <div className="mono hidden text-right text-xs tabular-nums text-ink-100/80 @[67rem]:block" title={c.size ? storageDetail(c.size) : 'Not measured yet'}>
        {bytes(storageOf(c))}
      </div>
      <NetCell c={c} via={via} noNet={host?.load?.noNet} />
      <div className="mt-1.5 flex items-center justify-end gap-0.5 @[67rem]:mt-0">
        <IconButton icon={ScrollText} label="Logs" onClick={() => openLogs(c)} />
        {operator && (
          <>
            {stoppable ? (
              <IconButton icon={Square} label="Stop" tone="warn" loading={busy} onClick={() => act('stop')} />
            ) : (
              <IconButton icon={Play} label={paused ? 'Resume' : 'Start'} tone="good" loading={busy} onClick={() => act(paused ? 'unpause' : 'start')} />
            )}
            <IconButton icon={RotateCw} label="Restart" disabled={busy} onClick={() => act('restart')} />
            <IconButton icon={Trash2} label="Remove" tone="bad" disabled={busy} onClick={() => act('remove')} />
            <Menu
              trigger={(toggle, menu) => <IconButton {...menu} icon={Ellipsis} label="More actions" disabled={busy} onClick={toggle} />}
              items={[
                { label: 'Details', icon: Info, onClick: () => openDetails(c) },
                { label: 'Terminal', icon: SquareTerminal, onClick: () => openTerminal(c), hidden: !admin || !running },
                { label: 'Pause', icon: Pause, onClick: () => act('pause'), hidden: !running },
                { label: 'Resume', icon: Play, onClick: () => act('unpause'), hidden: !paused },
                { label: 'Kill', icon: Zap, onClick: () => act('kill'), danger: true, hidden: !stoppable },
                // Any container updates on its own; a stack's can also update with the stack.
                { label: 'Update this container', icon: Download, onClick: () => act('recreate'), hidden: own },
                // TainerHub's own: explains, and opens the Hosts page's update card.
                { label: 'Update…', icon: Download, onClick: () => act('recreate'), hidden: !own || !c.update },
                {
                  label: 'Update via its stack',
                  icon: Boxes,
                  onClick: () => navigate({ to: '/stacks', search: { q: c.project } }),
                  hidden: !viaStack || own,
                },
                { label: 'Move to another host…', icon: ArrowRightLeft, onClick: () => setMoving(true), hidden: !admin || !movable(c) || !host?.online },
                {
                  label: 'Move with its stack…',
                  icon: ArrowRightLeft,
                  onClick: () => navigate({ to: '/stacks', search: { q: c.project } }),
                  hidden: !admin || !c.project || !!ownContainer(c, host?.hello?.own_project),
                },
              ]}
            />
            {moving && <MoveContainerDialog c={c} onClose={() => setMoving(false)} />}
          </>
        )}
        {!operator && <IconButton icon={Info} label="Details" onClick={() => openDetails(c)} />}
      </div>
    </div>
  )
}, sameRow)

/** A published port as a link to http://<host>:<port>. */
export function PortLink({ port, host }: { port: string; host?: Host }) {
  const addr = hostAddress(host)
  const pub = publishedPort(port)
  if (!addr || !pub) return <>{port}</>
  return (
    <a href={`http://${addr.includes(':') ? `[${addr}]` : addr}:${pub}`} target="_blank" rel="noreferrer" className="hover:text-lime-200 hover:underline" title={`Open http://${addr}:${pub}`}>
      {port}
    </a>
  )
}

/** Its own traffic, ↓ over ↑; or why there's none of its own. */
function NetCell({ c, via, noNet }: { c: Container; via?: string; noNet?: boolean }) {
  const cls = 'mono hidden text-right text-[11px] leading-tight tabular-nums @[67rem]:block'
  if (c.state !== 'running') return <div className={cx(cls, 'text-ink-100/80')}>–</div>
  if (c.hostNetwork || !hasNet(c)) {
    return (
      <div className={cx(cls, 'text-ink-100/40')} title={netNote(c) ?? noNetText(noNet)}>
        {c.hostNetwork ? 'host net' : '–'}
      </div>
    )
  }
  return (
    <div className={cx(cls, c.networkOf ? 'text-ink-100/40' : 'text-ink-100/80')} title={c.networkOf ? netNote(c, via) : undefined}>
      <div>
        <span className="text-lime-300/80">↓</span> {rate(c.net_rx)}
      </div>
      <div>
        <span className="text-cyan-300/80">↑</span> {rate(c.net_tx)}
      </div>
      {c.networkOf && <div className="truncate">via {via ?? 'shared'}</div>}
    </div>
  )
}
