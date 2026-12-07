// What "Check for updates" reports, on the Containers page, the Stacks page
// and a stack's page. Pure, so it can be tested (scripts/checkupdates.test.mjs).

/** One host's answer to POST /api/hosts/{id}/check-updates (wire.ImageUpdates). */
export interface UpdateCheck {
  /** Per image reference: whether the registry has a newer image for its tag. */
  images?: Record<string, boolean>
  /** Per container ID: whether the image it runs is behind the registry's. Missing from older agents. */
  containers?: Record<string, boolean>
}

/** The fields of a container the summaries need. */
export interface CheckedContainer {
  id: string
  hostId: string
  image: string
  project?: string
}

/** Whether c is behind after its host's check: by container when the agent says, else by its image's tag. */
export function behind(c: CheckedContainer, r: UpdateCheck | undefined): boolean {
  if (!r) return false
  if (r.containers && c.id in r.containers) return r.containers[c.id]
  return !!r.images?.[c.image]
}

const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`

/** Containers page: how many images have a newer version, on every host checked. */
export function summarizeImages(results: Map<string, UpdateCheck>): string {
  let found = 0
  for (const r of results.values()) found += Object.values(r.images ?? {}).filter(Boolean).length
  return found ? `${plural(found, 'newer image')} available` : 'Everything is up to date'
}

/**
 * Stacks: which of the given stacks have a container behind. Stacks whose
 * host wasn't checked (offline, or the check failed) are left out.
 */
export function stacksBehind(stacks: { hostId: string; name: string }[], containers: CheckedContainer[], results: Map<string, UpdateCheck>): string[] {
  return stacks
    .filter((s) => results.has(s.hostId) && containers.some((c) => c.hostId === s.hostId && c.project === s.name && behind(c, results.get(s.hostId))))
    .map((s) => s.name)
}

/** Stacks page: the stacks with newer images, by name. */
export function summarizeStacks(stacks: { hostId: string; name: string }[], containers: CheckedContainer[], results: Map<string, UpdateCheck>): string {
  const names = stacksBehind(stacks, containers, results)
  if (names.length === 0) return 'Every stack is up to date'
  const shown = names.slice(0, 3).join(', ') + (names.length > 3 ? ` and ${names.length - 3} more` : '')
  return `${plural(names.length, 'stack')} with newer images: ${shown}`
}

/** A stack's page: how many of its containers are behind. */
export function summarizeStack(stack: { hostId: string; name: string }, containers: CheckedContainer[], results: Map<string, UpdateCheck>): string {
  const r = results.get(stack.hostId)
  const n = containers.filter((c) => c.hostId === stack.hostId && c.project === stack.name && behind(c, r)).length
  return n ? `${plural(n, 'container')} in ${stack.name} ${n === 1 ? 'has' : 'have'} a newer image` : `${stack.name} is up to date`
}

/** The oldest of the hosts' last checks, so "checked X ago" holds for all of them; unset if any host hasn't checked yet. */
export function lastChecked(hosts: { imagesCheckedAt?: string }[]): string | undefined {
  if (hosts.length === 0 || !hosts.every((h) => h.imagesCheckedAt)) return undefined
  return hosts.map((h) => h.imagesCheckedAt!).sort((a, b) => Date.parse(a) - Date.parse(b))[0]
}
