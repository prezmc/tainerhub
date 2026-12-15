// Which layout fits the screen the app is on now: a phone (or a foldable
// folded shut), or a big touch screen that can show two panes side by side
// (a foldable opened up, a tablet). Dependency-free for tests.

/** A screen region, in CSS pixels (as window.viewport.segments reports one). */
export interface Segment {
  x: number
  width: number
  /** Missing where only side-by-side folds matter (tests). */
  y?: number
  height?: number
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
  /**
   * Window height, only with a fold across (`stacked`); otherwise 0, so the
   * layout doesn't change, and the app re-render, each time Safari's
   * toolbars slide in or out while scrolling.
   */
  height: number
  /** Phone width: navigation moves to a tab bar at the bottom. */
  compact: boolean
  /** Room for two panes: container details dock beside the page instead of covering it. */
  twoPane: boolean
  /** Where the panes meet, in CSS pixels from the left: the page ends at `pageEnd`, the side pane starts at `paneStart`. */
  pageEnd: number
  paneStart: number
  /** Keep the side pane open even with nothing in it (the Containers page): on a wide screen, or one split by a fold, not an iPad held upright. */
  keepPane: boolean
  /**
   * A phone-width screen that's short and wide (iPhone Duo folded, on its
   * side: 594 × 368): navigation goes in a rail down the side instead of a
   * tab bar along the bottom, leaving the height for the page.
   */
  rail: boolean
  /**
   * A fold runs across the screen (iPhone Duo half open like a laptop): the
   * page sits above it, ending at `pageBottom`, and container details dock
   * below it from `paneTop`, in CSS pixels from the top.
   */
  stacked: boolean
  pageBottom: number
  paneTop: number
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
/** A phone-width screen at most this tall, and wider than tall, gets the side rail. */
export const RAIL_MAX_HEIGHT = 480

export function screenLayout({ width, height = 0, coarse, segments }: ScreenInput): ScreenLayout {
  const compact = width < COMPACT_MAX
  const rail = compact && height > 0 && height <= RAIL_MAX_HEIGHT && width > height
  const flat = { rail, stacked: false, pageBottom: 0, paneTop: 0 }
  // Two side-by-side segments: a fold runs down the middle. Line the panes up
  // with it, so neither has content in the crease.
  if (segments && segments.length === 2 && segments[1].x > segments[0].x) {
    const [a, b] = segments
    return { width, height: 0, compact: false, twoPane: true, pageEnd: Math.round(a.x + a.width), paneStart: Math.round(b.x), keepPane: true, ...flat, rail: false }
  }
  // Two stacked segments: a fold runs across (laptop pose). The page keeps
  // the top half; details open in the bottom half rather than over the fold.
  if (segments && segments.length === 2 && (segments[1].y ?? 0) > (segments[0].y ?? 0)) {
    const [a, b] = segments
    return {
      width,
      height,
      compact,
      twoPane: false,
      pageEnd: width,
      paneStart: width,
      keepPane: false,
      rail: false,
      stacked: true,
      pageBottom: Math.round((a.y ?? 0) + (a.height ?? 0)),
      paneTop: Math.round(b.y ?? 0),
    }
  }
  // A seamless fold reports one segment; on a touch screen wide enough the
  // split goes down the middle, which is where a book-style fold sits. A
  // wide tablet gives the page more room and the details a fixed-ish pane.
  if (coarse && width >= TWO_PANE_MIN) {
    const split = width <= EVEN_SPLIT_MAX ? Math.round(width / 2) : width - Math.min(PANE_MAX, Math.max(PANE_MIN, Math.round(width * 0.4)))
    return { width, height: 0, compact, twoPane: true, pageEnd: split, paneStart: split, keepPane: width >= height, ...flat }
  }
  return { width, height: 0, compact, twoPane: false, pageEnd: width, paneStart: width, keepPane: false, ...flat }
}
