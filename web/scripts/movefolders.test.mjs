// Tests for src/movefolders.ts. Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { excludeList } from '../src/movefolders.ts'

test('subfolders to leave out', () => {
  assert.deepEqual(excludeList(undefined), [])
  assert.deepEqual(excludeList(''), [])
  assert.deepEqual(excludeList(' , ,'), [])
  assert.deepEqual(excludeList('cache'), ['cache'])
  assert.deepEqual(excludeList('cache, /logs/old/ ,cache,cache/'), ['cache', 'logs/old'])
})
