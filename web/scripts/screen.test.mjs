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
  const l = screenLayout({ width: 951, height: 669, coarse: true })
  assert.deepEqual(l, { width: 951, compact: false, twoPane: true, pageEnd: 476, paneStart: 476, keepPane: true })
})

test('a fold reported as two segments lines the panes up with the hinge', () => {
  const l = screenLayout({ width: 960, coarse: true, segments: [{ x: 0, width: 470 }, { x: 490, width: 470 }] })
  assert.deepEqual(l, { width: 960, compact: false, twoPane: true, pageEnd: 470, paneStart: 490, keepPane: true })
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

test('an iPad held upright splits down the middle', () => {
  for (const width of [820, 834, 1000]) {
    const l = screenLayout({ width, coarse: true })
    assert.equal(l.twoPane, true, String(width))
    assert.equal(l.paneStart, Math.round(width / 2), String(width))
  }
})

test('an iPad on its side gives the page more room than the details', () => {
  for (const [width, pane] of [[1024, 410], [1180, 472], [1366, 546], [1600, 560]]) {
    const l = screenLayout({ width, coarse: true })
    assert.equal(l.twoPane, true, String(width))
    assert.equal(width - l.paneStart, pane, String(width))
    assert.equal(l.pageEnd, l.paneStart, String(width))
  }
})

test('an iPad mini upright, Split View and Slide Over keep one pane', () => {
  assert.equal(screenLayout({ width: 744, coarse: true }).twoPane, false)
  const slide = screenLayout({ width: 375, coarse: true })
  assert.equal(slide.compact, true)
  assert.equal(slide.twoPane, false)
})

test('the empty side pane stays only on a wide screen', () => {
  assert.equal(screenLayout({ width: 834, height: 1210, coarse: true }).keepPane, false) // iPad upright
  assert.equal(screenLayout({ width: 1210, height: 834, coarse: true }).keepPane, true) // iPad on its side
  assert.equal(screenLayout({ width: 1440, height: 900, coarse: false }).keepPane, false) // desktop
})
