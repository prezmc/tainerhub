// Keeps live pages still while someone is reading them. The fleet stream
// sends fresh numbers every few seconds; without this, lists sorted by CPU or
// memory reshuffle under your finger, and on iPhone and iPad (Safari has no
// CSS scroll anchoring) anything above you that changes height pushes the page
// around.

/**
 * Sorts `items`, but keeps the order of the last sort (`prev`, a list of keys)
 * when the same items are still there and `resort` is false. New or removed
 * items, or `resort`, give a fresh sort. Returns the items and their key order.
 */
export function steadySort<T>(items: T[], key: (t: T) => string, cmp: (a: T, b: T) => number, prev: string[] | undefined, resort: boolean): { items: T[]; order: string[] } {
  if (!resort && prev && prev.length === items.length) {
    const at = new Map(prev.map((k, i) => [k, i]))
    if (items.every((t) => at.has(key(t)))) {
      const held = [...items].sort((a, b) => at.get(key(a))! - at.get(key(b))!)
      return { items: held, order: prev }
    }
  }
  const sorted = [...items].sort(cmp)
  return { items: sorted, order: sorted.map(key) }
}

/** How long after someone last touched, scrolled or typed before lists may reorder on their own. */
export const IDLE_MS = 60_000

let lastInput = 0

/** True when nobody has used the page for a while, so a reorder won't pull anything from under them. */
export function idle(now = Date.now()) {
  return now - lastInput >= IDLE_MS
}

if (typeof window !== 'undefined') {
  const mark = () => {
    lastInput = Date.now()
  }
  for (const ev of ['pointerdown', 'touchstart', 'wheel', 'keydown', 'scroll']) window.addEventListener(ev, mark, { passive: true, capture: true })
  // A page that's just come back into view is fresh to the reader: let it sort.
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') lastInput = 0
  })
}

const nativeAnchoring = typeof CSS !== 'undefined' && CSS.supports?.('overflow-anchor', 'auto')

/**
 * Runs `update` (which changes live data) while keeping what's on screen in
 * place, the way Chrome's scroll anchoring does. Browsers with their own
 * anchoring are left alone.
 */
export function holdScroll(update: () => void) {
  const main = typeof document !== 'undefined' ? document.querySelector('main') : null
  if (nativeAnchoring || !main || window.scrollY <= 0) return update()
  // Anchor on something under the middle of the screen, inside the page
  // (not the header, tab bar or a docked panel).
  const anchors: { el: Element; top: number }[] = []
  for (const f of [0.5, 0.3, 0.7]) {
    const el = document.elementFromPoint(window.innerWidth / 2, window.innerHeight * f)
    if (el && main.contains(el)) anchors.push({ el, top: el.getBoundingClientRect().top })
  }
  update()
  if (!anchors.length) return
  // React renders the new data a moment later. Mutation observers run after
  // the DOM changes and before the browser paints, so the correction never
  // shows as a jump.
  const fix = () => {
    const a = anchors.find((a) => a.el.isConnected)
    if (!a) return
    const d = a.el.getBoundingClientRect().top - a.top
    if (Math.abs(d) >= 1) window.scrollBy(0, d)
    for (const x of anchors) x.top = x.el.isConnected ? x.el.getBoundingClientRect().top : x.top
  }
  const mo = new MutationObserver(fix)
  mo.observe(main, { childList: true, subtree: true, characterData: true, attributes: true })
  // Stop as soon as the person scrolls themselves, or once the update has landed.
  const stop = () => {
    mo.disconnect()
    window.removeEventListener('touchstart', stop, true)
    window.removeEventListener('wheel', stop, true)
  }
  window.addEventListener('touchstart', stop, { capture: true, passive: true, once: true })
  window.addEventListener('wheel', stop, { capture: true, passive: true, once: true })
  setTimeout(stop, 1000)
}
