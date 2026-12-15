import { Link, Navigate, Outlet, useNavigate, useRouterState } from '@tanstack/react-router'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Bell, Boxes, ChevronDown, Database, Ellipsis, Fingerprint, Layers, LayoutDashboard, LogOut, PanelRight, ScrollText, Search, Server, Settings, TriangleAlert, Users, type LucideIcon } from 'lucide-react'
import { ScreenContext, useScreenLayout } from '../screenui'
import type { Incident } from '../alerts'
import { useOpenAlerts } from '../fleet'
import { api, ApiError, can, errorText, type Activity, type Container, type Host, type Me } from '../api'
import { hubAdmin } from '../hostscope'
import { DetailsContext, LiveContext, LogsContext, PaletteContext, TerminalContext } from '../fleet'
import { Kbd, Menu, cx, useToast } from '../ui'
import { fitCount, inSection } from '../navfit'
import { ReauthPrompt } from '../reauth'
import { NewVersionBanner } from '../newversionui'
import { CommandPalette } from './CommandPalette'
import { Logo } from './Logo'
import { LogsPanel } from './LogsPanel'
import { DetailsPanel } from './DetailsPanel'
import { JobContext, JobPanel } from '../stacks'
import { holdScroll } from '../steady'
import { lazy, Suspense } from 'react'

// xterm.js is big: load the terminal only when one is opened.
const TerminalPanel = lazy(() => import('./TerminalPanel').then((m) => ({ default: m.TerminalPanel })))

const MeContext = createContext<Me | null>(null)
export const useMe = () => useContext(MeContext)!

/** Subscribes to the hub's live fleet stream and writes it into the query cache. */
function useFleetStream() {
  const qc = useQueryClient()
  const [live, setLive] = useState(false)
  useEffect(() => {
    let es: EventSource | null = null
    let retry: ReturnType<typeof setTimeout>
    let delay = 1000
    const connect = () => {
      es = new EventSource('/api/events')
      es.addEventListener('fleet', (e) => {
        let d: { hosts: Host[]; containers: Container[]; activity: Activity[]; alerts?: Incident[] }
        try {
          d = JSON.parse((e as MessageEvent).data)
        } catch {
          return // a garbled event: wait for the next one
        }
        holdScroll(() => {
          qc.setQueryData(['hosts'], d.hosts)
          qc.setQueryData(['containers'], d.containers)
          qc.setQueryData(['activity'], d.activity)
          qc.setQueryData(['alerts'], d.alerts ?? [])
        })
        setLive(true)
        delay = 1000
      })
      es.onerror = () => {
        setLive(false)
        es?.close()
        // EventSource can't show the status: if the session expired, /api/me
        // answers 401 and AppLayout sends the user to sign in.
        qc.invalidateQueries({ queryKey: ['me'] })
        retry = setTimeout(connect, delay)
        delay = Math.min(delay * 2, 30000)
      }
    }
    connect()
    return () => {
      clearTimeout(retry)
      es?.close()
    }
  }, [qc])
  return live
}

type NavTo = '/' | '/containers' | '/stacks' | '/resources' | '/hosts' | '/users' | '/audit' | '/settings'

function NavPill({ to, label, exact }: { to: NavTo; label: string; exact?: boolean }) {
  return (
    <Link
      to={to}
      activeOptions={{ exact }}
      className="relative whitespace-nowrap px-3 py-2 font-display text-[12.5px] font-medium uppercase tracking-[0.1em] text-ink-100/55 transition hover:text-white"
      activeProps={{ className: '!text-lime-300 after:absolute after:inset-x-3 after:bottom-0 after:h-[2px] after:bg-lime-400' }}
    >
      {label}
    </Link>
  )
}

/** One tab in the bottom tab bar (phone width, or a foldable folded shut), or in the side rail. */
function TabLink({ to, label, icon: Icon, exact, rail }: { to: NavTo; label: string; icon: LucideIcon; exact?: boolean; rail?: boolean }) {
  return (
    <Link
      to={to}
      activeOptions={{ exact }}
      className={cx(
        'flex flex-col items-center gap-1 px-1 font-display text-[10.5px] font-medium uppercase tracking-[0.08em] text-ink-100/55',
        rail ? 'w-full shrink-0 py-2 text-[9.5px]' : 'min-w-[68px] flex-1 pb-1.5 pt-2',
      )}
      activeProps={{ className: '!text-lime-300' }}
    >
      <Icon className="size-5" />
      {label}
    </Link>
  )
}

type NavItem = { to: NavTo; label: string; icon: LucideIcon; exact?: boolean }

/**
 * A row of nav items that shows as many as fit and puts the rest under More,
 * instead of scrolling them out of sight. An invisible copy of every item
 * (and More) at its natural width is measured whenever the row resizes:
 * turning the phone, folding or unfolding it, a split screen.
 */
function FitNav({
  items,
  item,
  more,
  className,
  vertical,
  natural,
}: {
  items: NavItem[]
  item: (n: NavItem) => ReactNode
  more: (hidden: NavItem[], active: boolean) => ReactNode
  className?: string
  /** A rail down the side: fit by height. */
  vertical?: boolean
  /**
   * Size the row to all its items, shrinking only when its parent does (the
   * desktop header): its width then doesn't depend on how many show, so
   * moving items into More can't make it shrink again.
   */
  natural?: boolean
}) {
  const row = useRef<HTMLDivElement>(null)
  const probe = useRef<HTMLDivElement>(null)
  const [fit, setFit] = useState(items.length)
  const [full, setFull] = useState<number>()
  const path = useRouterState({ select: (s) => s.location.pathname })
  useLayoutEffect(() => {
    const el = row.current
    const p = probe.current
    if (!el || !p) return
    const measure = () => {
      const sizes = [...p.children].map((c) => (vertical ? c.getBoundingClientRect().height : c.getBoundingClientRect().width))
      const moreSize = sizes.pop() ?? 0
      setFull(Math.ceil(sizes.reduce((a, n) => a + n, 0)))
      setFit(fitCount(sizes, vertical ? el.clientHeight : el.clientWidth, moreSize))
    }
    measure()
    // The row resizes when the screen turns or folds; the copy when the web font loads.
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    ro.observe(p)
    let live = true
    document.fonts?.ready.then(() => live && measure())
    return () => {
      live = false
      ro.disconnect()
    }
  }, [items.length, vertical])
  const shown = items.slice(0, fit)
  const hidden = items.slice(fit)
  return (
    <div ref={row} className={cx('relative flex min-w-0', vertical && 'min-h-0 flex-col', natural && 'max-w-full', className)} style={natural && full ? { width: full } : undefined}>
      {shown.map(item)}
      {hidden.length > 0 && more(hidden, hidden.some((n) => inSection(path, n.to, n.exact)))}
      {/* Clipped, so the copy never widens the page. */}
      <div aria-hidden inert className="pointer-events-none invisible absolute inset-0 overflow-hidden">
        <div ref={probe} className={vertical ? 'flex h-max w-full flex-col' : 'flex w-max'}>
          {items.map(item)}
          {more(items, false)}
        </div>
      </div>
    </div>
  )
}

/** Tab bar height without the home indicator's inset (matches TabLink). */
const TABBAR_H = 58
/** Side rail width without the screen edge's inset (short, wide phone screens). */
const RAIL_W = 76

export function AppLayout() {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const toast = useToast()
  const me = useQuery({ queryKey: ['me'], queryFn: () => api<Me>('/api/me') })
  const live = useFleetStream()
  const screen = useScreenLayout()
  const path = useRouterState({ select: (s) => s.location.pathname })
  const [logsFor, setLogsFor] = useState<Container | null>(null)
  const [detailsFor, setDetailsFor] = useState<Container | null>(null)
  const [paletteOpen, setPaletteOpen] = useState(false)
  const openPalette = useCallback(() => setPaletteOpen(true), [])
  const closePalette = useCallback(() => setPaletteOpen(false), [])
  const [jobId, setJobId] = useState<string | null>(null)
  const [termFor, setTermFor] = useState<Container | null>(null)
  // The logs, job and terminal drawers share the bottom of the screen: one at a time.
  const openJob = useCallback((id: string) => {
    setLogsFor(null)
    setTermFor(null)
    setJobId(id)
  }, [])
  const openLogs = useCallback((c: Container) => {
    setJobId(null)
    setTermFor(null)
    setLogsFor(c)
  }, [])
  const openTerminal = useCallback((c: Container) => {
    setJobId(null)
    setLogsFor(null)
    setDetailsFor(null)
    setTermFor(c)
  }, [])

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const typing = ['INPUT', 'TEXTAREA'].includes((document.activeElement as HTMLElement | null)?.tagName ?? '')
      if ((e.key === 'k' && (e.metaKey || e.ctrlKey)) || (e.key === '/' && !typing)) {
        e.preventDefault()
        setPaletteOpen(true)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  // Toasts and other things pinned to the bottom sit above the tab bar.
  // With the side rail, drawers and toasts keep clear of it instead.
  const tabbar = screen.compact && !screen.rail
  useEffect(() => {
    const root = document.documentElement.style
    root.setProperty('--tabbar-h', tabbar ? `${TABBAR_H}px` : '0px')
    root.setProperty('--rail-w', screen.rail ? `calc(${RAIL_W}px + var(--safe-right))` : '0px')
    return () => {
      root.removeProperty('--tabbar-h')
      root.removeProperty('--rail-w')
    }
  }, [tabbar, screen.rail])
  // iOS 26 can leave the viewport stuck short after the keyboard closes or the
  // app returns from the background. Scrolling by nothing makes it measure
  // the screen again, so the bars snap back into place.
  useEffect(() => {
    if (!screen.compact) return
    let frame = 0
    const settle = () => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(() => {
        const el = document.activeElement
        if (el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement || (el instanceof HTMLElement && el.isContentEditable)) return
        window.scrollTo(window.scrollX, window.scrollY)
      })
    }
    const onVisible = () => document.visibilityState === 'visible' && settle()
    document.addEventListener('focusout', settle)
    document.addEventListener('visibilitychange', onVisible)
    window.addEventListener('pageshow', settle)
    window.visualViewport?.addEventListener('resize', settle)
    return () => {
      cancelAnimationFrame(frame)
      document.removeEventListener('focusout', settle)
      document.removeEventListener('visibilitychange', onVisible)
      window.removeEventListener('pageshow', settle)
      window.visualViewport?.removeEventListener('resize', settle)
    }
  }, [screen.compact])

  if (me.isPending) return <div className="flex min-h-screen items-center justify-center text-sm text-ink-100/60">Loading…</div>
  if (me.isError && me.error instanceof ApiError && me.error.status === 401) {
    // Back to this page after signing in (Login only follows same-site paths).
    const here = window.location.pathname + window.location.search
    return <Navigate to="/login" search={{ next: here === '/' ? undefined : here }} />
  }
  // A failed refetch (a network blip) keeps showing the app with the data it has.
  if (!me.data) return <div className="p-8 text-sm text-rose-300">{me.error?.message ?? 'Loading…'}</div>

  const logout = async () => {
    try {
      await api('/api/logout', { method: 'POST' })
    } catch (e) {
      toast('bad', `Couldn't sign out: ${errorText(e)}`)
      return
    }
    qc.clear()
    navigate({ to: '/login' })
  }
  const initials = me.data.user.displayName
    .split(/\s+/)
    .map((p) => p[0])
    .join('')
    .slice(0, 2)
    .toUpperCase()

  // Opened up (a foldable's inner screen, a tablet): container details dock
  // in the right pane, and on a wide screen the Containers page keeps that
  // pane ready.
  const sidePane = screen.twoPane && (detailsFor || (screen.keepPane && path === '/containers'))
  const belowPane = screen.stacked && !!detailsFor
  const nav = [
    { to: '/' as const, label: 'Overview', icon: LayoutDashboard, exact: true, show: true },
    { to: '/containers' as const, label: 'Containers', icon: Boxes, show: true },
    { to: '/stacks' as const, label: 'Stacks', icon: Layers, show: true },
    { to: '/resources' as const, label: 'Resources', icon: Database, show: true },
    { to: '/hosts' as const, label: 'Hosts', icon: Server, show: true },
    { to: '/users' as const, label: 'Users', icon: Users, show: hubAdmin(me.data.user) },
    { to: '/audit' as const, label: 'Audit', icon: ScrollText, show: can(me.data.user, 'admin') },
    { to: '/settings' as const, label: 'Settings', icon: Settings, show: hubAdmin(me.data.user) },
  ].filter((n) => n.show)

  return (
    <ScreenContext.Provider value={screen}>
    <MeContext.Provider value={me.data}>
      <LiveContext.Provider value={live}>
      <LogsContext.Provider value={openLogs}>
        <JobContext.Provider value={openJob}>
        <TerminalContext.Provider value={openTerminal}>
        <DetailsContext.Provider value={setDetailsFor}>
        <PaletteContext.Provider value={openPalette}>
          <div
            className={cx('safe-x min-h-screen', (logsFor || jobId) && 'pb-[48vh]', termFor && 'pb-[54vh]')}
            style={{
              paddingRight: sidePane ? screen.width - screen.pageEnd : screen.rail ? `calc(${RAIL_W}px + var(--safe-right))` : undefined,
              // Laptop pose with details open: the page can scroll clear of the bottom half.
              paddingBottom: belowPane
                ? Math.max(0, screen.height - screen.pageBottom)
                : tabbar && !(logsFor || jobId || termFor)
                  ? `calc(${TABBAR_H}px + var(--safe-bottom))`
                  : undefined,
            }}
          >
            {/* With the rail the header scrolls away, giving a short screen its height back. */}
            <header className={cx('safe-top z-30 border-b border-line bg-canvas/85 backdrop-blur-md', screen.rail ? 'relative' : 'sticky top-0')}>
              {/* One line on a desktop: the nav gives way (into More) before the bell and account drop to a second line. */}
              <div className={cx('mx-auto flex max-w-[1500px] flex-wrap items-center gap-3 py-3', !sidePane && 'lg:flex-nowrap', screen.compact ? 'px-4' : 'px-4 sm:px-8')}>
                <Link to="/" aria-label="TainerHub home" className="shrink-0">
                  <Logo />
                </Link>
                {!screen.compact && (
                  <nav aria-label="Main" className={cx('order-3 w-full', !sidePane && 'lg:order-none lg:ml-4 lg:w-auto lg:min-w-0')}>
                    <FitNav
                      natural
                      items={nav}
                      className="gap-0.5"
                      item={(n) => <NavPill key={n.to} to={n.to} label={n.label} exact={n.exact} />}
                      more={(hidden, active) => (
                        <Menu
                          key="more"
                          trigger={(toggle, menu) => (
                            <button
                              {...menu}
                              onClick={toggle}
                              className={cx(
                                'relative flex items-center gap-1 whitespace-nowrap px-3 py-2 font-display text-[12.5px] font-medium uppercase tracking-[0.1em] text-ink-100/55 transition hover:text-white',
                                active && '!text-lime-300 after:absolute after:inset-x-3 after:bottom-0 after:h-[2px] after:bg-lime-400',
                              )}
                            >
                              More
                              <ChevronDown className="size-3.5" />
                            </button>
                          )}
                          items={hidden.map((n) => ({ label: n.label, icon: n.icon, onClick: () => navigate({ to: n.to }) }))}
                        />
                      )}
                    />
                  </nav>
                )}
                <button
                  onClick={openPalette}
                  className="group ml-auto flex min-w-0 flex-1 items-center gap-2 rounded-[2px] bg-ink-950/70 px-3.5 py-2 text-left text-sm text-ink-100/55 ring-1 ring-line transition hover:ring-lime-400/40 lg:ml-0 lg:min-w-[11rem] lg:max-w-xl"
                >
                  <Search className="size-4 shrink-0" />
                  <span className="truncate">
                    {screen.compact || sidePane ? (
                      'Search or run a command'
                    ) : (
                      <>
                        Search or run a command, e.g. <span className="mono text-lime-300">restart pihole</span>
                      </>
                    )}
                  </span>
                  <span className="ml-auto hidden xl:block">
                    <Kbd>⌘K</Kbd>
                  </span>
                </button>
                <span
                  className={cx('hidden size-2 shrink-0 rounded-full lg:block', live ? 'bg-emerald-400' : 'animate-pulse bg-amber-400')}
                  title={live ? 'Live: receiving updates from the hub' : 'Reconnecting to the live update stream'}
                />
                <AlertBell />
                <Menu
                  className="shrink-0"
                  trigger={(toggle, menu) => (
                    <button
                      {...menu}
                      onClick={toggle}
                      aria-label="Account menu"
                      className="tag tag-sm flex size-9 items-center justify-center bg-lime-400 font-display text-sm font-bold text-ink-950 transition hover:bg-lime-300"
                    >
                      {initials}
                    </button>
                  )}
                  items={[
                    { label: 'Account & sign-in', icon: Fingerprint, onClick: () => navigate({ to: '/account' }) },
                    { label: 'Sign out', icon: LogOut, onClick: logout },
                  ]}
                />
              </div>
            </header>

            <NewVersionBanner />
            {me.data.passkeysEnabled && me.data.passkeys.length === 0 && (
              <div className="flex items-center justify-center gap-2 bg-amber-500/15 px-4 py-2 text-center text-sm text-amber-100">
                <TriangleAlert className="size-4" />
                Passkeys are available now: add one for faster, phishing-proof sign-in.{' '}
                {window.location.origin === me.data.publicURL ? (
                  <Link to="/account" className="font-semibold underline underline-offset-2">
                    Add one now
                  </Link>
                ) : (
                  <a href={me.data.publicURL + '/account'} className="font-semibold underline underline-offset-2">
                    Add one at {me.data.publicURL}
                  </a>
                )}
              </div>
            )}
            <main className={cx('@container mx-auto max-w-[1500px]', screen.compact ? 'px-4 py-5' : 'px-4 py-8 sm:px-8')}>
              <Outlet />
            </main>
          </div>
          {screen.rail && (
            <nav
              aria-label="Main"
              className="safe-top safe-bottom fixed inset-y-0 right-0 z-30 flex flex-col border-l border-line bg-canvas/90 backdrop-blur-md"
              style={{ width: `calc(${RAIL_W}px + var(--safe-right))`, paddingRight: 'var(--safe-right)' }}
            >
              <FitNav
                vertical
                items={nav}
                className="h-full justify-center py-1"
                item={(n) => <TabLink key={n.to} to={n.to} label={n.label} icon={n.icon} exact={n.exact} rail />}
                more={(hidden, active) => (
                  <Menu
                    key="more"
                    className="w-full shrink-0"
                    trigger={(toggle, menu) => (
                      <button
                        {...menu}
                        onClick={toggle}
                        className={cx('flex w-full flex-col items-center gap-1 px-1 py-2 font-display text-[9.5px] font-medium uppercase tracking-[0.08em] text-ink-100/55', active && '!text-lime-300')}
                      >
                        <Ellipsis className="size-5" />
                        More
                      </button>
                    )}
                    items={hidden.map((n) => ({ label: n.label, icon: n.icon, onClick: () => navigate({ to: n.to }) }))}
                  />
                )}
              />
            </nav>
          )}
          {tabbar && (
            <nav aria-label="Main" className="tabbar safe-x safe-bottom fixed inset-x-0 z-30 border-t border-line bg-canvas/90 backdrop-blur-md">
              <div style={{ height: TABBAR_H }}>
                <FitNav
                  items={nav}
                  className="h-full"
                  item={(n) => <TabLink key={n.to} to={n.to} label={n.label} icon={n.icon} exact={n.exact} />}
                  more={(hidden, active) => (
                    <Menu
                      key="more"
                      className="flex min-w-[68px] flex-1"
                      trigger={(toggle, menu) => (
                        <button
                          {...menu}
                          onClick={toggle}
                          className={cx(
                            'flex w-full flex-col items-center gap-1 px-1 pb-1.5 pt-2 font-display text-[10.5px] font-medium uppercase tracking-[0.08em] text-ink-100/55',
                            active && '!text-lime-300',
                          )}
                        >
                          <Ellipsis className="size-5" />
                          More
                        </button>
                      )}
                      items={hidden.map((n) => ({ label: n.label, icon: n.icon, onClick: () => navigate({ to: n.to }) }))}
                    />
                  )}
                />
              </div>
            </nav>
          )}
          {sidePane && !detailsFor && <EmptyPane left={screen.paneStart} />}
          {detailsFor && <LiveDetails c={detailsFor} onClose={() => setDetailsFor(null)} />}
          {logsFor && <LogsPanel container={logsFor} onClose={() => setLogsFor(null)} />}
          {jobId && <JobPanel jobId={jobId} onClose={() => setJobId(null)} />}
          {termFor && (
            <Suspense fallback={null}>
              <TerminalPanel key={termFor.hostId + termFor.id} container={termFor} onClose={() => setTermFor(null)} />
            </Suspense>
          )}
          <CommandPalette open={paletteOpen} onClose={closePalette} onLogs={openLogs} onDetails={setDetailsFor} />
          <ReauthPrompt />
        </PaletteContext.Provider>
        </DetailsContext.Provider>
        </TerminalContext.Provider>
        </JobContext.Provider>
      </LogsContext.Provider>
      </LiveContext.Provider>
    </MeContext.Provider>
    </ScreenContext.Provider>
  )
}

/** The right pane on the Containers page, opened up, before a container is picked. */
function EmptyPane({ left }: { left: number }) {
  return (
    <aside className="safe-top fixed inset-y-0 right-0 z-20 flex flex-col items-center justify-center gap-3 border-l border-line bg-panel/40 p-8 text-center" style={{ left, paddingRight: 'calc(2rem + var(--safe-right))' }}>
      <PanelRight className="size-8 text-ink-100/30" />
      <p className="max-w-xs text-sm text-ink-100/50">Pick a container to see its details here.</p>
    </aside>
  )
}

/** Feeds the details panel the latest live copy of the container (state, CPU, memory). */
function LiveDetails({ c, onClose }: { c: Container; onClose: () => void }) {
  const live = useQuery({ queryKey: ['containers'], queryFn: () => api<Container[]>('/api/containers'), enabled: false }).data?.find(
    (x) => x.hostId === c.hostId && x.id === c.id,
  )
  return <DetailsPanel container={live ?? c} onClose={onClose} />
}

/** The bell in the menu bar: how many problems are open now. */
function AlertBell() {
  const open = useOpenAlerts()
  const n = open.length
  const label = n === 0 ? 'Alerts: nothing wrong right now' : `Alerts: ${n} open problem${n === 1 ? '' : 's'}`
  return (
    <Link
      to="/alerts"
      aria-label={label}
      title={label}
      className={cx('relative flex size-9 shrink-0 items-center justify-center rounded-[2px] ring-1 transition', n ? 'bg-amber-400/10 text-amber-200 ring-amber-400/40 hover:bg-amber-400/20' : 'text-ink-100/60 ring-line hover:text-white')}
      activeProps={{ className: 'ring-lime-400/60' }}
    >
      <Bell className="size-4" />
      {n > 0 && <span className="mono absolute -right-1.5 -top-1.5 min-w-[18px] rounded-full bg-amber-400 px-1 text-center text-[11px] font-bold leading-[18px] text-ink-950">{n > 99 ? '99+' : n}</span>}
    </Link>
  )
}
