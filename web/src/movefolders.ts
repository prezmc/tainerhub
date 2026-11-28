// Host folders a container move copies.

/** The subfolders to leave out, as typed ("cache, /logs/old/ ,"): trimmed, without slashes at either end, no blanks or repeats. */
export function excludeList(typed: string | undefined): string[] {
  const out: string[] = []
  for (const part of (typed ?? '').split(',')) {
    const e = part.trim().replace(/^\/+|\/+$/g, '')
    if (e && !out.includes(e)) out.push(e)
  }
  return out
}
