// The order a stack's services start in, from depends_on (and network_mode
// "service:x", which compose also waits for). Compose follows it on deploy
// and start; the agent puts it back after Docker restarts (see
// internal/agent/startorder.go). Separate so pages without it don't load
// the YAML parser.
import { parse } from 'yaml'

export type Condition = 'started' | 'healthy' | 'completed'

export interface Dep {
  service: string
  condition: Condition
}

/** One step: services that start together, each with what it waits for. */
export type Step = { service: string; after: Dep[] }[]

const cond = (c: unknown): Condition => (c === 'service_healthy' ? 'healthy' : c === 'service_completed_successfully' ? 'completed' : 'started')

/** Each service's dependencies, or null if the file can't be read. */
export function dependencies(compose: string): Record<string, Dep[]> | null {
  let doc: unknown
  try {
    doc = parse(compose || '')
  } catch {
    return null
  }
  const services = (doc as { services?: unknown } | null)?.services
  if (!services || typeof services !== 'object') return null
  const out: Record<string, Dep[]> = {}
  for (const [name, svc] of Object.entries(services as Record<string, unknown>)) {
    const deps: Dep[] = []
    const s = (svc ?? {}) as { depends_on?: unknown; network_mode?: unknown }
    if (Array.isArray(s.depends_on)) {
      for (const d of s.depends_on) if (typeof d === 'string') deps.push({ service: d, condition: 'started' })
    } else if (s.depends_on && typeof s.depends_on === 'object') {
      for (const [d, v] of Object.entries(s.depends_on as Record<string, unknown>)) deps.push({ service: d, condition: cond((v as { condition?: unknown } | null)?.condition) })
    }
    if (typeof s.network_mode === 'string' && s.network_mode.startsWith('service:')) {
      const d = s.network_mode.slice('service:'.length)
      if (!deps.some((x) => x.service === d)) deps.push({ service: d, condition: 'started' })
    }
    out[name] = deps.filter((d) => d.service in (services as object))
  }
  return out
}

/** The services in steps: each step starts after the ones before it. [] when nothing depends on anything. */
export function startSteps(compose: string): Step[] {
  const deps = dependencies(compose)
  if (!deps || !Object.values(deps).some((d) => d.length > 0)) return []
  const level: Record<string, number> = {}
  const depth = (n: string, seen: Set<string>): number => {
    if (n in level) return level[n]
    if (seen.has(n)) return 0 // a cycle: compose refuses it anyway
    seen.add(n)
    const l = Math.max(-1, ...deps[n].map((d) => depth(d.service, seen))) + 1
    level[n] = l
    return l
  }
  const names = Object.keys(deps).sort()
  for (const n of names) depth(n, new Set())
  const steps: Step[] = []
  for (const n of names) (steps[level[n]] ??= []).push({ service: n, after: deps[n] })
  return steps.filter(Boolean)
}

export const conditionText: Record<Condition, string> = {
  started: 'has started',
  healthy: 'is healthy',
  completed: 'has finished',
}
