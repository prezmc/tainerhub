// Tests for src/startorder.ts. Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { dependencies, startSteps } from '../src/startorder.ts'

const compose = `services:
  vpn:
    image: gluetun
  radarr:
    image: radarr
    network_mode: "service:vpn"
    depends_on:
      vpn:
        condition: service_healthy
  sonarr:
    image: sonarr
    depends_on: [vpn]
  app:
    image: app
    depends_on:
      radarr: {condition: service_started}
      migrate: {condition: service_completed_successfully}
  migrate:
    image: app
  db: {image: postgres}
`

test('dependencies come from depends_on in both forms and from network_mode', () => {
  const d = dependencies(compose)
  assert.deepEqual(d.radarr, [{ service: 'vpn', condition: 'healthy' }])
  assert.deepEqual(d.sonarr, [{ service: 'vpn', condition: 'started' }])
  assert.deepEqual(d.app, [
    { service: 'radarr', condition: 'started' },
    { service: 'migrate', condition: 'completed' },
  ])
  assert.deepEqual(dependencies(`services:\n  a:\n    network_mode: "service:b"\n  b: {}\n`).a, [{ service: 'b', condition: 'started' }])
  assert.equal(dependencies('services: ['), null)
})

test('services start in steps', () => {
  const steps = startSteps(compose).map((s) => s.map((x) => x.service))
  assert.deepEqual(steps, [['db', 'migrate', 'vpn'], ['radarr', 'sonarr'], ['app']])
  assert.deepEqual(startSteps('services:\n  a: {}\n  b: {}\n'), []) // nothing to order
})
