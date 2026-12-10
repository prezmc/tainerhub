// Disk use per container, as the agent measured it (every half hour).
// Older agents don't send it: those containers show no figure and sort last.

export interface ContainerSize {
  /** Bytes the container wrote itself (its writable layer), not the image. */
  rw: number
  /** Bytes in the Docker volumes it mounts (local ones; shared volumes count for each container). */
  volumes?: number
  /** Unix seconds of the measurement. */
  at: number
  /** Each volume it mounts, adding up to volumes (missing from older agents). */
  volume_list?: VolumeSize[]
  /** Host folders it bind-mounts, measured every few hours (missing from older agents). */
  folders?: FolderSize[]
}

/** A Docker volume a container mounts. */
export interface VolumeSize {
  name: string
  /** Where Docker keeps its files on the host. */
  path?: string
  /** Missing when Docker didn't measure it, or it's a network share. */
  bytes?: number
  /** It mounts a network share (or another driver): not on this host's disk, not counted. */
  network?: boolean
}

/** A host folder's disk use: only the folder's own disk, not a share mounted inside it. */
export interface FolderSize {
  path: string
  /** Missing until measured. */
  bytes?: number
  /** Measuring stopped early or couldn't read everything: bytes is a lower bound. */
  partial?: boolean
  /** Unix seconds of the measurement. */
  at?: number
  /** Filesystem type when the folder is on a network share (cifs, nfs4…): then it isn't measured. */
  network?: string
  /** Filesystems mounted inside it (a share, another disk), not counted. */
  mounts?: { path: string; type: string; network?: boolean }[]
}

/** Bytes in the host folders measured so far. */
export function foldersOf(s: ContainerSize): number {
  return (s.folders ?? []).reduce((a, f) => a + (f.bytes ?? 0), 0)
}

/** Total bytes: what it wrote, its volumes and host folders, or undefined when not measured. */
export function storageOf(c: { size?: ContainerSize }): number | undefined {
  return c.size ? c.size.rw + (c.size.volumes ?? 0) + foldersOf(c.size) : undefined
}

/** The total is a lower bound: a folder isn't measured yet, or only partly. */
export function storageIsPartial(s: ContainerSize): boolean {
  return (s.folders ?? []).some((f) => (f.bytes === undefined && !f.network) || f.partial)
}

/** Biggest first; containers without a figure last, then by name. */
export function byStorage(a: { name: string; size?: ContainerSize }, b: { name: string; size?: ContainerSize }): number {
  return (storageOf(b) ?? -1) - (storageOf(a) ?? -1) || a.name.localeCompare(b.name)
}

/** What a container's disk figure adds up, for column headers. */
export const DISK_TIP =
  "Disk: what the container wrote itself, plus the volumes and host folders it mounts (not its image, which containers share). A volume or folder that several containers mount counts for each. TainerHub's stacks folder, which the agent mounts, isn't counted for it: its files belong to the stacks."

/** Disk sizes in decimal units, like `docker system df`: 0 B, 12 KB, 40 MB, 1.2 GB. */
/**
 * Compact size for tight columns: "649M", "1.8G", "12G". base is 1024 for
 * memory (as mem() counts) and 1000 for disk (as bytes() counts).
 */
export function short(n: number | undefined, base: 1000 | 1024): string {
  if (!n) return '–'
  const units = ['B', 'K', 'M', 'G', 'T']
  let i = 0
  while (n >= base && i < units.length - 1) {
    n /= base
    i++
  }
  // 999.6M would round to "1000M": move up a unit instead.
  if (Math.round(n) >= 1000 && i < units.length - 1) {
    n /= base
    i++
  }
  // One decimal only for small G and T figures; "9M" reads better than "9.0M".
  return `${i >= 3 && n < 10 ? n.toFixed(1) : Math.round(n)}${units[i]}`
}

export function bytes(n?: number): string {
  if (n === undefined) return '–'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (n >= 1000 && i < units.length - 1) {
    n /= 1000
    i++
  }
  return `${i > 0 && n < 10 ? n.toFixed(1) : Math.round(n)} ${units[i]}`
}

/** The line under the figure, e.g. "40 MB written by the container, 1.2 GB in volumes, 38 GB in host folders". */
export function storageDetail(s: ContainerSize): string {
  const parts = [`${bytes(s.rw)} written by the container`]
  if (s.volumes) parts.push(`${bytes(s.volumes)} in volumes`)
  if (s.folders?.some((f) => f.bytes !== undefined)) parts.push(`${storageIsPartial(s) ? 'at least ' : ''}${bytes(foldersOf(s))} in host folders`)
  return parts.join(', ')
}

/** A host folder's size as shown: "38 GB", "at least 12 GB", "network share (cifs)" or "not measured yet". */
export function folderText(f: FolderSize): string {
  if (f.network) return `network share (${f.network})`
  if (f.bytes === undefined) return 'not measured yet'
  return `${f.partial ? 'at least ' : ''}${bytes(f.bytes)}`
}

/**
 * Notes on what a folder's size leaves out: the folder itself being a
 * network share, and filesystems mounted inside it.
 */
export function folderNotes(f: FolderSize): string[] {
  if (f.network) return [`On a network share, not this host's disk: not counted.`]
  return (f.mounts ?? []).map((m) =>
    m.network ? `A network share (${m.type}) is mounted at ${m.path}: not counted.` : `Another disk (${m.type}) is mounted at ${m.path}: not counted.`,
  )
}

/** One line of the storage breakdown. */
export interface StorageRow {
  key: string
  kind: 'rw' | 'volume' | 'folder'
  label: string
  /** The size as shown: "1.2 GB", "at least 3 GB", "network share", "not measured". */
  text: string
  /** Bytes counted in the total, for sorting. */
  bytes: number
  /** Unix seconds of a folder's own measurement. */
  at?: number
  notes: string[]
  network?: boolean
  /** A volume's folder on the host. */
  path?: string
}

/** A volume's name as shown: unnamed (anonymous) ones by their short ID. */
export function volumeLabel(name: string): string {
  return /^[0-9a-f]{64}$/.test(name) ? `unnamed volume ${name.slice(0, 12)}` : `volume ${name}`
}

/**
 * Every part of a container's storage, so the lines add up to the total:
 * what it wrote, each volume and each host folder, biggest first in each.
 */
export function storageRows(s: ContainerSize): StorageRow[] {
  const desc = (a: StorageRow, b: StorageRow) => b.bytes - a.bytes || a.label.localeCompare(b.label)
  const rows: StorageRow[] = [{ key: 'rw', kind: 'rw', label: 'Written by the container', text: bytes(s.rw), bytes: s.rw, notes: [] }]
  if (s.volume_list) {
    rows.push(
      ...s.volume_list
        .map((v): StorageRow => ({
          key: 'v:' + v.name,
          kind: 'volume',
          label: volumeLabel(v.name),
          text: v.network ? 'network share' : v.bytes === undefined ? 'not measured' : bytes(v.bytes),
          bytes: v.bytes ?? 0,
          notes: v.network ? ["Its files aren't on this host's disk: not counted."] : [],
          network: v.network,
          path: v.path,
        }))
        .sort(desc),
    )
  } else if (s.volumes) {
    rows.push({ key: 'volumes', kind: 'volume', label: 'Volumes', text: bytes(s.volumes), bytes: s.volumes, notes: [] })
  }
  rows.push(
    ...(s.folders ?? [])
      .map((f): StorageRow => ({
        key: 'f:' + f.path,
        kind: 'folder',
        label: f.path,
        text: folderText(f),
        bytes: f.bytes ?? 0,
        at: f.at,
        notes: folderNotes(f),
        network: !!f.network,
      }))
      .sort(desc),
  )
  return rows
}
