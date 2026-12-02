// Tests for src/recreate.ts. Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { recreateDone, recreateNotes } from '../src/recreate.ts'

test('recreateNotes: a standalone container needs no notes', () => {
  assert.deepEqual(recreateNotes('web', { dependents: [] }), [])
})

test('recreateNotes: a gateway warns that its dependents restart', () => {
  const n = recreateNotes('vpn', { project: 'media', dependents: ['media-sonarr-1'], siblings: ['media-sonarr-1'] })
  assert.equal(n[0].tone, 'warn')
  assert.match(n[0].text, /media-sonarr-1 runs in vpn's network .* recreates it afterwards/)
  assert.match(n[1].text, /Only vpn is updated: media-sonarr-1 in the media compose project keeps its current image\.$/)
})

test('recreateNotes: a managed stack whose file names another tag', () => {
  const n = recreateNotes('app-web-1', { project: 'app', service: 'web', stackId: 's1', fileImage: 'app:1', rolledBack: true, siblings: ['a', 'b', 'c', 'd'] })
  assert.deepEqual(
    n.map((x) => x.tone),
    ['warn', 'warn', 'info'],
  )
  assert.match(n[0].text, /compose file has app:1 for web\. Redeploying the stack puts that image back/)
  assert.match(n[1].text, /runs a rollback/)
  assert.match(n[2].text, /a, b, c and 1 more in the app stack keep their current images\. The stack's Pull & redeploy/)
})

test('recreateNotes: an unmanaged compose service keeps its labels', () => {
  assert.match(recreateNotes('radarr', { project: 'radarr' })[0].text, /docker compose up afterwards leaves it on the new image/)
})

test('recreateDone: what the toast says', () => {
  assert.deepEqual(recreateDone('web', { status: 'current' }), [{ tone: 'good', text: 'web is already on the newest image' }])
  assert.deepEqual(recreateDone('vpn', { status: 'updated', rejoined: ['sonarr'], warnings: ['radarr couldn\'t join'] }), [
    { tone: 'good', text: 'vpn updated; sonarr rejoined its network' },
    { tone: 'bad', text: "radarr couldn't join" },
  ])
  assert.deepEqual(recreateDone('web', undefined), [{ tone: 'good', text: 'web updated' }])
})
