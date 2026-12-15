// Tests for src/screen.ts (phone, folded and opened-up layouts). Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { screenLayout } from '../src/screen.ts'

// iPhone Duo sizes in Safari 27.1, as WebKit published them (width × small
// viewport height, CSS px): https://webkit.org/blog/18486/webkit-features-for-safari-27-1/
const DUO = {
  outerPortrait: { width: 382, height: 580 },
  outerLandscape: { width: 594, height: 368 },
  innerPortrait: { width: 669, height: 867 },
  innerLandscape: { width: 951, height: 585 },
  splitView: { width: 385, height: 571 },
}

test('a phone, or iPhone Duo folded shut, is compact with one pane and a tab bar', () => {
  for (const s of [{ width: 402, height: 874 }, DUO.outerPortrait, DUO.splitView]) {
    const l = screenLayout({ ...s, coarse: true })
    assert.equal(l.compact, true, JSON.stringify(s))
    assert.equal(l.twoPane, false, JSON.stringify(s))
    assert.equal(l.rail, false, JSON.stringify(s))
  }
})

test('iPhone Duo folded, on its side, puts navigation in a side rail', () => {
  const l = screenLayout({ ...DUO.outerLandscape, coarse: true })
  assert.equal(l.compact, true)
  assert.equal(l.rail, true)
  assert.equal(l.twoPane, false)
})

test('a tall or wide-enough screen gets no rail', () => {
  assert.equal(screenLayout({ width: 594, height: 0, coarse: true }).rail, false) // height unknown
  assert.equal(screenLayout({ width: 560, height: 600, coarse: true }).rail, false) // taller than wide
  assert.equal(screenLayout({ width: 932, height: 430, coarse: true }).rail, false) // a phone on its side: not compact
})

test('iPhone Duo opened up, upright, is one pane: too narrow to split', () => {
  const l = screenLayout({ ...DUO.innerPortrait, coarse: true })
  assert.equal(l.compact, false)
  assert.equal(l.twoPane, false)
})

test('iPhone Duo opened up, on its side, splits down the middle, on the hinge', () => {
  const l = screenLayout({ ...DUO.innerLandscape, coarse: true })
  assert.deepEqual(l, {
    width: 951,
    height: 0,
    compact: false,
    twoPane: true,
    pageEnd: 476,
    paneStart: 476,
    keepPane: true,
    rail: false,
    stacked: false,
    pageBottom: 0,
    paneTop: 0,
  })
})

test('a fold reported as two side-by-side segments (book pose) lines the panes up with the hinge', () => {
  const l = screenLayout({ ...DUO.innerLandscape, coarse: true, segments: [{ x: 0, y: 0, width: 465, height: 585 }, { x: 486, y: 0, width: 465, height: 585 }] })
  assert.equal(l.twoPane, true)
  assert.equal(l.pageEnd, 465)
  assert.equal(l.paneStart, 486)
  assert.equal(l.stacked, false)
  // Older test shape: segments without y or height.
  const old = screenLayout({ width: 960, coarse: true, segments: [{ x: 0, width: 470 }, { x: 490, width: 470 }] })
  assert.equal(old.pageEnd, 470)
  assert.equal(old.paneStart, 490)
})

test('a fold across the screen (laptop pose) puts details below it', () => {
  const l = screenLayout({ ...DUO.innerPortrait, coarse: true, segments: [{ x: 0, y: 0, width: 669, height: 423 }, { x: 0, y: 444, width: 669, height: 423 }] })
  assert.equal(l.stacked, true)
  assert.equal(l.twoPane, false)
  assert.equal(l.pageBottom, 423)
  assert.equal(l.paneTop, 444)
  assert.equal(l.height, 867)
  assert.equal(l.rail, false)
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
