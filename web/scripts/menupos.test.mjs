import { test } from 'node:test'
import assert from 'node:assert/strict'
import { menuPosition } from '../src/menupos.ts'

const phone = { width: 390, height: 844 }
const btn = (top, left = 340, size = 36) => ({ top, bottom: top + size, left, right: left + size })

test('opens below the button, right edges lined up', () => {
  const p = menuPosition(btn(100), { width: 180, height: 300 }, phone)
  assert.equal(p.top, 140)
  assert.equal(p.bottom, undefined)
  assert.equal(p.left, 376 - 180)
  assert.equal(p.maxHeight, Math.round(844 * 0.7)) // room below, capped at 70% of the screen
})

test('opens above a button near the bottom of the screen (the phone card case)', () => {
  const p = menuPosition(btn(560), { width: 180, height: 400 }, phone)
  assert.equal(p.top, undefined)
  assert.equal(p.bottom, 844 - 560 + 4)
  assert.ok(p.maxHeight >= 400, 'all of it fits above')
})

test('stays below when it fits there, even if there is more room above', () => {
  const p = menuPosition(btn(600), { width: 180, height: 150 }, phone)
  assert.equal(p.top, 640)
})

test('too tall for either side: takes the bigger side and scrolls', () => {
  const p = menuPosition(btn(100), { width: 180, height: 2000 }, { width: 390, height: 500 })
  assert.equal(p.bottom, undefined)
  assert.equal(p.maxHeight, 350) // capped at 70% of the screen
  const q = menuPosition(btn(380), { width: 180, height: 2000 }, { width: 390, height: 500 })
  assert.equal(q.top, undefined)
  assert.equal(q.maxHeight, 350)
})

test('a button near the left edge: the menu hangs right instead of running off', () => {
  const p = menuPosition(btn(100, 12), { width: 180, height: 100 }, phone)
  assert.equal(p.left, 12)
})

test('never past either side of a narrow screen', () => {
  const p = menuPosition(btn(100, 300), { width: 320, height: 100 }, { width: 340, height: 700 })
  assert.equal(p.left, 340 - 8 - 320)
  const q = menuPosition(btn(100, 200), { width: 120, height: 100 }, { width: 240, height: 700 })
  assert.ok(q.left + 120 <= 240 - 8)
})
