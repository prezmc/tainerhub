// Tests for src/newversion.ts. Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { bundleOf, isBusy, loadedBundle, plan } from '../src/newversion.ts'

const index = (js) => `<!doctype html><html><head>
    <link rel="manifest" href="/manifest.webmanifest">
    <script type="module" crossorigin src="${js}"></script>
    <link rel="modulepreload" crossorigin href="/assets/vendor-AAAA.js">
    <link rel="stylesheet" crossorigin href="/assets/index-BBBB.css">
  </head><body><div id="root"></div></body></html>`

test('finds the entry script', () => {
  assert.equal(bundleOf(index('/assets/index-D8YF7Qnq.js')), '/assets/index-D8YF7Qnq.js')
  assert.equal(bundleOf(`<script type='module' src='/src/main.tsx'></script>`), '/src/main.tsx') // vite dev server
  assert.equal(bundleOf('<script src="/legacy.js"></script><script type="module" src="/assets/a.js"></script>'), '/assets/a.js')
  // Not an index page (a proxy's error page, a sign-in page): no bundle, nothing happens.
  assert.equal(bundleOf('<html><body>502 Bad Gateway</body></html>'), undefined)
  assert.equal(bundleOf(''), undefined)
})

test('the loaded script, as the page wrote it', () => {
  const doc = { querySelector: (q) => (q === 'script[type="module"][src]' ? { getAttribute: () => '/assets/index-OLD.js' } : null) }
  assert.equal(loadedBundle(doc), '/assets/index-OLD.js')
  assert.equal(loadedBundle({ querySelector: () => null }), undefined)
})

test('what to do', () => {
  const base = { loaded: '/assets/index-OLD.js', latest: '/assets/index-NEW.js', returning: true, busy: false }
  assert.equal(plan(base), 'reload') // the phone app coming back: just reload
  assert.equal(plan({ ...base, returning: false }), 'banner') // someone is looking at it: don't yank the page
  assert.equal(plan({ ...base, busy: true }), 'banner') // unsaved work: offer, never force
  assert.equal(plan({ ...base, latest: base.loaded }), 'none')
  assert.equal(plan({ ...base, latest: undefined }), 'none') // couldn't tell
  assert.equal(plan({ ...base, loaded: undefined }), 'none')
  // Already reloaded for this version and still on the old one (a cache in
  // the way): a banner, not a reload loop.
  assert.equal(plan({ ...base, reloadedFor: base.latest }), 'banner')
  // A newer version than the one it reloaded for: reload again.
  assert.equal(plan({ ...base, reloadedFor: '/assets/index-MID.js' }), 'reload')
})

test('busy', () => {
  const idle = { path: '/containers', unsaved: 0, typing: false, dialogText: false }
  assert.equal(isBusy(idle), false)
  assert.equal(isBusy({ ...idle, unsaved: 1 }), true) // stack editor edits
  assert.equal(isBusy({ ...idle, path: '/containers/new' }), true)
  assert.equal(isBusy({ ...idle, path: '/stacks/new/' }), true)
  assert.equal(isBusy({ ...idle, path: '/stacks' }), false)
  assert.equal(isBusy({ ...idle, typing: true }), true)
  assert.equal(isBusy({ ...idle, dialogText: true }), true)
})
