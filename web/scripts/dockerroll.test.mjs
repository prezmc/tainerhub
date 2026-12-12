import { test } from 'node:test'
import assert from 'node:assert/strict'
import { rollCandidates, rollSummary, showRoll, stateBadge } from '../src/dockerroll.ts'

const h = (name, o = {}) => ({ id: name, name, online: true, docker: '29.10.1', dockerStatus: 'released', ...o })

test('which servers are offered, hub last', () => {
  const { offer, left } = rollCandidates([
    h('hub', { hubHost: true }),
    h('a', { dockerStatus: 'available' }),
    h('b', { dockerStatus: 'current' }),
    h('c', { dockerStatus: 'no-repo' }),
    h('d', { online: false }),
    h('e', { docker: '' }),
    h('f', { dockerStatus: 'not-in-repo' }),
    h('g', { dockerStatus: undefined }),
  ])
  assert.deepEqual(offer.map((x) => x.name), ['a', 'f', 'g', 'hub'])
  assert.deepEqual(left.map((x) => x.host.name), ['b', 'c'])
  assert.match(left[1].why, /repository is off/)
})

const run = (hosts, o = {}) => ({ id: 'r1', startedBy: 'ann', startedAt: '', running: false, stopping: false, hosts, ...o })
const rh = (name, state) => ({ hostId: name, name, state })

test('summary while running and after', () => {
  const hosts = [rh('a', 'done'), rh('b', 'updating'), rh('c', 'waiting')]
  assert.equal(rollSummary(run(hosts, { running: true })), 'Updating b (2 of 3)')
  assert.equal(rollSummary(run(hosts, { running: true, stopping: true })), 'Stopping after b (2 of 3)')
  assert.equal(
    rollSummary(run([rh('a', 'done'), rh('b', 'done'), rh('c', 'current'), rh('d', 'skipped'), rh('e', 'failed'), rh('f', 'not started')])),
    '2 updated, 1 already up to date, 1 skipped, 1 failed, 1 not started',
  )
})

test('badges', () => {
  assert.deepEqual(stateBadge(rh('a', 'failed'), false), { label: 'failed', tone: 'bad' })
  assert.equal(stateBadge(rh('a', 'waiting'), true).label, 'next')
  assert.equal(stateBadge(rh('a', 'waiting'), false).label, 'not started')
  // The hub restarted with its own server: not "updating" any more.
  assert.equal(stateBadge(rh('a', 'updating'), false).label, 'restarting')
})

test('shown while running, then until dismissed', () => {
  assert.equal(showRoll(null, null), false)
  assert.equal(showRoll(run([], { running: true }), 'r1'), true)
  assert.equal(showRoll(run([]), null), true)
  assert.equal(showRoll(run([]), 'r1'), false)
  assert.equal(showRoll(run([]), 'older'), true)
})
