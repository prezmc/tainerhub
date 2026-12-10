// Tests for src/trends.ts (history charts). Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { capOf, freshness, hasData, linePath, nearest, niceMax, peakOf, rate, valueOf, yTop } from '../src/trends.ts'

const pts = [
  { t: 0, cpu: 10, cpuMax: 20, mem: 100, memTotal: 1000, disk: 5, diskTotal: 50 },
  { t: 300, cpu: 30, cpuMax: 60, mem: 200, memTotal: 1000 },
  { t: 600 },
  { t: 2400, cpu: 50, mem: 300 }, // after a gap
]

test('round tops for the y axis', () => {
  assert.equal(niceMax(0), 1)
  assert.equal(niceMax(7), 10)
  assert.equal(niceMax(120), 200)
  assert.equal(niceMax(2300), 2500)
  assert.equal(niceMax(41_000_000), 50_000_000)
})

test('y top: percent stays at 100, sizes scale, a far-off limit is left out', () => {
  assert.equal(yTop(pts, 'cpu', { percent: true }), 100)
  assert.equal(yTop(pts, 'cpu'), 100) // the peak of 60 * 1.05
  assert.equal(yTop(pts, 'mem'), 500) // limit 1000 is more than twice the data
  assert.equal(yTop([{ t: 0, mem: 600, memTotal: 1000 }], 'mem'), 1000) // near the limit: it shows
  assert.equal(capOf(pts, 'disk'), 50)
  assert.equal(capOf(pts, 'cpu'), undefined)
})

test('lines break across gaps and skip unknown points', () => {
  const d = linePath(pts, 'cpu', { w: 2400, h: 100, t0: 0, t1: 2400, top: 100, step: 300 })
  assert.equal(d, 'M0.0,90.0L300.0,70.0M2400.0,50.0')
  assert.equal(linePath([{ t: 0 }], 'cpu', { w: 10, h: 10, t0: 0, t1: 1, top: 1, step: 1 }), '')
})

test('nearest point with a value', () => {
  assert.equal(nearest(pts, 'cpu', 650).t, 300)
  assert.equal(nearest(pts, 'disk', 2000).t, 0)
  assert.equal(nearest([], 'cpu', 0), undefined)
})

test('freshness says how old the newest point is', () => {
  const now = 10_000
  assert.equal(freshness(undefined, now), 'no data yet')
  assert.equal(freshness({ range: '2d', step: 300, points: [{ t: now - 100 }], live: true }, now), 'up to date')
  assert.equal(freshness({ range: '2d', step: 300, points: [{ t: now - 900 }] }, now), 'updated 10 min ago')
  assert.equal(freshness({ range: '30d', step: 3600, points: [{ t: now - 3 * 3600 - 3600 }] }, now), 'updated 3 h ago')
  assert.equal(hasData({ range: '2d', step: 300, points: pts }, 'disk'), true)
  assert.equal(hasData({ range: '2d', step: 300, points: [{ t: 1 }] }, 'cpu'), false)
})

test('network rates read like sizes, per second', () => {
  assert.equal(rate(undefined), '–')
  assert.equal(rate(0), '0 B/s')
  assert.equal(rate(512), '512 B/s')
  assert.equal(rate(340_000), '340 KB/s')
  assert.equal(rate(1_234_567), '1.2 MB/s')
  assert.equal(rate(999_700), '1.0 MB/s') // not "1000 KB/s"
  assert.equal(rate(12_500_000_000), '13 GB/s')
})

test('network: received and sent share one axis that fits the averages, not the bursts', () => {
  const net = [
    { t: 0, netRx: 1_000_000, netRxMax: 90_000_000, netTx: 200_000, netTxMax: 5_000_000 },
    { t: 300, netRx: 3_000_000, netTx: 4_100_000 },
  ]
  assert.equal(valueOf(net[0], 'rx'), 1_000_000)
  assert.equal(valueOf(net[1], 'tx'), 4_100_000)
  assert.equal(peakOf(net[0], 'rx'), 90_000_000)
  assert.equal(yTop(net, 'rx'), 5_000_000) // 3 MB/s * 1.05, the 90 MB/s burst left out
  assert.equal(yTop(net, 'rx', { also: 'tx' }), 5_000_000) // sent's 4.1 MB/s fits too
  assert.equal(yTop([{ t: 0, netRx: 100, netTx: 900 }], 'rx', { also: 'tx' }), 1000)
  assert.equal(hasData({ range: '2d', step: 300, points: pts }, 'rx'), false) // older agents: no network
})
