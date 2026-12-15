// How many navigation items fit in a row: all of them when they do, else as
// many as fit beside a More button that holds the rest. Dependency-free for tests.

/** widths: each item's natural width, in order; avail: the row's width; more: the More button's width. */
export function fitCount(widths: number[], avail: number, more: number): number {
  const total = widths.reduce((a, w) => a + w, 0)
  if (total <= avail + 0.5) return widths.length
  let used = more
  let n = 0
  for (const w of widths) {
    if (used + w > avail + 0.5) break
    used += w
    n++
  }
  // Always keep the first item (Overview) beside More, even on a very narrow screen.
  return Math.max(1, n)
}

/** A path is in an item's section: exact for Overview ("/"), else the item's path and anything under it. */
export const inSection = (path: string, to: string, exact?: boolean) => (exact ? path === to : path === to || path.startsWith(to + '/'))
