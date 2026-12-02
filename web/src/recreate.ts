// Updating one container on its own (Pull & recreate), in a stack or not:
// what the hub says it touches beyond the container (GET .../recreate), and
// the lines the confirmation shows. Kept free of React so `npm test` can
// check it.

/** The hub's answer to GET /api/hosts/{id}/containers/{cid}/recreate. */
export type RecreateNotes = {
  project?: string
  service?: string
  /** Set when TainerHub manages the project as a stack. */
  stackId?: string
  /** The project's other containers: they keep their current images. */
  siblings?: string[]
  /** Containers in its network: recreated to join the new one. */
  dependents?: string[]
  /** The image the stack's compose file names for this service, when it's another one. */
  fileImage?: string
  /** The stack runs a rollback. */
  rolledBack?: boolean
  /** Why it can't run now. */
  refusal?: string
}

/** What a recreate returned (the agent's RecreateResult). */
export type RecreateResult = { status: 'updated' | 'current'; oldImage?: string; newImage?: string; rejoined?: string[]; warnings?: string[] }

export type Note = { tone: 'info' | 'warn'; text: string }

const list = (names: string[]) => (names.length <= 3 ? names.join(', ') : `${names.slice(0, 3).join(', ')} and ${names.length - 3} more`)

/** The notes the confirmation shows for updating container `name` on its own. */
export function recreateNotes(name: string, n: RecreateNotes): Note[] {
  const out: Note[] = []
  const deps = n.dependents ?? []
  if (deps.length > 0) {
    const one = deps.length === 1
    out.push({
      tone: 'warn',
      text: `${list(deps)} ${one ? 'runs' : 'run'} in ${name}'s network and ${one ? 'loses' : 'lose'} it while ${name} is replaced. TainerHub recreates ${one ? 'it' : 'them'} afterwards to join the new ${name}, so ${one ? 'it restarts' : 'they restart'} too.`,
    })
  }
  if (n.fileImage) {
    out.push({
      tone: 'warn',
      text: `The ${n.project} stack's compose file has ${n.fileImage} for ${n.service || name}. Redeploying the stack puts that image back; change the file to keep this update.`,
    })
  }
  if (n.rolledBack) {
    out.push({ tone: 'warn', text: `The ${n.project} stack runs a rollback: redeploying it as it is goes back to the older images. Use Return to latest on its page to update the whole stack.` })
  }
  const sib = n.siblings ?? []
  if (sib.length > 0) {
    out.push({
      tone: 'info',
      text: `Only ${name} is updated: ${list(sib)} in the ${n.project} ${n.stackId ? 'stack' : 'compose project'} ${sib.length === 1 ? 'keeps its' : 'keep their'} current image${sib.length === 1 ? '' : 's'}.${n.stackId ? " The stack's Pull & redeploy updates them all together." : ''}`,
    })
  } else if (n.project && !n.stackId) {
    out.push({ tone: 'info', text: `It keeps its compose labels, so docker compose up afterwards leaves it on the new image.` })
  }
  return out
}

/** The toast text after an update: what else changed or went wrong. */
export function recreateDone(name: string, r: RecreateResult | undefined): { tone: 'good' | 'bad'; text: string }[] {
  if (!r) return [{ tone: 'good', text: `${name} updated` }]
  if (r.status === 'current') return [{ tone: 'good', text: `${name} is already on the newest image` }]
  const out: { tone: 'good' | 'bad'; text: string }[] = [
    { tone: 'good', text: r.rejoined?.length ? `${name} updated; ${list(r.rejoined)} rejoined its network` : `${name} updated` },
  ]
  for (const w of r.warnings ?? []) out.push({ tone: 'bad', text: w })
  return out
}
