// Who may manage what, for the buttons the UI shows. The hub decides (see
// internal/api/owner.go); this only keeps the UI from offering what it would
// refuse. Kept free of React so `npm test` can check it.
//
// Power users manage the stacks they created and those stacks' containers.
// Operators run every stack and container, and edit the stacks they created.
// Admins do everything.

import type { Role } from './api'

// The same order as api.ts's roleRank (imported by type only, so node can
// run this file in tests).
const roleRank: Record<Role, number> = { viewer: 1, power: 2, operator: 3, admin: 4, owner: 5 }

type Me = { id: string; role: Role }
type StackLike = { name: string; hostId: string; ownerId?: string; id?: string }
type ContainerLike = { hostId: string; project?: string }

/** "hostId/project" keys of the stacks u created. */
export function ownedProjects(stacks: readonly StackLike[] | undefined, u: Me | undefined): Set<string> {
  const out = new Set<string>()
  if (!u) return out
  for (const s of stacks ?? []) if (s.id && s.ownerId && s.ownerId === u.id) out.add(`${s.hostId}/${s.name}`)
  return out
}

/** The container belongs to one of u's stacks. */
export const isMine = (c: ContainerLike, owned: Set<string>) => !!c.project && owned.has(`${c.hostId}/${c.project}`)

/** u may start, stop, update and remove the container. */
export function canManageContainer(u: Me | undefined, c: ContainerLike, owned: Set<string>): boolean {
  if (!u) return false
  if (roleRank[u.role] >= roleRank.operator) return true
  return roleRank[u.role] >= roleRank.power && isMine(c, owned)
}

/** u may run the stack's lifecycle actions (deploy, stop, restart…). */
export function canRunStack(u: Me | undefined, s: StackLike): boolean {
  if (!u || !s.id) return false
  if (roleRank[u.role] >= roleRank.operator) return true
  return roleRank[u.role] >= roleRank.power && !!s.ownerId && s.ownerId === u.id
}

/** u may see and change the stack's files, and delete it. */
export function canEditStack(u: Me | undefined, s: StackLike): boolean {
  if (!u || !s.id) return false
  if (roleRank[u.role] >= roleRank.admin) return true
  return roleRank[u.role] >= roleRank.power && !!s.ownerId && s.ownerId === u.id
}

/** u may create stacks and containers (New container, New stack). */
export const canCreate = (u: Me | undefined) => !!u && roleRank[u.role] >= roleRank.power

/** u's role limits them to their own things, so "Only mine" is worth offering. */
export const ownOnly = (u: Me | undefined) => !!u && roleRank[u.role] >= roleRank.power && roleRank[u.role] < roleRank.admin

/**
 * The list narrowed to one host (hostId "" for all) and, with mine, to the
 * caller's own items.
 */
export function narrow<T extends { hostId: string }>(items: readonly T[], hostId: string, mine: ((x: T) => boolean) | null): T[] {
  return items.filter((x) => (!hostId || x.hostId === hostId) && (!mine || mine(x)))
}
