import { test } from 'node:test'
import assert from 'node:assert/strict'
import { osRollCandidates, rollCandidates, rollSummary, showRoll, stateBadge } from '../src/rollout.ts'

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
  assert.equal(stateBadge(rh('a', 'updating'), true, 'os').label, 'installing')
})

test('shown while running, then until dismissed', () => {
  assert.equal(showRoll(null, null), false)
  assert.equal(showRoll(run([], { running: true }), 'r1'), true)
  assert.equal(showRoll(run([]), null), true)
  assert.equal(showRoll(run([]), 'r1'), false)
  assert.equal(showRoll(run([]), 'older'), true)
})

test('which servers are offered for OS updates, hub last', () => {
  const os = (o = {}) => ({ packages: [{}], can_install: true, manager: 'apt', systemd: true, ...o })
  const { offer, left } = osRollCandidates([
    { id: 'hub', name: 'hub', online: true, hubHost: true, os: os() },
    { id: 'a', name: 'a', online: true, os: os() },
    { id: 'b', name: 'b', online: true }, // not checked yet
    { id: 'c', name: 'c', online: true, os: os({ packages: [] }) },
    { id: 'd', name: 'd', online: true, os: os({ can_install: false, systemd: false }) },
    { id: 'e', name: 'e', online: true, os: os({ refresh_failed: true }) },
    { id: 'f', name: 'f', online: true, os: os({ upgrade_running: true }) },
    { id: 'g', name: 'g', online: false, os: os() },
  ])
  assert.deepEqual(offer.map((x) => x.name), ['a', 'b', 'hub'])
  assert.deepEqual(left.map((x) => `${x.host.name}: ${x.why}`), ['c: up to date', "d: doesn't use systemd", "e: couldn't refresh its package lists", 'f: installing now'])
})

test('a server rebooting is where the run is', () => {
  assert.equal(rollSummary(run([rh('a', 'done'), rh('b', 'rebooting'), rh('c', 'waiting')], { running: true })), 'Updating b (2 of 3)')
  assert.deepEqual(stateBadge(rh('b', 'rebooting'), true, 'os'), { label: 'rebooting', tone: 'warn' })
})
