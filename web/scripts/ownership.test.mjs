// Tests for src/ownership.ts. Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { canCreate, canEditStack, canManageContainer, canRunStack, isMine, narrow, ownOnly, ownedProjects } from '../src/ownership.ts'

const pat = { id: 'u-pat', role: 'power' }
const stacks = [
  { id: 's1', name: 'blog', hostId: 'h1', ownerId: 'u-pat' },
  { id: 's2', name: 'wiki', hostId: 'h1', ownerId: 'u-ann' },
  { id: 's3', name: 'old', hostId: 'h1' }, // from before owners were recorded
  { name: 'blog', hostId: 'h2' }, // same name, started outside TainerHub on another host
]

test('ownedProjects keys the caller\'s stacks by host and name', () => {
  assert.deepEqual([...ownedProjects(stacks, pat)], ['h1/blog'])
  assert.equal(ownedProjects(stacks, undefined).size, 0)
  assert.equal(ownedProjects(stacks, { id: '', role: 'power' }).size, 0)
})

test('containers: power users manage their own stacks\' only', () => {
  const owned = ownedProjects(stacks, pat)
  const mine = { hostId: 'h1', project: 'blog' }
  assert.equal(isMine(mine, owned), true)
  assert.equal(canManageContainer(pat, mine, owned), true)
  assert.equal(canManageContainer(pat, { hostId: 'h2', project: 'blog' }, owned), false)
  assert.equal(canManageContainer(pat, { hostId: 'h1', project: 'wiki' }, owned), false)
  assert.equal(canManageContainer(pat, { hostId: 'h1' }, owned), false)
  assert.equal(canManageContainer({ id: 'u-pat', role: 'viewer' }, mine, owned), false)
  assert.equal(canManageContainer({ id: 'x', role: 'operator' }, { hostId: 'h1' }, new Set()), true)
})

test('stacks: run and edit', () => {
  assert.equal(canRunStack(pat, stacks[0]), true)
  assert.equal(canEditStack(pat, stacks[0]), true)
  for (const s of stacks.slice(1)) {
    assert.equal(canRunStack(pat, s), false, s.name)
    assert.equal(canEditStack(pat, s), false, s.name)
  }
  const op = { id: 'u-op', role: 'operator' }
  assert.equal(canRunStack(op, stacks[1]), true)
  assert.equal(canEditStack(op, stacks[1]), false)
  assert.equal(canEditStack({ id: 'u-op', role: 'operator' }, { id: 's9', name: 'x', hostId: 'h', ownerId: 'u-op' }), true)
  assert.equal(canEditStack({ id: 'a', role: 'admin' }, stacks[2]), true)
  assert.equal(canRunStack({ id: 'a', role: 'admin' }, stacks[3]), false) // unmanaged: nothing to run
})

test('roles that create and that get "Only mine"', () => {
  assert.equal(canCreate(pat), true)
  assert.equal(canCreate({ id: 'v', role: 'viewer' }), false)
  assert.equal(ownOnly(pat), true)
  assert.equal(ownOnly({ id: 'o', role: 'operator' }), true)
  assert.equal(ownOnly({ id: 'a', role: 'admin' }), false)
  assert.equal(ownOnly({ id: 'v', role: 'viewer' }), false)
})

test('narrow filters by host and by owner', () => {
  const items = [{ hostId: 'h1', n: 1 }, { hostId: 'h2', n: 2 }, { hostId: 'h1', n: 3 }]
  assert.deepEqual(narrow(items, '', null).map((x) => x.n), [1, 2, 3])
  assert.deepEqual(narrow(items, 'h1', null).map((x) => x.n), [1, 3])
  assert.deepEqual(narrow(items, 'h1', (x) => x.n > 1).map((x) => x.n), [3])
})
