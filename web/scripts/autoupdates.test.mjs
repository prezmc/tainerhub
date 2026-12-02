// Tests for src/autoupdates.ts. Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { autoUpdatesAlone, containerAutoProblem, updatesViaStack, daysText, durationText, findTarget, resultLabel, resultText, resultTone, windowText } from '../src/autoupdates.ts'

test('daysText names common sets', () => {
  assert.equal(daysText(['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun']), 'every day')
  assert.equal(daysText(['fri', 'mon', 'tue', 'wed', 'thu']), 'weekdays')
  assert.equal(daysText(['sun', 'sat']), 'weekends')
  assert.equal(daysText(['fri', 'mon', 'wed']), 'Mon, Wed, Fri')
})

test('windowText reads as one line', () => {
  const w = { settings: { enabled: true, days: ['sat', 'sun'], time: '04:30', timeZone: 'Europe/Berlin', maxMinutes: 90 }, zone: 'Europe/Berlin', next: null }
  assert.equal(windowText(w), 'weekends at 04:30 (Europe/Berlin), up to 90 min')
  assert.equal(durationText(120), '2 h')
})

test('resultText explains skips', () => {
  assert.equal(resultText('ok'), 'updated')
  assert.equal(resultText('skipped', 'host offline'), 'skipped: host offline')
  assert.equal(resultText(''), 'not run yet')
})

test('findTarget matches stacks by ID and containers by host and name', () => {
  const targets = [
    { id: '1', kind: 'stack', stackId: 's1', hostId: 'h1' },
    { id: '2', kind: 'container', containerName: 'web', hostId: 'h1' },
  ]
  assert.equal(findTarget(targets, { stackId: 's1' })?.id, '1')
  assert.equal(findTarget(targets, { hostId: 'h1', name: 'web' })?.id, '2')
  assert.equal(findTarget(targets, { hostId: 'h2', name: 'web' }), undefined)
})

test('containerAutoProblem mirrors the hub', () => {
  assert.equal(containerAutoProblem({ name: 'web', image: 'nginx:1' }), null)
  assert.match(containerAutoProblem({ name: 'app-1', project: 'app', image: 'x' }), /stack/)
  assert.match(containerAutoProblem({ name: 'tainerhub-agent', image: 'x' }), /TainerHub/)
  assert.match(containerAutoProblem({ name: 'r', image: 'redis@sha256:ab' }), /pinned/)
})

test('a rolled-back update reads differently from a failure', () => {
  assert.equal(resultLabel('rolled_back'), 'rolled back')
  assert.equal(resultLabel('ok'), 'updated')
  assert.equal(resultTone('rolled_back'), 'warn')
  assert.equal(resultTone('failed'), 'bad')
  assert.equal(resultText('rolled_back', 'web is unhealthy'), 'rolled back: web is unhealthy')
})

test('autoUpdatesAlone: any container but a managed stack\'s; updatesViaStack where a stack exists', () => {
  const stacks = [
    { name: 'Radarr', hostId: 'h1', managed: true },
    { name: 'sonarr', hostId: 'h1', managed: false },
  ]
  assert.equal(autoUpdatesAlone({ hostId: 'h1' }, stacks), true) // docker run
  assert.equal(autoUpdatesAlone({ hostId: 'h1', project: 'sonarr' }, stacks), true)
  assert.equal(autoUpdatesAlone({ hostId: 'h1', project: 'radarr' }, stacks), false) // managed stack
  assert.equal(autoUpdatesAlone({ hostId: 'h2', project: 'radarr' }, stacks), true) // same name, other host
  assert.equal(autoUpdatesAlone({ hostId: 'h1', project: 'media' }, stacks), true) // several, started by hand
  assert.equal(autoUpdatesAlone({ hostId: 'h1', project: 'sonarr' }, undefined), false) // stacks not loaded yet
  assert.equal(updatesViaStack({ hostId: 'h1' }, stacks), false)
  assert.equal(updatesViaStack({ hostId: 'h1', project: 'sonarr', solo: true }, stacks), false) // the project is just it
  assert.equal(updatesViaStack({ hostId: 'h1', project: 'radarr', solo: true }, stacks), true)
  assert.equal(updatesViaStack({ hostId: 'h1', project: 'media', solo: false }, stacks), true)
  assert.equal(containerAutoProblem({ name: 'sonarr', project: 'sonarr', image: 'sonarr:4' }, true), null)
  assert.match(containerAutoProblem({ name: 'web', project: 'radarr', image: 'radarr:5' }, false), /radarr stack, which TainerHub manages/)
})
