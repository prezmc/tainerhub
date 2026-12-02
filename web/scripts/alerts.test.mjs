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
