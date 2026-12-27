import { test } from 'node:test'
import assert from 'node:assert/strict'
import { isAnonymousVolume, pruneText, pruneTotal, unusedVolumes, volumesText } from '../src/prune.ts'

const hex = 'a1'.repeat(32)

test('which unused volumes a full prune deletes', () => {
  const v = (name, o = {}) => ({ name, created: 't1', usedBy: [], ...o })
  const u = unusedVolumes([v('app_data'), v(hex), v('in_use', { usedBy: ['web'] }), v('nas', { share: { type: 'nfs' } }), v('tainerhub_db', { project: 'tainerhub' })], 'tainerhub')
  const { remove, ...rest } = u
  // Never the volume in use or the network share.
  assert.deepEqual(remove, ['app_data', hex, 'tainerhub_db'].map((name) => ({ name, created: 't1' })))
  assert.deepEqual(rest, { named: ['app_data', 'tainerhub_db'], anonymous: 1, own: ['tainerhub_db'], shares: ['nas'] })
})

test('pruning anonymous volumes leaves named ones alone', () => {
  const v = (name, o = {}) => ({ name, created: 't1', usedBy: [], ...o })
  const busy = 'b2'.repeat(32)
  const u = unusedVolumes([v('app_data'), v(hex), v(busy, { usedBy: ['web'] }), v('nas', { share: { type: 'nfs' } })], undefined, true)
  assert.deepEqual(u, { remove: [{ name: hex, created: 't1' }], named: [], anonymous: 1, own: [], shares: [] })
  assert.equal(volumesText(u, true), '1 anonymous')
  assert.equal(volumesText(unusedVolumes([v('app_data')], undefined, true), true), 'no unused anonymous volumes')
})

test('anonymous volume names', () => {
  assert.equal(isAnonymousVolume(hex), true)
  assert.equal(isAnonymousVolume(hex.slice(1)), false)
  assert.equal(isAnonymousVolume('app_data'), false)
})

test("one host's result", () => {
  assert.equal(pruneText({ deleted: 3, reclaimed: 2 * 1024 ** 3 }, 'volumes'), 'removed 3 volumes, freed 2.0 GB')
  assert.equal(pruneText({ deleted: 1, reclaimed: 0 }, 'networks'), 'removed 1 network')
  const kept = [
    { name: 'nas', reason: 'network share (NFS nas:/x): delete it on its own' },
    { name: 'a', reason: 'in use' },
    { name: 'b', reason: 'in use' },
  ]
  assert.equal(pruneText({ deleted: 0, reclaimed: 0, kept }, 'volumes'), 'removed 0 volumes. Kept 1 network share. Kept 2: a (in use) and 1 more')
})

test('the total over all hosts, failures included', () => {
  const ok = (host, deleted, reclaimed) => ({ host, result: { deleted, reclaimed } })
  assert.equal(pruneTotal([ok('a', 2, 1024 ** 2), ok('b', 3, 1024 ** 2)], 'volumes'), 'Removed 5 volumes on 2 hosts, freed 2.0 MB')
  assert.equal(pruneTotal([ok('a', 2, 0), { host: 'b', error: 'offline' }], 'networks'), 'Removed 2 networks on 1 host. Failed on 1 host')
  assert.equal(pruneTotal([{ host: 'b', error: 'offline' }], 'images'), 'Failed on 1 host')
  assert.equal(pruneTotal([ok('a', 9, 1024 ** 2)], 'build cache'), 'Freed 1.0 MB of build cache on 1 host')
})
