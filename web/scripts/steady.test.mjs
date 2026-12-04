// Tests for src/steady.ts (lists that hold still during live updates). Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { steadySort } from '../src/steady.ts'

const key = (c) => c.id
const byCpu = (a, b) => b.cpu - a.cpu
const names = (r) => r.items.map(key).join(',')

test('the first sort is a plain sort', () => {
  const r = steadySort([{ id: 'a', cpu: 1 }, { id: 'b', cpu: 5 }], key, byCpu, undefined, false)
  assert.equal(names(r), 'b,a')
  assert.deepEqual(r.order, ['b', 'a'])
})

test('new numbers for the same containers keep the order', () => {
  const r = steadySort([{ id: 'a', cpu: 9 }, { id: 'b', cpu: 5 }], key, byCpu, ['b', 'a'], false)
  assert.equal(names(r), 'b,a')
})

test('a re-sort, or a container coming or going, sorts afresh', () => {
  assert.equal(names(steadySort([{ id: 'a', cpu: 9 }, { id: 'b', cpu: 5 }], key, byCpu, ['b', 'a'], true)), 'a,b')
  assert.equal(names(steadySort([{ id: 'a', cpu: 9 }, { id: 'c', cpu: 5 }], key, byCpu, ['b', 'a'], false)), 'a,c')
  assert.equal(names(steadySort([{ id: 'a', cpu: 9 }], key, byCpu, ['b', 'a'], false)), 'a')
})
