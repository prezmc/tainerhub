// Tests for src/cpu.ts (container CPU on the host's scale). Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { coreCpu, coresText, cpuDetail, cpuText, cpuTone, hostShare, shareText } from '../src/cpu.ts'
import { asHostShare } from '../src/trends.ts'

test('a container at 107% of one core on 12 cores is about 9% of the host', () => {
  // The case that looked wrong: "107.2%" in red next to a host at 9%.
  const c = { cpu: 107.2, mem: 605 << 20, state: 'running' }
  assert.equal(cpuText(c, 12), '8.9%')
  assert.equal(cpuDetail(c, 12), '8.9% of 12 cores · 1.07 cores busy')
  assert.equal(cpuTone(hostShare(c.cpu, 12)), undefined) // not red: the host is hardly busy
})

test('share of the host', () => {
  assert.equal(hostShare(undefined, 4), undefined)
  assert.equal(hostShare(400, 4), 100)
  assert.equal(hostShare(50, 1), 50)
  assert.equal(hostShare(50, 0), 50) // cores unknown: as if one
  assert.equal(hostShare(50, undefined), 50)
})

test('figures', () => {
  assert.equal(shareText(undefined), '–')
  assert.equal(shareText(0), '0%')
  assert.equal(shareText(0.04), '<0.1%')
  assert.equal(shareText(0.42), '0.4%')
  assert.equal(shareText(42.4), '42%')
  assert.equal(coresText(undefined), '–')
  assert.equal(coresText(0), '0 cores')
  assert.equal(coresText(0.5), '<0.01 cores')
  assert.equal(coresText(25), '0.25 cores')
  assert.equal(coresText(100), '1.00 core')
  assert.equal(coresText(1200), '12.0 cores')
})

test('an idle running container shows 0%, not a dash', () => {
  // The API leaves out a CPU that rounds to 0.0; its memory came with the same stats.
  const idle = { mem: 15 << 20, state: 'running' }
  assert.equal(coreCpu(idle), 0)
  assert.equal(cpuText(idle, 12), '0%')
  // Not measured yet (no stats at all), or not running: a dash.
  assert.equal(cpuText({ state: 'running' }, 12), '–')
  assert.equal(cpuText({ state: 'exited', mem: 1 }, 12), '–')
  assert.equal(cpuDetail({ state: 'running' }, 12), 'CPU not measured yet')
})

test('busy tones follow the host scale', () => {
  assert.equal(cpuTone(undefined), undefined)
  assert.equal(cpuTone(49), undefined)
  assert.equal(cpuTone(50), 'warm')
  assert.equal(cpuTone(80), 'hot')
  // A container keeping all 4 cores busy is hot; one core of 12 isn't.
  assert.equal(cpuTone(hostShare(400, 4)), 'hot')
  assert.equal(cpuTone(hostShare(100, 12)), undefined)
})

test('a container history on the host scale', () => {
  const s = { range: '2d', step: 300, points: [{ t: 0, cpu: 120, cpuMax: 240, mem: 5 }, { t: 300, mem: 6 }] }
  const out = asHostShare(s, 12)
  assert.deepEqual(out.points, [
    { t: 0, cpu: 10, cpuMax: 20, mem: 5 },
    { t: 300, cpu: undefined, cpuMax: undefined, mem: 6 },
  ])
  assert.equal(s.points[0].cpu, 120) // the input is left alone
})
