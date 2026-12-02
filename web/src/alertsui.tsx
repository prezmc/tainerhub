// Settings → Alerts: where alerts are sent (webhook channels with presets)
// and which problems to watch for. Admins with every host only: a channel
// gets the whole fleet's alerts.
import { useEffect, useState } from 'react'
import { Link } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Bell, Pencil, Plus, Send, Trash2 } from 'lucide-react'
import { api, errorText, needsReauth, timeAgo } from './api'
import { KINDS, LEVELS, RULES, RULE_GROUPS, checkRules, kindInfo, levelInfo, type Channel, type ChannelKind, type Level, type RuleInfo, type Rules } from './alerts'
import { Switch } from './autoupdatesui'
import { Badge, Button, Card, ErrorNote, IconButton, Input, Modal, cx, useConfirm, useToast } from './ui'

type Settings = { rules: Rules; channels: Channel[]; kinds: string[] }
type TestResult = { ok: boolean; error?: string }

export function AlertsCard() {
  const qc = useQueryClient()
  const toast = useToast()
  const confirm = useConfirm()
  const q = useQuery({ queryKey: ['alert-settings'], queryFn: () => api<Settings>('/api/notifications') })
  const [editing, setEditing] = useState<Channel | 'new' | null>(null)
  const [tests, setTests] = useState<Partial<Record<string, TestResult>>>({})
  const loaded = !!q.data
  useEffect(() => {
    if (loaded && window.location.hash === '#alerts') document.getElementById('alerts')?.scrollIntoView({ block: 'start' })
  }, [loaded])

  const test = useMutation({
    mutationFn: (c: Channel) => api<TestResult>(`/api/notifications/channels/${c.id}/test`, { method: 'POST', body: {} }),
    onMutate: (c) => setTests((t) => ({ ...t, [c.id]: undefined })),
    onSuccess: (res, c) => {
      setTests((t) => ({ ...t, [c.id]: res }))
      qc.invalidateQueries({ queryKey: ['alert-settings'] })
    },
    onError: (e) => toast('bad', errorText(e)),
  })
  const remove = useMutation({
    mutationFn: (c: Channel) => api(`/api/notifications/channels/${c.id}`, { method: 'DELETE' }),
    onSuccess: (_, c) => {
      toast('good', `Removed ${c.name}`)
      qc.invalidateQueries({ queryKey: ['alert-settings'] })
    },
    onError: (e) => toast('bad', errorText(e)),
  })
  const toggle = useMutation({
    mutationFn: (c: Channel) => api<Channel>(`/api/notifications/channels/${c.id}`, { method: 'PUT', body: { enabled: !c.enabled } }),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['alert-settings'] }),
    onError: (e) => !needsReauth(e) && toast('bad', errorText(e)),
  })

  const channels = q.data?.channels ?? []
  return (
    <Card className="px-5 py-4">
      <div id="alerts" className="mb-3 flex flex-wrap items-center gap-3 scroll-mt-24">
        <Bell className="size-5 text-lime-300" />
        <div className="min-w-[14rem] flex-1">
          <h2 className="font-display text-lg font-semibold text-white">Alerts</h2>
          <p className="text-sm text-ink-100/60">
            TainerHub sends one message when a problem starts and one when it clears, plus notices of what people do. Each alert has a level (info, warning, error or critical), and each channel gets the levels you choose. Everyone sees the alerts for their hosts on the{' '}
            <Link to="/alerts" className="underline underline-offset-2 hover:text-white">
              Alerts
            </Link>{' '}
            page.
          </p>
        </div>
        <Button variant="primary" icon={Plus} onClick={() => setEditing('new')}>
          Add channel
        </Button>
      </div>
      <ErrorNote error={q.error ? errorText(q.error) : null} />

      <h3 className="mb-2 mt-4 text-sm font-semibold text-white">Where alerts go</h3>
      {channels.length === 0 ? (
        !q.isPending && <p className="py-1 text-sm text-ink-100/50">No channels yet: alerts only show in TainerHub. Add ntfy, Gotify, Discord, Slack, Apprise or any webhook.</p>
      ) : (
        <div className="divide-y divide-line rounded-[3px] ring-1 ring-line">
          {channels.map((c) => {
            const t = tests[c.id]
            return (
              <div key={c.id} className="px-3 py-2.5">
                <div className="flex flex-wrap items-center gap-3">
                  <Switch on={c.enabled} busy={toggle.isPending && toggle.variables?.id === c.id} onChange={() => toggle.mutate(c)} label={`Send alerts to ${c.name}`} />
                  <span className="min-w-[12rem] flex-1">
                    <span className={cx('block truncate text-[13px] font-semibold', c.enabled ? 'text-white' : 'text-ink-100/50')}>{c.name}</span>
                    <span className="block text-xs text-ink-100/55">
                      {kindInfo(c.kind).label} · <span className="mono">{c.target}</span> · {minLevelText(c.minLevel)} · {c.recoveries ? 'problems and recoveries' : 'problems only'} ·{' '}
                      {c.lastError ? <span className="text-rose-300">last try failed</span> : c.lastSentAt ? `last sent ${timeAgo(c.lastSentAt)}` : 'nothing sent yet'}
                    </span>
                  </span>
                  <Button icon={Send} loading={test.isPending && test.variables?.id === c.id} onClick={() => test.mutate(c)}>
                    Send test
                  </Button>
                  <IconButton icon={Pencil} label={`Edit ${c.name}`} onClick={() => setEditing(c)} />
                  <IconButton
                    icon={Trash2}
                    label={`Remove ${c.name}`}
                    onClick={async () => {
                      if (await confirm({ title: `Remove ${c.name}?`, body: 'Alerts stop going there. They still show on the Alerts page.', confirm: 'Remove', danger: true })) remove.mutate(c)
                    }}
                  />
                </div>
                {t ? (
                  <div className="mt-1.5">{t.ok ? <Badge tone="good">Sent: check that it arrived</Badge> : <ErrorNote error={t.error ?? 'It failed'} />}</div>
                ) : (
                  c.lastError && <p className="mt-1 text-xs text-rose-300">{c.lastError}</p>
                )}
              </div>
            )
          })}
        </div>
      )}

      {q.data && <RulesForm rules={q.data.rules} />}
      <ChannelModal editing={editing} onClose={() => setEditing(null)} />
    </Card>
  )
}

function RulesForm({ rules }: { rules: Rules }) {
  const qc = useQueryClient()
  const toast = useToast()
  const [draft, setDraft] = useState<Rules>(rules)
  const [error, setError] = useState('')
  const saved = JSON.stringify(rules)
  useEffect(() => setDraft(JSON.parse(saved)), [saved])
  const dirty = JSON.stringify(draft) !== saved
  const save = useMutation({
    mutationFn: () => api<Rules>('/api/notifications/rules', { method: 'PUT', body: draft }),
    onSuccess: () => {
      toast('good', 'Saved the alert rules')
      qc.invalidateQueries({ queryKey: ['alert-settings'] })
    },
    onError: (e) => setError(errorText(e)),
  })
  const groups = RULE_GROUPS
  return (
    <form
      className="mt-6"
      onSubmit={(e) => {
        e.preventDefault()
        const problem = checkRules(draft)
        setError(problem)
        if (!problem) save.mutate()
      }}
    >
      <h3 className="text-sm font-semibold text-white">What to watch</h3>
      <p className="mb-2 text-xs text-ink-100/50">
        Checked every 30 seconds from what agents already send, and from the audit log for what people do. One message when a problem starts and one when it clears; a problem that comes back within 30 minutes counts as the same one. Each alert’s level decides which channels get it.
      </p>
      <div className="grid gap-4 lg:grid-cols-3">
        {groups.map((g) => (
          <fieldset key={g} className="rounded-[3px] p-3 ring-1 ring-line">
            <legend className="px-1 text-xs font-semibold uppercase tracking-wider text-ink-100/50">{g}</legend>
            <div className="space-y-3">
              {RULES.filter((r) => r.group === g).map((info) => (
                <RuleRow key={info.name} info={info} rules={draft} onChange={setDraft} />
              ))}
            </div>
          </fieldset>
        ))}
      </div>
      <ErrorNote error={error} />
      <div className="mt-3 flex justify-end gap-2">
        {dirty && (
          <Button type="button" variant="ghost" onClick={() => setDraft(JSON.parse(saved))}>
            Undo changes
          </Button>
        )}
        <Button variant="primary" disabled={!dirty} loading={save.isPending}>
          Save rules
        </Button>
      </div>
    </form>
  )
}

function RuleRow({ info, rules, onChange }: { info: RuleInfo; rules: Rules; onChange: (r: Rules) => void }) {
  const r = rules[info.name] ?? { on: false }
  const set = (patch: Partial<typeof r>) => onChange({ ...rules, [info.name]: { ...r, ...patch } })
  const [before, after] = info.text.split('{n}')
  return (
    <div className="flex items-start gap-2.5">
      <div className="pt-0.5">
        <Switch on={r.on} onChange={(on) => set({ on })} label={info.label} />
      </div>
      <div className="min-w-0 flex-1 text-sm">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span className={cx('font-medium', r.on ? 'text-white' : 'text-ink-100/50')}>{info.label}</span>
          <LevelSelect value={r.level ?? 'warning'} disabled={!r.on} label={`${info.label}: level`} onChange={(level) => set({ level })} />
        </div>
        <div className={cx('text-xs leading-relaxed', r.on ? 'text-ink-100/65' : 'text-ink-100/40')}>
          {after === undefined ? (
            info.text
          ) : (
            <>
              {before}
              <input
                type="number"
                inputMode="decimal"
                min={info.min}
                max={info.max}
                value={r.value ?? ''}
                disabled={!r.on}
                aria-label={`${info.label}: ${info.unit}`}
                onChange={(e) => set({ value: e.target.value === '' ? undefined : Number(e.target.value) })}
                className="mono mx-1 w-14 rounded-[2px] bg-white/[0.06] px-1.5 py-0.5 text-center text-xs text-white ring-1 ring-inset ring-white/15 outline-none focus:ring-2 focus:ring-lime-500/70 disabled:opacity-50"
              />
              {after}
            </>
          )}
        </div>
      </div>
    </div>
  )
}

function minLevelText(l?: Level) {
  if (!l || l === 'warning') return 'warning and above'
  if (l === 'info') return 'everything'
  if (l === 'critical') return 'critical only'
  return `${l} and above`
}

function LevelSelect({ value, onChange, disabled, label }: { value: Level; onChange: (l: Level) => void; disabled?: boolean; label: string }) {
  const tone = levelInfo(value).tone
  return (
    <select
      aria-label={label}
      value={value}
      disabled={disabled}
      onChange={(e) => onChange(e.target.value as Level)}
      className={cx(
        'rounded-[2px] bg-transparent px-1 py-[2px] font-mono text-[10.5px] uppercase tracking-wider ring-1 ring-inset outline-none focus:ring-2 focus:ring-lime-500/70 disabled:opacity-50',
        tone === 'bad' ? 'text-rose-300 ring-rose-500/30' : tone === 'warn' ? 'text-amber-300 ring-amber-500/30' : 'text-cyan-300 ring-cyan-500/30',
      )}
    >
      {LEVELS.map((l) => (
        <option key={l.level} value={l.level} className="bg-ink-900 text-white">
          {l.label}
        </option>
      ))}
    </select>
  )
}

function ChannelModal({ editing, onClose }: { editing: Channel | 'new' | null; onClose: () => void }) {
  const qc = useQueryClient()
  const toast = useToast()
  const isNew = editing === 'new'
  const current = editing && editing !== 'new' ? editing : null
  const [kind, setKind] = useState<ChannelKind>('ntfy')
  const [name, setName] = useState('')
  const [url, setUrl] = useState('')
  const [token, setToken] = useState('')
  const [clearToken, setClearToken] = useState(false)
  const [recoveries, setRecoveries] = useState(true)
  const [minLevel, setMinLevel] = useState<Level>('warning')
  const [error, setError] = useState<string | null>(null)
  const [tested, setTested] = useState<TestResult | null>(null)
  const [openedFor, setOpenedFor] = useState<Channel | 'new' | null>(null)
  if (editing !== openedFor) {
    // A new dialog: start from the channel being edited (never its address or token).
    setOpenedFor(editing)
    setKind(current?.kind ?? 'ntfy')
    setName(current?.name ?? '')
    setUrl('')
    setToken('')
    setClearToken(false)
    setRecoveries(current?.recoveries ?? true)
    setMinLevel(current?.minLevel ?? 'warning')
    setError(null)
    setTested(null)
  }
  const info = kindInfo(kind)
  const body = () => ({ name: name.trim() || info.label, kind, url, token, clearToken, recoveries, minLevel })
  const save = useMutation({
    mutationFn: () => (isNew ? api<Channel>('/api/notifications/channels', { method: 'POST', body: body() }) : api<Channel>(`/api/notifications/channels/${current!.id}`, { method: 'PUT', body: body() })),
    onSuccess: (c) => {
      toast('good', isNew ? `Added ${c.name}` : `Saved ${c.name}`)
      qc.invalidateQueries({ queryKey: ['alert-settings'] })
      onClose()
    },
    onError: (e) => setError(needsReauth(e) ? 'Sign in again, then save once more.' : errorText(e)),
  })
  const test = useMutation({
    // Unsaved changes are tested as typed; with the address left empty, the saved one is used.
    mutationFn: () => (url.trim() || isNew ? api<TestResult>('/api/notifications/test', { method: 'POST', body: body() }) : api<TestResult>(`/api/notifications/channels/${current!.id}/test`, { method: 'POST', body: {} })),
    onMutate: () => {
      setTested(null)
      setError(null)
    },
    onSuccess: setTested,
    onError: (e) => setError(errorText(e)),
  })
  return (
    <Modal open={editing !== null} onClose={onClose} title={isNew ? 'Add a channel' : `Edit ${current?.name ?? ''}`}>
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          setError(null)
          save.mutate()
        }}
      >
        <div>
          <span className="mb-1.5 block text-sm font-medium text-ink-100/80">Type</span>
          <div className="flex flex-wrap gap-1.5" role="radiogroup" aria-label="Channel type">
            {KINDS.map((k) => (
              <button
                key={k.kind}
                type="button"
                role="radio"
                aria-checked={kind === k.kind}
                onClick={() => {
                  setKind(k.kind)
                  setTested(null)
                }}
                className={cx('rounded-[3px] px-3 py-1.5 text-sm ring-1 ring-inset transition', kind === k.kind ? 'bg-lime-400 font-semibold text-ink-950 ring-lime-300' : 'text-ink-100/75 ring-white/15 hover:text-white')}
              >
                {k.label}
              </button>
            ))}
          </div>
        </div>
        <Input label="Name" value={name} onChange={(e) => setName(e.target.value)} placeholder={info.label} maxLength={80} autoComplete="off" />
        <Input
          label={info.url.label}
          value={url}
          onChange={(e) => setUrl(e.target.value)}
          placeholder={isNew ? info.url.placeholder : `${current?.target}/… (leave empty to keep it)`}
          required={isNew}
          className="mono"
          autoComplete="off"
          hint={`${info.url.hint} It's stored encrypted and never shown again.`}
        />
        {info.token && (
          <Input
            label={info.token.label}
            type="password"
            value={token}
            onChange={(e) => setToken(e.target.value)}
            required={isNew && info.token.required}
            autoComplete="new-password"
            placeholder={current?.hasToken && !clearToken ? '•••• set (leave empty to keep it)' : ''}
            hint={info.token.hint}
          />
        )}
        {info.token && current?.hasToken && !info.token.required && (
          <label className="flex items-center gap-2 text-sm text-ink-100/75">
            <input type="checkbox" checked={clearToken} onChange={(e) => setClearToken(e.target.checked)} className="accent-lime-400" /> Remove the saved token
          </label>
        )}
        <div>
          <span className="mb-1.5 block text-sm font-medium text-ink-100/80">Send</span>
          <div className="flex flex-wrap gap-1.5" role="radiogroup" aria-label="Which alerts to send">
            {LEVELS.map((l) => (
              <button
                key={l.level}
                type="button"
                role="radio"
                aria-checked={minLevel === l.level}
                onClick={() => setMinLevel(l.level)}
                className={cx('rounded-[3px] px-3 py-1.5 text-sm ring-1 ring-inset transition', minLevel === l.level ? 'bg-lime-400 font-semibold text-ink-950 ring-lime-300' : 'text-ink-100/75 ring-white/15 hover:text-white')}
              >
                {l.level === 'info' ? 'Everything' : l.level === 'critical' ? 'Critical only' : `${l.label} and above`}
              </button>
            ))}
          </div>
          <p className="mt-1.5 text-xs text-ink-100/50">Info is what people do (deploys, new users and so on). For a phone, Error and above keeps it to what needs you.</p>
        </div>
        <label className="flex items-center gap-2 text-sm text-ink-100/75">
          <input type="checkbox" checked={recoveries} onChange={(e) => setRecoveries(e.target.checked)} className="accent-lime-400" /> Also send a message when a problem clears
        </label>
        {tested && (tested.ok ? <Badge tone="good">Test sent: check that it arrived</Badge> : <ErrorNote error={tested.error ?? 'It failed'} />)}
        <ErrorNote error={error} />
        <div className="flex flex-wrap justify-end gap-2">
          <Button type="button" icon={Send} loading={test.isPending} disabled={isNew && !url.trim()} onClick={() => test.mutate()}>
            Send test
          </Button>
          <span className="flex-1" />
          <Button type="button" variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" icon={Bell} loading={save.isPending}>
            Save
          </Button>
        </div>
      </form>
    </Modal>
  )
}
