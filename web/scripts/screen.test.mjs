// Tests for src/screen.ts (phone, folded and opened-up layouts). Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { screenLayout } from '../src/screen.ts'

test('a phone, or a foldable folded shut, is compact with one pane', () => {
  for (const width of [375, 466]) {
    const l = screenLayout({ width, coarse: true })
    assert.equal(l.compact, true, String(width))
    assert.equal(l.twoPane, false, String(width))
  }
})

test('a foldable opened up splits down the middle', () => {
  const l = screenLayout({ width: 951, coarse: true })
  assert.deepEqual(l, { width: 951, compact: false, twoPane: true, pageEnd: 476, paneStart: 476 })
})

test('a fold reported as two segments lines the panes up with the hinge', () => {
  const l = screenLayout({ width: 960, coarse: true, segments: [{ x: 0, width: 470 }, { x: 490, width: 470 }] })
  assert.deepEqual(l, { width: 960, compact: false, twoPane: true, pageEnd: 470, paneStart: 490 })
})

test('one segment (a seamless fold, or no fold) falls back to width', () => {
  assert.equal(screenLayout({ width: 466, coarse: true, segments: [{ x: 0, width: 466 }] }).twoPane, false)
  assert.equal(screenLayout({ width: 951, coarse: true, segments: [{ x: 0, width: 951 }] }).twoPane, true)
})

test('a desktop browser keeps the slide-over, whatever its width', () => {
  for (const width of [800, 1440]) {
    const l = screenLayout({ width, coarse: false })
    assert.equal(l.twoPane, false, String(width))
    assert.equal(l.compact, false, String(width))
  }
  assert.equal(screenLayout({ width: 500, coarse: false }).compact, true)
})
