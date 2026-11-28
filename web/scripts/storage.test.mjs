// Tests for src/storage.ts (container disk use). Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { byStorage, bytes, folderNotes, folderText, storageDetail, storageIsPartial, storageOf } from '../src/storage.ts'

test('formatting sizes', () => {
  assert.equal(bytes(undefined), '–')
  assert.equal(bytes(0), '0 B')
  assert.equal(bytes(999), '999 B')
  assert.equal(bytes(12_345), '12 KB')
  assert.equal(bytes(40_000_000), '40 MB')
  assert.equal(bytes(1_234_000_000), '1.2 GB')
  assert.equal(bytes(3_000_000_000_000), '3.0 TB')
})

test('total and detail', () => {
  assert.equal(storageOf({}), undefined)
  assert.equal(storageOf({ size: { rw: 0, at: 1 } }), 0)
  assert.equal(storageOf({ size: { rw: 40_000_000, volumes: 1_200_000_000, at: 1 } }), 1_240_000_000)
  assert.equal(storageDetail({ rw: 40_000_000, at: 1 }), '40 MB written by the container')
  assert.equal(storageDetail({ rw: 40_000_000, volumes: 1_200_000_000, at: 1 }), '40 MB written by the container, 1.2 GB in volumes')
})

test('sorting: biggest first, unmeasured (older agents) last', () => {
  const cs = [
    { name: 'old-agent' },
    { name: 'small', size: { rw: 10, at: 1 } },
    { name: 'empty', size: { rw: 0, at: 1 } },
    { name: 'big', size: { rw: 10, volumes: 5000, at: 1 } },
    { name: 'also-old' },
  ]
  assert.deepEqual(cs.sort(byStorage).map((c) => c.name), ['big', 'small', 'empty', 'also-old', 'old-agent'])
})

test('host folders', () => {
  const s = { rw: 16_000, at: 1, folders: [{ path: '/opt/kivo', bytes: 38_000_000_000, at: 1 }] }
  assert.equal(storageOf({ size: s }), 38_000_016_000)
  assert.equal(storageDetail(s), '16 KB written by the container, 38 GB in host folders')
  assert.equal(storageIsPartial(s), false)
  assert.equal(folderText(s.folders[0]), '38 GB')

  // One folder not measured yet, one cut short: the total is a lower bound.
  const p = { rw: 0, at: 1, volumes: 1_000_000, folders: [{ path: '/a', bytes: 2_000_000, partial: true, at: 1 }, { path: '/b' }] }
  assert.equal(storageIsPartial(p), true)
  assert.equal(storageDetail(p), '0 B written by the container, 1.0 MB in volumes, at least 2.0 MB in host folders')
  assert.equal(folderText(p.folders[0]), 'at least 2.0 MB')
  assert.equal(folderText(p.folders[1]), 'not measured yet')
  // Nothing measured yet: no folder part.
  assert.equal(storageDetail({ rw: 5, at: 1, folders: [{ path: '/b' }] }), '5 B written by the container')

  // A big host folder sorts first.
  const cs = [{ name: 'db', size: { rw: 0, volumes: 165_000_000, at: 1 } }, { name: 'kivo', size: s }]
  assert.deepEqual(cs.sort(byStorage).map((c) => c.name), ['kivo', 'db'])
})

test('network shares', () => {
  const s = {
    rw: 0,
    at: 1,
    folders: [
      { path: '/mnt/media', network: 'cifs', at: 1 },
      { path: '/opt/kivo', bytes: 5_000_000, at: 1, mounts: [{ path: 'media', type: 'nfs4', network: true }, { path: 'big', type: 'xfs' }] },
    ],
  }
  // A network folder isn't counted, and doesn't make the total a lower bound.
  assert.equal(storageOf({ size: s }), 5_000_000)
  assert.equal(storageIsPartial(s), false)
  assert.equal(folderText(s.folders[0]), 'network share (cifs)')
  assert.deepEqual(folderNotes(s.folders[0]), ["On a network share, not this host's disk: not counted."])
  assert.deepEqual(folderNotes(s.folders[1]), ['A network share (nfs4) is mounted at media: not counted.', 'Another disk (xfs) is mounted at big: not counted.'])
})
