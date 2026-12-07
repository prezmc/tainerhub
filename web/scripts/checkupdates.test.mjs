// Tests for src/checkupdates.ts ("Check for updates" messages). Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { behind, lastChecked, stacksBehind, summarizeImages, summarizeStack, summarizeStacks } from '../src/checkupdates.ts'

const containers = [
  { id: 'g1', hostId: 'h1', image: 'qmcgaw/gluetun:latest', project: 'vpn' },
  { id: 'r1', hostId: 'h1', image: 'linuxserver/radarr:latest', project: 'media' },
  { id: 's1', hostId: 'h1', image: 'linuxserver/sonarr:latest', project: 'media' },
  { id: 'n1', hostId: 'h2', image: 'nginx:1.27' }, // not in a stack
  { id: 'w1', hostId: 'h2', image: 'whoami:latest', project: 'web' },
]

test('a container is behind by its own answer when the agent gives one, else by its tag', () => {
  assert.equal(behind(containers[0], undefined), false)
  assert.equal(behind(containers[0], { images: { 'qmcgaw/gluetun:latest': true } }), true)
  // the tag is current but this container runs an older image
  assert.equal(behind(containers[0], { images: { 'qmcgaw/gluetun:latest': false }, containers: { g1: true } }), true)
  // the tag moved on but this container was already recreated
  assert.equal(behind(containers[0], { images: { 'qmcgaw/gluetun:latest': true }, containers: { g1: false } }), false)
})

test('Containers page counts newer images on every host', () => {
  assert.equal(summarizeImages(new Map()), 'Everything is up to date')
  const results = new Map([
    ['h1', { images: { a: true, b: false } }],
    ['h2', { images: { c: true } }],
  ])
  assert.equal(summarizeImages(results), '2 newer images available')
  assert.equal(summarizeImages(new Map([['h1', { images: { a: true } }]])), '1 newer image available')
})

test('Stacks page names the stacks with a container behind', () => {
  const stacks = [
    { hostId: 'h1', name: 'vpn' },
    { hostId: 'h1', name: 'media' },
    { hostId: 'h2', name: 'web' },
  ]
  const results = new Map([
    ['h1', { images: { 'linuxserver/radarr:latest': true }, containers: { g1: false, r1: true, s1: false } }],
    ['h2', { images: { 'nginx:1.27': true, 'whoami:latest': false } }],
  ])
  // nginx is newer but not in a stack, so it doesn't count here
  assert.deepEqual(stacksBehind(stacks, containers, results), ['media'])
  assert.equal(summarizeStacks(stacks, containers, results), '1 stack with newer images: media')
  // a host that wasn't checked says nothing about its stacks
  assert.deepEqual(stacksBehind(stacks, containers, new Map([['h2', { images: { 'whoami:latest': true } }]])), ['web'])
  assert.equal(summarizeStacks(stacks, containers, new Map()), 'Every stack is up to date')
  const many = [1, 2, 3, 4, 5].map((i) => ({ hostId: 'h9', name: `app${i}` }))
  const cs = many.map((s, i) => ({ id: `c${i}`, hostId: 'h9', image: 'x:1', project: s.name }))
  assert.equal(summarizeStacks(many, cs, new Map([['h9', { images: { 'x:1': true } }]])), '5 stacks with newer images: app1, app2, app3 and 2 more')
})

test("a stack's page counts its own containers", () => {
  const results = new Map([['h1', { images: { 'linuxserver/radarr:latest': true, 'linuxserver/sonarr:latest': true } }]])
  assert.equal(summarizeStack({ hostId: 'h1', name: 'media' }, containers, results), '2 containers in media have a newer image')
  assert.equal(summarizeStack({ hostId: 'h1', name: 'vpn' }, containers, results), 'vpn is up to date')
  assert.equal(summarizeStack({ hostId: 'h1', name: 'media' }, containers, new Map([['h1', { containers: { r1: true } }]])), '1 container in media has a newer image')
})

test('last checked is the oldest host check, and unset until every host has checked', () => {
  assert.equal(lastChecked([]), undefined)
  assert.equal(lastChecked([{ imagesCheckedAt: '2026-01-02T00:00:00Z' }, {}]), undefined)
  assert.equal(lastChecked([{ imagesCheckedAt: '2026-01-02T00:00:00Z' }, { imagesCheckedAt: '2026-01-01T00:00:00Z' }]), '2026-01-01T00:00:00Z')
})
