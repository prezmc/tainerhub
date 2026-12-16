// Renaming a stack (see internal/api/rename.go): checking the new name
// before asking the hub, and the report the hub's check returns.

/** What the hub's rename check found (GET /api/stacks/{id}/rename?name=). */
export interface RenameReport {
  host: string
  name: string
  newName: string
  blockers: string[]
  warnings: string[]
  /** Volumes copied to the new name. */
  copy: { kind: 'volume'; name: string; size: number }[]
  /** Volumes used as they are (external, or a fixed name). */
  kept: string[]
  /** Volumes created again with the same settings (their data is elsewhere, such as NFS). */
  remade: string[]
  totalBytes: number
  sizeUnknown?: boolean
  diskFree?: number
}

/** Why name can't be the stack's new name ('' when it can), as wire.ValidStackName has it. */
export function stackNameProblem(name: string, current: string): string {
  if (name === '') return 'Enter a name.'
  if (name === current) return `It's called ${current} already.`
  if (name.length > 63) return 'Use at most 63 characters.'
  if (!/^[a-z0-9][a-z0-9_-]*$/.test(name)) return "Use lowercase letters, digits, '-' and '_', starting with a letter or digit."
  return ''
}

/**
 * Whether compose got a project's name from the folder it was started in
 * (/root gives root), as it does when nothing else names it.
 */
export function namedAfterFolder(name: string, dir: string | undefined): boolean {
  const base = (dir ?? '').replace(/\/+$/, '').split('/').pop() ?? ''
  return base !== '' && base.toLowerCase().replace(/[^a-z0-9_-]/g, '').replace(/^[_-]+/, '') === name
}

/** The volume a copy goes to: <new>_<key> for <old>_<key>. */
export function renamedVolume(volume: string, from: string, to: string): string {
  return volume.startsWith(from + '_') ? to + volume.slice(from.length) : volume
}
