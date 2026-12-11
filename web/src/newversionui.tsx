// The hook and banner for newversion.ts: notice that the hub serves a newer
// web UI, and reload or offer to.
import { useEffect, useRef, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { TEXT_FIELDS, bundleOf, isBusy, loadedBundle, plan } from './newversion'

/** How often a page someone is looking at checks. */
const CHECK_EVERY = 5 * 60 * 1000
/** Checks closer together than this are skipped. */
const MIN_GAP = 20 * 1000
const RELOADED_FOR = 'th.reloadedFor'

let unsaved = 0

/** Marks the page as holding unsaved edits while dirty, so it's never reloaded under them. */
export function useUnsavedWork(dirty: boolean) {
  useEffect(() => {
    if (!dirty) return
    unsaved++
    return () => {
      unsaved--
    }
  }, [dirty])
}

function busyNow(): boolean {
  const active = document.activeElement
  return isBusy({
    path: window.location.pathname,
    unsaved,
    typing: !!active && active !== document.body && active.matches(TEXT_FIELDS),
    dialogText: !!document.querySelector(`[aria-modal="true"] :is(${TEXT_FIELDS})`),
  })
}

function reload(latest: string) {
  try {
    sessionStorage.setItem(RELOADED_FOR, latest)
  } catch {
    // private mode: no loop guard, but reloading still works
  }
  window.location.reload()
}

/** Watches for a newer web UI; returns the bundle to offer when it can't reload on its own. */
export function useNewVersion(): { latest: string | null; reload: () => void } {
  const [latest, setLatest] = useState<string | null>(null)
  const last = useRef(0)
  useEffect(() => {
    const loaded = loadedBundle(document)
    if (!loaded) return
    let stopped = false
    const check = async (returning: boolean) => {
      const now = Date.now()
      if (now - last.current < MIN_GAP) return
      last.current = now
      let html: string
      try {
        const r = await fetch('/', { cache: 'no-store', credentials: 'same-origin', headers: { Accept: 'text/html' } })
        if (!r.ok) return // the hub restarting, a proxy error: try again later
        html = await r.text()
      } catch {
        return
      }
      if (stopped) return
      const fresh = bundleOf(html)
      let reloadedFor: string | null = null
      try {
        reloadedFor = sessionStorage.getItem(RELOADED_FOR)
      } catch {
        // ignore
      }
      const p = plan({ loaded, latest: fresh, returning, busy: busyNow(), reloadedFor })
      if (p === 'reload' && fresh) reload(fresh)
      else if (p === 'banner' && fresh) setLatest(fresh)
    }
    const onVisible = () => {
      if (document.visibilityState === 'visible') check(true)
    }
    const onPageShow = (e: PageTransitionEvent) => {
      if (e.persisted) check(true) // restored from the back/forward cache
    }
    document.addEventListener('visibilitychange', onVisible)
    window.addEventListener('pageshow', onPageShow)
    const t = window.setInterval(() => {
      if (document.visibilityState === 'visible') check(false)
    }, CHECK_EVERY)
    return () => {
      stopped = true
      document.removeEventListener('visibilitychange', onVisible)
      window.removeEventListener('pageshow', onPageShow)
      window.clearInterval(t)
    }
  }, [])
  return { latest, reload: () => latest && reload(latest) }
}

/** The banner shown when a newer version is waiting. */
export function NewVersionBanner() {
  const { latest, reload } = useNewVersion()
  if (!latest) return null
  return (
    <div role="status" className="flex flex-wrap items-center justify-center gap-x-3 gap-y-1 bg-lime-400/15 px-4 py-2 text-center text-sm text-lime-100">
      <span>TainerHub was updated. Save any changes, then reload to use the new version.</span>
      <button type="button" onClick={reload} className="inline-flex items-center gap-1.5 font-semibold underline underline-offset-2">
        <RefreshCw className="size-3.5" /> Reload
      </button>
    </div>
  )
}
