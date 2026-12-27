// The Resources page's Prune menu: what a prune removes and how it went, on
// one host or all of them. Kept free of React so `npm test` can check it.
import { freedText } from './autoprune.ts'
import { ownResource } from './own.ts'

type Kept = { name: string; reason: string }
type Result = { deleted: number; reclaimed: number; kept?: Kept[] }
type Volume = { name: string; created: string; project?: string; usedBy: string[]; share?: unknown }

/** Docker names a volume nobody named with 64 hex digits. */
export const isAnonymousVolume = (name: string) => /^[0-9a-f]{64}$/.test(name)

/**
 * What "All unused volumes" does to a host's volumes, or "Anonymous volumes"
 * with anonymousOnly (mirrors the agent's pruneAllVolumes and
 * pruneAnonymousVolumes).
 */
export function unusedVolumes(vols: Volume[], ownProject?: string, anonymousOnly = false) {
  const unused = vols.filter((v) => v.usedBy.length === 0 && (!anonymousOnly || isAnonymousVolume(v.name)))
  const goes = unused.filter((v) => !v.share)
  return {
    /** Exactly these are asked for: one that comes unused later isn't. */
    remove: goes.map((v) => ({ name: v.name, created: v.created })),
    /** Named volumes it deletes, data and all. */
    named: goes.filter((v) => !isAnonymousVolume(v.name)).map((v) => v.name),
    /** How many unnamed ones it deletes. */
    anonymous: goes.filter((v) => isAnonymousVolume(v.name)).length,
    /** The ones among them that TainerHub itself uses. */
    own: goes.filter((v) => ownResource(v, ownProject)).map((v) => v.name),
    /** Network shares: never pruned. */
    shares: unused.filter((v) => v.share).map((v) => v.name),
  }
}

/** A host's line in the dialog, before the named volumes: "2 anonymous; keeps network share nas". */
export function volumesText(u: ReturnType<typeof unusedVolumes>, anonymousOnly = false): string {
  return [
    u.remove.length === 0 ? (anonymousOnly ? 'no unused anonymous volumes' : 'nothing unused') : u.anonymous ? `${u.anonymous} anonymous` : '',
    u.shares.length ? `keeps network ${u.shares.length === 1 ? 'share' : 'shares'} ${u.shares.join(', ')}` : '',
  ]
    .filter(Boolean)
    .join('; ')
}

/** "1 volume", "3 volumes" (what is the plural). */
const counted = (n: number, what: string) => `${n} ${n === 1 ? what.replace(/s$/, '') : what}`

/** "removed 3 volumes, freed 1.2 GB. Kept 1 network share" */
export function pruneText(p: Result, what: string): string {
  const shares = (p.kept ?? []).filter((k) => k.reason.startsWith('network share'))
  const other = (p.kept ?? []).filter((k) => !k.reason.startsWith('network share'))
  const keptShares = shares.length ? `. Kept ${shares.length} network ${shares.length === 1 ? 'share' : 'shares'}` : ''
  const kept = other.length ? `. Kept ${other.length}: ${other[0].name} (${other[0].reason})${other.length > 1 ? ` and ${other.length - 1} more` : ''}` : ''
  return `removed ${counted(p.deleted, what)}${p.reclaimed ? `, freed ${freedText(p.reclaimed)}` : ''}${keptShares}${kept}`
}

export type HostPrune = { host: string; result?: Result; error?: string }

/** One line over every host: "Removed 5 volumes on 3 hosts, freed 1.2 GB. Failed on 1 host". */
export function pruneTotal(rs: HostPrune[], what: string): string {
  const ok = rs.filter((r) => r.result)
  const failed = rs.length - ok.length
  const hosts = (n: number) => counted(n, 'hosts')
  const deleted = ok.reduce((n, r) => n + r.result!.deleted, 0)
  const freed = ok.reduce((n, r) => n + r.result!.reclaimed, 0)
  const done =
    ok.length === 0
      ? ''
      : what === 'build cache'
        ? `Freed ${freedText(freed)} of build cache on ${hosts(ok.length)}`
        : `Removed ${counted(deleted, what)} on ${hosts(ok.length)}${freed ? `, freed ${freedText(freed)}` : ''}`
  return [done, failed ? `Failed on ${hosts(failed)}` : ''].filter(Boolean).join('. ')
}
