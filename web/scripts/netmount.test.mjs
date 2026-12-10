// Tests for src/netmount.ts (adding the host network mount). Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { NET_MOUNT, netMountAdded, netState, offerNetMount } from '../src/netmount.ts'

const load = (extra) => ({ cpu: 5, memAvailable: 1, load1: 0, samples: 2, since: '2026-12-09T10:00:00Z', at: '2026-12-09T10:05:00Z', ...extra })

test('the network row', () => {
  assert.equal(netState(undefined), 'hidden')
  assert.equal(netState(load({})), 'hidden') // an agent from before network figures
  assert.equal(netState(load({ noNet: true })), 'needs-mount')
  assert.equal(netState(load({ netRx: 0, netTx: 120 })), 'figures')
})

test('the button is for admins, on online hosts that lack the mount', () => {
  assert.equal(offerNetMount(true, true, load({ noNet: true })), true)
  assert.equal(offerNetMount(false, true, load({ noNet: true })), false)
  assert.equal(offerNetMount(true, false, load({ noNet: true })), false)
  assert.equal(offerNetMount(true, true, load({ netRx: 1, netTx: 1 })), false)
  assert.equal(offerNetMount(true, true, load({})), false) // too old: update the agent first
  assert.equal(offerNetMount(true, true, undefined), false)
})

test('done once a sample after the click no longer says it is missing', () => {
  const clicked = Date.parse('2026-12-09T10:05:30Z')
  assert.equal(netMountAdded(undefined, clicked), false) // restarting: no load yet
  assert.equal(netMountAdded(load({ noNet: true, at: '2026-12-09T10:06:00Z' }), clicked), false)
  assert.equal(netMountAdded(load({ at: '2026-12-09T10:05:00Z' }), clicked), false) // an old sample
  // The first sample after the restart has no rates yet, but no longer lacks the mount.
  assert.equal(netMountAdded(load({ at: '2026-12-09T10:06:00Z' }), clicked), true)
})

test('the line matches the compose files', () => {
  assert.equal(NET_MOUNT, '/proc/1/net/dev:/host/proc/net/dev:ro')
})
