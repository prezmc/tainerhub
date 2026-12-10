// Container CPU on the same scale as the host's.
//
// Agents measure a container's CPU the way `docker stats` does: 100% is one
// core, so a container can reach 1200% on a 12-core server. The host's CPU
// is a share of all its cores (0-100). Shown side by side, "107%" for a
// container next to "9%" for its host reads as a contradiction, though
// both say the same thing. So the UI shows a container's CPU as a share of
// its host (107% of one core on 12 cores = 8.9%), with the cores it keeps
// busy ("1.07 cores") alongside.

/** What a container needs for its CPU figures. */
export interface CpuOf {
  /** % of one core, as the agent sends it (missing when 0 or not measured). */
  cpu?: number
  /** Memory: when known, the stats arrived, so a missing cpu means 0. */
  mem?: number
  state?: string
}

/**
 * % of one core, or undefined when not measured. The API leaves out a CPU
 * that rounds to 0.0, so a running container whose memory came in with
 * the same stats is idle, not unmeasured.
 */
export function coreCpu(c: CpuOf): number | undefined {
  if (c.cpu !== undefined) return c.cpu
  if (c.state === 'running' && c.mem !== undefined) return 0
  return undefined
}

/** Share of the host's CPU (0-100) for a % of one core, given its cores. */
export function hostShare(cpu: number | undefined, ncpu: number | undefined): number | undefined {
  if (cpu === undefined) return undefined
  return cpu / Math.max(ncpu || 1, 1)
}

/** A share of the host's CPU: "0%", "0.4%", "8.9%", "42%". */
export function shareText(v: number | undefined): string {
  if (v === undefined) return '–'
  if (v === 0) return '0%'
  if (v < 0.1) return '<0.1%'
  return v < 10 ? `${v.toFixed(1)}%` : `${Math.round(v)}%`
}

/** Cores kept busy, from a % of one core: "0 cores", "0.25 cores", "1.07 cores", "12 cores". */
export function coresText(cpu: number | undefined): string {
  if (cpu === undefined) return '–'
  const n = cpu / 100
  if (n === 0) return '0 cores'
  const s = n < 0.01 ? '<0.01' : n < 10 ? n.toFixed(2) : n.toFixed(1)
  return `${s} ${s === '1.00' ? 'core' : 'cores'}`
}

/** The column figure: the container's share of its host. */
export function cpuText(c: CpuOf, ncpu: number | undefined): string {
  return shareText(hostShare(coreCpu(c), ncpu))
}

/** Both figures, for a tooltip or a second line: "8.9% of 12 cores · 1.07 cores busy". */
export function cpuDetail(c: CpuOf, ncpu: number | undefined): string {
  const cpu = coreCpu(c)
  if (cpu === undefined) return 'CPU not measured yet'
  const of = ncpu ? ` of ${ncpu} ${ncpu === 1 ? 'core' : 'cores'}` : ' of the host'
  return `${shareText(hostShare(cpu, ncpu))}${of} · ${coresText(cpu)} busy`
}

/**
 * How busy, on the host's scale: 'hot' from 80% of the host, 'warm' from
 * 50%, the same scale as the host's CPU bar and its "very busy" alert.
 */
export function cpuTone(share: number | undefined): 'hot' | 'warm' | undefined {
  if (share === undefined) return undefined
  if (share >= 80) return 'hot'
  if (share >= 50) return 'warm'
  return undefined
}

/** Text colour for a tone. */
export function cpuToneClass(share: number | undefined, normal: string): string {
  const t = cpuTone(share)
  return t === 'hot' ? 'text-rose-300' : t === 'warm' ? 'text-amber-300' : normal
}
