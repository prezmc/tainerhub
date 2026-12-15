import { createContext, useContext, useSyncExternalStore } from 'react'
import { screenLayout, type ScreenLayout, type Segment } from './screen'

// The Viewport Segments API (foldables): not in TypeScript's DOM types yet.
type ViewportWithSegments = { segments?: { x: number; y: number; width: number; height: number }[] | null }

// iPadOS Safari reports itself as a Mac, and with a trackpad or mouse
// attached its primary pointer is "fine"; Macs have no touch points.
const isIPad = () => navigator.maxTouchPoints > 1 && /Macintosh/.test(navigator.userAgent)

function read(): ScreenLayout {
  const vp = (window as unknown as { viewport?: ViewportWithSegments }).viewport
  const segments: Segment[] | undefined = vp?.segments?.map((s) => ({ x: s.x, y: s.y, width: s.width, height: s.height }))
  return screenLayout({ width: window.innerWidth, height: window.innerHeight, coarse: window.matchMedia('(pointer: coarse)').matches || isIPad(), segments })
}

let current = read()
// Typing: an on-screen keyboard can make the window short and wide for a
// moment (Android shrinks it); don't swap the tab bar for the rail mid-word.
const typing = () => {
  const el = document.activeElement
  return el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement || el instanceof HTMLSelectElement || (el instanceof HTMLElement && el.isContentEditable)
}

function snapshot() {
  let next = read()
  if (next.rail !== current.rail && typing()) next = { ...next, rail: current.rail }
  if ((Object.keys(next) as (keyof ScreenLayout)[]).some((k) => next[k] !== current[k])) current = next
  return current
}

// Folding or unfolding resizes the window, so this follows the hinge live.
function subscribe(onChange: () => void) {
  const pointer = window.matchMedia('(pointer: coarse)')
  const segs = window.matchMedia('(horizontal-viewport-segments: 2)')
  const across = window.matchMedia('(vertical-viewport-segments: 2)')
  window.addEventListener('resize', onChange)
  pointer.addEventListener('change', onChange)
  segs.addEventListener('change', onChange)
  across.addEventListener('change', onChange)
  return () => {
    window.removeEventListener('resize', onChange)
    pointer.removeEventListener('change', onChange)
    segs.removeEventListener('change', onChange)
    across.removeEventListener('change', onChange)
  }
}

/** The layout for the screen now; re-renders when it changes (rotating, folding, resizing). */
export function useScreenLayout() {
  return useSyncExternalStore(subscribe, snapshot)
}

export const ScreenContext = createContext<ScreenLayout>(current)
export const useScreen = () => useContext(ScreenContext)
