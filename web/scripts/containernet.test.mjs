// Tests for src/containernet.ts. Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { hasNet, netNote, netText, noNetText } from '../src/containernet.ts'

test('figures only for a running container with both directions', () => {
  assert.equal(hasNet({ state: 'running', net_rx: 0, net_tx: 0 }), true) // idle is a figure
  assert.equal(hasNet({ state: 'running', net_rx: 5 }), false)
  assert.equal(hasNet({ state: 'running' }), false) // older agent, no mount, first sample
  assert.equal(hasNet({ state: 'exited', net_rx: 5, net_tx: 5 }), false) // stale numbers
  assert.equal(hasNet({ state: 'running', net_rx: NaN, net_tx: 1 }), false)
})

test('text', () => {
  assert.equal(netText({ state: 'running', net_rx: 1_250_000, net_tx: 40_000 }), '↓ 1.3 MB/s · ↑ 40 KB/s')
  assert.equal(netText({ state: 'running', net_rx: 0, net_tx: 0 }), '↓ 0 B/s · ↑ 0 B/s')
  assert.equal(netText({ state: 'running' }), '–')
})

test('notes say when figures are not the container’s own', () => {
  assert.equal(netNote({ state: 'running', net_rx: 1, net_tx: 1 }), undefined)
  assert.match(netNote({ hostNetwork: true }), /host's network/)
  assert.match(netNote({ networkOf: 'abc' }, 'gluetun'), /gluetun's network: these are that network's totals/)
  assert.match(netNote({ networkOf: 'abc' }), /another container's network/)
  assert.equal(netNote({}, undefined, ['radarr']), "radarr runs in this container's network: these totals include its traffic.")
  assert.equal(netNote({}, undefined, ['radarr', 'sonarr']), "radarr, sonarr run in this container's network: these totals include their traffic.")
  // The host's network wins: such a container has no figures at all.
  assert.match(netNote({ hostNetwork: true, networkOf: 'x' }, 'x', ['y']), /host's network/)
})

test('why there are no figures', () => {
  assert.match(noNetText(true), /network mount/)
  assert.match(noNetText(false), /No figures yet/)
  assert.match(noNetText(undefined), /No figures yet/)
})
