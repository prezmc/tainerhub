import { createContext, useContext, useSyncExternalStore } from 'react'
import { screenLayout, type ScreenLayout, type Segment } from './screen'

// The Viewport Segments API (foldables): not in TypeScript's DOM types yet.
type ViewportWithSegments = { segments?: { x: number; width: number }[] | null }

function read(): ScreenLayout {
  const vp = (window as unknown as { viewport?: ViewportWithSegments }).viewport
  const segments: Segment[] | undefined = vp?.segments?.map((s) => ({ x: s.x, width: s.width }))
  return screenLayout({ width: window.innerWidth, coarse: window.matchMedia('(pointer: coarse)').matches, segments })
}

let current = read()
function snapshot() {
  const next = read()
  if (next.width !== current.width || next.compact !== current.compact || next.twoPane !== current.twoPane || next.pageEnd !== current.pageEnd || next.paneStart !== current.paneStart) current = next
  return current
}

// Folding or unfolding resizes the window, so this follows the hinge live.
function subscribe(onChange: () => void) {
  const pointer = window.matchMedia('(pointer: coarse)')
  const segs = window.matchMedia('(horizontal-viewport-segments: 2)')
  window.addEventListener('resize', onChange)
  pointer.addEventListener('change', onChange)
  segs.addEventListener('change', onChange)
  return () => {
    window.removeEventListener('resize', onChange)
    pointer.removeEventListener('change', onChange)
    segs.removeEventListener('change', onChange)
  }
}

/** The layout for the screen now; re-renders when it changes (rotating, folding, resizing). */
export function useScreenLayout() {
  return useSyncExternalStore(subscribe, snapshot)
}

export const ScreenContext = createContext<ScreenLayout>(current)
export const useScreen = () => useContext(ScreenContext)
