// Which layout fits the screen the app is on now: a phone (or a foldable
// folded shut), or a big touch screen that can show two panes side by side
// (a foldable opened up, a tablet). Dependency-free for tests.

/** A screen region, in CSS pixels (as window.viewport.segments reports one). */
export interface Segment {
  x: number
  width: number
}

export interface ScreenInput {
  width: number
  /** The primary pointer is a finger (matchMedia('(pointer: coarse)')). */
  coarse: boolean
  /** The viewport's segments left to right, when a fold splits it (Viewport Segments API). */
  segments?: Segment[]
}

export interface ScreenLayout {
  width: number
  /** Phone width: navigation moves to a tab bar at the bottom. */
  compact: boolean
  /** Room for two panes: container details dock beside the page instead of covering it. */
  twoPane: boolean
  /** Where the panes meet, in CSS pixels from the left: the page ends at `pageEnd`, the side pane starts at `paneStart`. */
  pageEnd: number
  paneStart: number
}

/** Narrower than this is a phone (Tailwind's `sm`). */
export const COMPACT_MAX = 640
/** A touch screen at least this wide splits into two panes (Tailwind's `md`). */
export const TWO_PANE_MIN = 768

export function screenLayout({ width, coarse, segments }: ScreenInput): ScreenLayout {
  const compact = width < COMPACT_MAX
  // Two side-by-side segments: a fold runs down the middle. Line the panes up
  // with it, so neither has content in the crease.
  if (segments && segments.length === 2 && segments[1].x > segments[0].x) {
    const [a, b] = segments
    return { width, compact: false, twoPane: true, pageEnd: Math.round(a.x + a.width), paneStart: Math.round(b.x) }
  }
  // A seamless fold reports one segment; on a touch screen wide enough the
  // split goes down the middle, which is where a book-style fold sits.
  if (coarse && width >= TWO_PANE_MIN) {
    const mid = Math.round(width / 2)
    return { width, compact, twoPane: true, pageEnd: mid, paneStart: mid }
  }
  return { width, compact, twoPane: false, pageEnd: width, paneStart: width }
}
