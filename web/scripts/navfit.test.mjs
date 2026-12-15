// Tests for src/navfit.ts (how many nav items fit beside More). Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { fitCount, inSection } from '../src/navfit.ts'

const tabs = Array(8).fill(68)

test('everything shows when it all fits, with no More', () => {
  assert.equal(fitCount(tabs, 8 * 68, 68), 8)
  assert.equal(fitCount(tabs, 951, 68), 8)
})

test('a phone keeps what fits beside More', () => {
  // 382 px (iPhone Duo folded): 4 tabs + More
  assert.equal(fitCount(tabs, 382, 68), 4)
  // 402 px phone: 4 tabs + More (5 × 68 = 340, a sixth would need 408)
  assert.equal(fitCount(tabs, 402, 68), 4)
  // 594 px (Duo folded, landscape): all 8 fit (544)
  assert.equal(fitCount(tabs, 594, 68), 8)
})

test('uneven widths count in order', () => {
  assert.equal(fitCount([90, 110, 80, 100, 70, 80, 70, 90], 500, 70), 4)
})

test('the first item always shows', () => {
  assert.equal(fitCount([200, 200], 150, 80), 1)
})

test('sections match their own pages only', () => {
  assert.equal(inSection('/', '/', true), true)
  assert.equal(inSection('/stacks', '/', true), false)
  assert.equal(inSection('/stacks/abc', '/stacks'), true)
  assert.equal(inSection('/stacksfoo', '/stacks'), false)
})
