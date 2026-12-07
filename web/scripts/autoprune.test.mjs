// Tests for src/autoprune.ts. Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { freedText, hostLineText, outcomeText, pruneProblem, pruneResources, resourcesText, runSummary, scheduleText } from '../src/autoprune.ts'

const base = {
  enabled: true,
  days: ['sun'],
  time: '04:00',
  timeZone: 'UTC',
  maxMinutes: 60,
  allHosts: true,
  hosts: [],
  images: 'dangling',
  buildCache: true,
  networks: true,
  stoppedContainers: false,
  stoppedDays: 30,
  volumes: false,
}

test('resources come in the order the hub prunes them', () => {
  assert.deepEqual(pruneResources(base), ['images', 'networks', 'buildCache'])
  assert.deepEqual(pruneResources({ ...base, stoppedContainers: true, volumes: true, images: '' }), ['containers', 'networks', 'buildCache', 'volumes'])
})

test('resourcesText reads as a list', () => {
  assert.equal(resourcesText(['images', 'networks', 'buildCache'], base), 'dangling images, unused networks and build cache')
  assert.equal(resourcesText(['containers'], { stoppedDays: 14 }), 'stopped containers (14+ days)')
  assert.equal(resourcesText(['images'], { images: 'unused' }), 'all unused images')
  assert.equal(resourcesText([]), 'nothing')
})

test('pruneProblem mirrors the hub', () => {
  assert.equal(pruneProblem(base), null)
  assert.match(pruneProblem({ ...base, allHosts: false, hosts: [] }), /at least one host/)
  assert.match(pruneProblem({ ...base, images: '', buildCache: false, networks: false }), /at least one thing/)
  assert.match(pruneProblem({ ...base, stoppedContainers: true, stoppedDays: 0 }), /days from 1/)
  assert.match(pruneProblem({ ...base, stoppedContainers: true, stoppedDays: 2.5 }), /days from 1/)
  assert.equal(pruneProblem({ ...base, stoppedContainers: false, stoppedDays: 0 }), null) // not used
  assert.match(pruneProblem({ ...base, days: [] }), /at least one day/)
})

test('freedText', () => {
  assert.equal(freedText(0), '0 B')
  assert.equal(freedText(512), '512 B')
  assert.equal(freedText(1536 * 1024 * 1024), '1.5 GB')
})

test('runSummary and outcomeText', () => {
  const run = {
    id: 'r',
    trigger: 'window',
    startedAt: '',
    deadline: '',
    finishedAt: '',
    running: false,
    resources: ['images'],
    freed: 2 * 1024 ** 3,
    hosts: [
      { hostId: 'a', host: 'alpha', result: 'ok', freed: 2 * 1024 ** 3, deleted: 7, at: '' },
      { hostId: 'b', host: 'beta', result: 'skipped', reason: 'host offline', freed: 0, deleted: 0, at: '' },
      { hostId: 'c', host: 'gamma', result: 'failed', reason: 'images: docker said no', freed: 0, deleted: 0, at: '' },
    ],
  }
  assert.equal(runSummary(run), 'freed 2.0 GB on 2 hosts, 1 failed, 1 skipped')
  assert.equal(runSummary({ ...run, running: true }), 'running now')
  assert.equal(runSummary({ ...run, hosts: [run.hosts[1]], freed: 0 }), 'nothing pruned, 1 skipped')
  assert.equal(outcomeText(run.hosts[0]), 'freed 2.0 GB (7 removed)')
  assert.equal(outcomeText(run.hosts[1]), 'skipped: host offline')
  assert.equal(outcomeText(run.hosts[2]), 'freed 0 B, but some failed: images: docker said no')
})

test('hostLineText and scheduleText', () => {
  const h = { enabled: true, included: true, resources: ['images', 'buildCache'], images: 'unused', stoppedDays: 30, nextText: 'Sun 13 Dec 04:00 UTC', last: null }
  assert.equal(hostLineText(h), 'Automatic prune (all unused images and build cache): next Sun 13 Dec 04:00 UTC')
  assert.equal(hostLineText({ ...h, enabled: false }), 'Automatic prune (all unused images and build cache): off')
  assert.equal(hostLineText({ ...h, included: false }), null)
  assert.equal(scheduleText({ settings: base, zone: 'UTC', next: null }), 'Sun at 04:00 (UTC)')
})
