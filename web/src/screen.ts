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
  /** Window height; leave out when it doesn't matter (tests). */
  height?: number
  /** A touch screen: the primary pointer is a finger, or it's an iPad (even with a trackpad attached). */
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
  /** Keep the side pane open even with nothing in it (the Containers page): on a wide screen, or one split by a fold, not an iPad held upright. */
  keepPane: boolean
}

/** Narrower than this is a phone (Tailwind's `sm`). */
export const COMPACT_MAX = 640
/** A touch screen at least this wide splits into two panes (Tailwind's `md`). */
export const TWO_PANE_MIN = 768
/** Up to this width the split goes down the middle (a foldable's inner screen, an iPad held upright). */
export const EVEN_SPLIT_MAX = 1000
/** Wider (an iPad on its side) the side pane takes 40%, within these bounds, and the page gets the rest. */
export const PANE_MIN = 400
export const PANE_MAX = 560

export function screenLayout({ width, height = 0, coarse, segments }: ScreenInput): ScreenLayout {
  const compact = width < COMPACT_MAX
  // Two side-by-side segments: a fold runs down the middle. Line the panes up
  // with it, so neither has content in the crease.
  if (segments && segments.length === 2 && segments[1].x > segments[0].x) {
    const [a, b] = segments
    return { width, compact: false, twoPane: true, pageEnd: Math.round(a.x + a.width), paneStart: Math.round(b.x), keepPane: true }
  }
  // A seamless fold reports one segment; on a touch screen wide enough the
  // split goes down the middle, which is where a book-style fold sits. A
  // wide tablet gives the page more room and the details a fixed-ish pane.
  if (coarse && width >= TWO_PANE_MIN) {
    const split = width <= EVEN_SPLIT_MAX ? Math.round(width / 2) : width - Math.min(PANE_MAX, Math.max(PANE_MIN, Math.round(width * 0.4)))
    return { width, compact, twoPane: true, pageEnd: split, paneStart: split, keepPane: width >= height }
  }
  return { width, compact, twoPane: false, pageEnd: width, paneStart: width, keepPane: false }
}
