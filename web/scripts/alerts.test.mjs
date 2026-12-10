// Tests for src/alerts.ts (alerts, rules and channels). Run with `npm test`.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { LEVELS, RULES, RULE_GROUPS, atLeast, checkRules, levelInfo, incidentMeta, kindInfo, lasted, ruleLabel, ruleText, sortIncidents } from '../src/alerts.ts'

const rules = Object.fromEntries(RULES.map((r) => [r.name, { on: true, value: r.min }]))

test('every rule the hub has is described, with sensible numbers', () => {
  const names = RULES.map((r) => r.name).sort()
  assert.deepEqual(names, ['containerActivity', 'cpuHigh', 'deployFailed', 'diskForecast', 'diskLow', 'hostActivity', 'manualUpdateFailed', 'memLimit', 'memLow', 'moveActivity', 'moveFailed', 'offline', 'restartLoop', 'securityChange', 'settingsActivity', 'signInFailures', 'stackActivity', 'stopped', 'storageGrowth', 'unhealthy', 'updateApplied', 'updateFailed', 'userActivity'])
  for (const r of RULES) assert.ok(RULE_GROUPS.includes(r.group), r.name)
  for (const r of RULES) assert.equal(r.text.includes('{n}'), r.min !== undefined, r.name)
  assert.equal(ruleText(RULES[0], { on: true, value: 5 }), "TainerHub hasn't heard from a host's agent for 5 minutes.")
  assert.equal(ruleLabel('diskLow'), 'Disk almost full')
  assert.equal(ruleLabel('something-new'), 'something-new')
})

test('checking rules before saving', () => {
  assert.equal(checkRules(rules), '')
  assert.match(checkRules({ ...rules, diskLow: { on: true, value: 80 } }), /Disk almost full: enter a number from 1 to 50/)
  assert.match(checkRules({ ...rules, offline: { on: true } }), /Host offline/)
  assert.equal(checkRules({ ...rules, diskLow: { on: false, value: 80 } }), '') // off: not checked
})

test('channel presets', () => {
  assert.equal(kindInfo('gotify').token.required, true)
  assert.equal(kindInfo('discord').token, undefined)
  assert.equal(kindInfo('nope').kind, 'json')
})

test('how long, and the line under an incident', () => {
  const now = Date.parse('2026-11-28T12:00:00Z')
  assert.equal(lasted('2026-11-28T11:59:15Z', null, now), '45 s')
  assert.equal(lasted('2026-11-28T11:00:00Z', '2026-11-28T11:12:00Z', now), '12 min')
  assert.equal(lasted('2026-11-25T12:00:00Z', null, now), '3 days')
  const open = { id: 1, rule: 'unhealthy', severity: 'problem', host: 'nas', target: 'plex', title: 'x', openedAt: '2026-11-28T11:48:00Z', updatedAt: '', resolvedAt: null, reopened: 2 }
  assert.equal(incidentMeta(open, now), 'for 12 min · came back 2×')
  assert.equal(incidentMeta({ ...open, resolvedAt: '2026-11-28T11:58:00Z', reopened: 0 }, now), 'lasted 10 min · cleared')
  assert.equal(incidentMeta({ ...open, rule: 'updateFailed', resolvedAt: '2026-11-28T11:58:00Z', resolvedBy: 'ann' }, now), 'lasted 10 min · dismissed by ann')
  assert.equal(incidentMeta({ ...open, resolvedAt: '2026-11-28T11:58:00Z', resolvedBy: 'host removed' }, now), 'lasted 10 min · closed: host removed')
  assert.equal(incidentMeta({ ...open, severity: 'info' }, now), '')
})

test('open incidents first, then newest', () => {
  const s = sortIncidents([
    { id: 1, openedAt: '2026-11-28T10:00:00Z', resolvedAt: '2026-11-28T10:05:00Z' },
    { id: 2, openedAt: '2026-11-28T09:00:00Z', resolvedAt: null },
    { id: 3, openedAt: '2026-11-28T11:00:00Z', resolvedAt: '2026-11-28T11:05:00Z' },
  ])
  assert.deepEqual(s.map((i) => i.id), [2, 3, 1])
})

test('levels order and filter', () => {
  assert.deepEqual(LEVELS.map((l) => l.level), ['info', 'warning', 'error', 'critical'])
  assert.ok(atLeast('critical', 'error'))
  assert.ok(!atLeast('info', 'warning'))
  assert.ok(atLeast(undefined, 'warning')) // incidents from before levels count as warnings
  assert.ok(!atLeast(undefined, 'error'))
  assert.equal(levelInfo('bogus').level, 'warning')
})

// ---- one alert's page ----
import { chartsFor, deliveryVerdict, growthRate, latestDeliveries, rangeFor, timeToFill } from '../src/alerts.ts'

test('each alert charts what explains it', () => {
  assert.deepEqual(chartsFor({ rule: 'storageGrowth', hostId: 'h', target: 'kivo' }), { of: 'container', metrics: ['disk'] })
  assert.deepEqual(chartsFor({ rule: 'diskLow', hostId: 'h' }), { of: 'host', metrics: ['disk'] })
  assert.deepEqual(chartsFor({ rule: 'cpuHigh', hostId: 'h' }), { of: 'host', metrics: ['cpu', 'mem'] })
  assert.equal(chartsFor({ rule: 'storageGrowth', hostId: 'h' }), null) // no container named
  assert.equal(chartsFor({ rule: 'securityChange' }), null)
  assert.equal(chartsFor({ rule: 'deployFailed', hostId: 'h', target: 'media' }), null)
})

test('the chart period starts a while before the alert', () => {
  const now = Date.parse('2026-12-10T21:00:00Z')
  assert.equal(rangeFor('2026-12-10T04:00:00Z', now), '2d')
  assert.equal(rangeFor('2026-12-05T04:00:00Z', now), '30d')
  assert.equal(rangeFor('2026-10-01T04:00:00Z', now), '1y')
})

test('storage growth: from the low point to now, per hour', () => {
  const now = 100 * 3600
  const pts = [{ t: now - 30 * 3600, disk: 1 }, { t: now - 20 * 3600, disk: 16e3 }, { t: now - 18 * 3600, disk: 9e3 }, { t: now - 2 * 3600 }, { t: now - 3600, disk: 8e9 }]
  const g = growthRate(pts, 24, now)
  assert.equal(g.from, 9e3) // the lowest within the day, not the older 1
  assert.equal(g.to, 8e9)
  assert.equal(g.hours, 17)
  assert.ok(Math.abs(g.perHour - (8e9 - 9e3) / 17) < 1)
  assert.equal(growthRate([{ t: now, disk: 5 }], 24, now), undefined)
  assert.equal(growthRate([{ t: now - 600, disk: 5 }, { t: now, disk: 9 }], 24, now), undefined) // under an hour
  assert.equal(timeToFill(100e9, 1e9), 'about 4 days')
  assert.equal(timeToFill(10e9, 1e9), 'about 10 hours')
  assert.equal(timeToFill(1e8, 1e9), 'under an hour')
  assert.equal(timeToFill(1e9, -5), undefined)
})

test('did it reach my phone? from the deliveries on record', () => {
  const d = (channel, outcome, event = 'problem', at = '2026-12-10T04:20:00Z', reason) => ({ channel, kind: 'ntfy', outcome, event, at, reason })
  assert.deepEqual(deliveryVerdict({ deliveries: [d('phone', 'sent')], recorded: true }), { tone: 'good', text: 'Sent to phone.' })
  assert.equal(deliveryVerdict({ deliveries: [d('phone', 'sent'), d('hook', 'failed')], recorded: true }).tone, 'warn')
  assert.deepEqual(deliveryVerdict({ deliveries: [d('phone', 'failed')], recorded: true }), { tone: 'bad', text: 'Sending failed on phone.' })
  assert.equal(deliveryVerdict({ deliveries: [d('phone', 'skipped', 'problem', undefined, 'the channel only gets error and above, and this is warning')], recorded: true }).text, 'Not sent to phone: the channel only gets error and above, and this is warning.')
  // Nothing on record (raised before deliveries were kept): say what the channels would do now.
  assert.equal(deliveryVerdict({ deliveries: [], recorded: false, channels: [] }).text, 'Not sent: no channels are set up.')
  assert.match(deliveryVerdict({ deliveries: [], recorded: false, channels: [{ name: 'phone', reaches: false }] }).text, /No channel takes alerts at this level/)
  assert.equal(deliveryVerdict({ deliveries: [], recorded: false, channels: [{ name: 'phone', reaches: true }] }).tone, 'idle')
  // A recovery alone doesn't count as the alert being sent.
  assert.equal(deliveryVerdict({ deliveries: [d('phone', 'sent', 'recovery')], recorded: true }).tone, 'idle')
  // The newest outcome per channel and event.
  const rows = latestDeliveries([d('phone', 'failed', 'problem', '2026-12-10T01:00:00Z'), d('phone', 'sent', 'problem', '2026-12-10T02:00:00Z'), d('phone', 'sent', 'recovery', '2026-12-10T03:00:00Z')])
  assert.deepEqual(rows.map((r) => `${r.event}:${r.outcome}`), ['recovery:sent', 'problem:sent'])
})
