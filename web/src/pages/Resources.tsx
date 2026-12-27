import { useMemo, useState, type ReactNode } from 'react'
import { useMutation, useQueries, useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, Boxes, Download, Eraser, FolderSymlink, HardDrive, Layers, Network, RefreshCw, Search, Trash2, WifiOff, type LucideIcon } from 'lucide-react'
import { api, can, errorText, pullErrorText, size, timeAgo, type Host, type ImageRes, type BuildCacheRes, type NetworkRes, type PruneResult, type VolumeRes } from '../api'
import { loadPref, savePref, useFleet } from '../fleet'
import { Button, Card, EmptyState, ErrorNote, IconButton, Input, Menu, Modal, cx, useConfirm, useToast } from '../ui'
import { useMe } from './AppLayout'
import { HostAutoPrune } from '../autopruneui'
import { RegistryAuthHint } from '../registries'
import { displayTag, isRollbackTag } from '../rollback'
import { ownResource } from '../own'
import { NewShareModal, ShareBadge } from '../sharesui'
import { shareText } from '../shares'
import { pruneText, pruneTotal, unusedVolumes, type HostPrune } from '../prune'

type Tab = 'images' | 'volumes' | 'networks'
type Row<T> = T & { host: Host }

const TABS: { key: Tab; label: string; icon: LucideIcon; color: string }[] = [
  { key: 'images', label: 'Images', icon: Layers, color: 'bg-lime-400 text-ink-950' },
  { key: 'volumes', label: 'Volumes', icon: HardDrive, color: 'bg-lime-400 text-ink-950' },
  { key: 'networks', label: 'Networks', icon: Network, color: 'bg-lime-400 text-ink-950' },
]

export function ResourcesPage() {
  const me = useMe()
  const { hosts } = useFleet()
  const online = hosts.filter((h) => h.online)
  const [tab, setTab] = useState<Tab>(() => loadPref('th.res.tab', ['images', 'volumes', 'networks'] as const, 'images'))
  const [hostFilter, setHostFilter] = useState<string>('all')
  const [q, setQ] = useState('')
  const [pulling, setPulling] = useState(false)
  const [sharing, setSharing] = useState(false)

  const results = useQueries({
    queries: online.map((h) => ({
      queryKey: ['res', tab, h.id],
      queryFn: () => api<unknown[]>(`/api/hosts/${h.id}/${tab}`),
      refetchInterval: 30000,
    })),
  })
  const loading = results.some((r) => r.isPending)
  const errors = results.map((r, i) => (r.isError ? `${online[i].name}: ${errorText(r.error)}` : null)).filter(Boolean)
  const rows = useMemo(
    () =>
      results.flatMap((r, i) => ((r.data as object[] | undefined) ?? []).map((x) => ({ ...x, host: online[i] }))).filter((x) => hostFilter === 'all' || x.host.id === hostFilter),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [results.map((r) => r.dataUpdatedAt).join(), hostFilter, tab],
  )

  return (
    <div className="animate-[rise_300ms_ease-out]">
      <div className="mb-6 flex flex-wrap items-center gap-3">
        <h1 className="mr-2 font-display text-3xl font-bold tracking-tight text-white">Resources</h1>
        <div className="flex gap-1 rounded-[3px] bg-ink-950/60 p-0.5 ring-1 ring-line">
          {TABS.map((t) => (
            <button
              key={t.key}
              onClick={() => {
                setTab(t.key)
                savePref('th.res.tab', t.key)
              }}
              className={cx(
                'flex items-center gap-1.5 rounded-[2px] px-3.5 py-1.5 font-display text-[12px] font-semibold uppercase tracking-[0.08em] transition',
                tab === t.key ? t.color : 'text-ink-100/70 hover:text-white',
              )}
            >
              <t.icon className="size-4" />
              {t.label}
            </button>
          ))}
        </div>
        <div className="ml-auto flex flex-wrap items-center gap-2">
          <div className="relative">
            <Search className="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-ink-100/50" />
            <input
              value={q}
              onChange={(e) => setQ(e.target.value)}
              placeholder="Filter"
              className="w-44 rounded-[2px] bg-ink-950/70 py-1.5 pl-9 pr-3 text-sm text-white ring-1 ring-inset ring-white/12 outline-none placeholder:text-ink-100/35 focus:ring-lime-400/60"
            />
          </div>
          {tab === 'images' && can(me.user, 'operator') && (
            <Button variant="primary" icon={Download} onClick={() => setPulling(true)}>
              Pull image
            </Button>
          )}
          {tab === 'volumes' && can(me.user, 'admin') && (
            <Button variant="primary" icon={FolderSymlink} onClick={() => setSharing(true)} disabled={online.length === 0}>
              New network share
            </Button>
          )}
          <PruneMenu tab={tab} hosts={online} offline={hosts.filter((h) => !h.online)} />
        </div>
      </div>

      <div className="mb-5 flex flex-wrap gap-2">
        {[{ id: 'all', name: 'All hosts' }, ...online].map((h) => (
          <button
            key={h.id}
            onClick={() => setHostFilter(h.id)}
            className={cx(
              'rounded-[2px] px-3.5 py-1 text-xs font-semibold transition',
              hostFilter === h.id ? 'bg-lime-400 text-ink-950' : 'text-ink-100/75 ring-1 ring-inset ring-line hover:text-white hover:ring-lime-400/40',
            )}
          >
            {h.name}
          </button>
        ))}
        {hosts.length > online.length && (
          <span className="flex items-center gap-1 px-2 text-xs text-ink-100/50">
            <WifiOff className="size-3.5" /> {hosts.length - online.length} offline host(s) not shown
          </span>
        )}
      </div>

      {(hostFilter !== 'all' || online.length === 1) && online.length > 0 && <HostAutoPrune hostId={hostFilter === 'all' ? online[0].id : hostFilter} />}

      {errors.length > 0 && (
        <div className="mb-4">
          <ErrorNote error={errors.join(' · ')} />
        </div>
      )}
      {online.length === 0 ? (
        <EmptyState icon={WifiOff} title="No hosts online">
          Resources are read live from each host's agent.
        </EmptyState>
      ) : tab === 'images' ? (
        <ImagesTable rows={rows as Row<ImageRes>[]} q={q} loading={loading} />
      ) : tab === 'volumes' ? (
        <VolumesTable rows={rows as Row<VolumeRes>[]} q={q} loading={loading} />
      ) : (
        <NetworksTable rows={rows as Row<NetworkRes>[]} q={q} loading={loading} />
      )}

      <NewShareModal open={sharing} onClose={() => setSharing(false)} hosts={online} defaultHost={hostFilter === 'all' ? online[0]?.id : hostFilter} />
      <PullModal open={pulling} onClose={() => setPulling(false)} hosts={online} defaultHost={hostFilter === 'all' ? online[0]?.id : hostFilter} />
    </div>
  )
}

// ---------------- shared bits ----------------

function useResourceMutation() {
  const qc = useQueryClient()
  const toast = useToast()
  return useMutation({
    mutationFn: (v: { path: string; method: 'DELETE' | 'POST'; body?: unknown; done: (r: unknown) => string }) => api<unknown>(v.path, { method: v.method, body: v.body }).then((r) => v.done(r)),
    onSuccess: (msg) => {
      toast('good', msg)
      qc.invalidateQueries({ queryKey: ['res'] })
    },
    onError: (e) => toast('bad', pullErrorText(e)),
  })
}

function UsedBy({ names }: { names: string[] }) {
  if (names.length === 0) return <span className="rounded-[2px] bg-amber-400/10 px-1.5 py-[3px] font-mono text-[10.5px] font-medium uppercase leading-none tracking-wider text-amber-300 ring-1 ring-amber-400/25">unused</span>
  return (
    <span className="flex flex-wrap gap-1">
      {names.slice(0, 3).map((n) => (
        <span key={n} className="rounded-[2px] bg-emerald-400/10 px-1.5 py-[3px] font-mono text-[10.5px] font-medium uppercase leading-none tracking-wider text-emerald-200 ring-1 ring-emerald-400/20">
          {n}
        </span>
      ))}
      {names.length > 3 && <span className="text-[11px] text-ink-100/50">+{names.length - 3}</span>}
    </span>
  )
}

/** An image TainerHub keeps (tagged tainerhub-rollback/…) so a stack can be rolled back to it. */
function KeptBadge({ stacks }: { stacks: string[] }) {
  return (
    <span
      title="TainerHub's prunes leave this image so the stack can roll back to it. A docker image prune -a run outside TainerHub can still remove it."
      className="rounded-[2px] bg-cyan-400/10 px-1.5 py-[3px] font-mono text-[10.5px] font-medium uppercase leading-none tracking-wider text-cyan-200 ring-1 ring-cyan-400/25"
    >
      kept for rollback of {stacks.join(', ')}
    </span>
  )
}

// Where the page is narrow (a phone, a folded screen, one side of a split),
// the columns in `hide` give way: their details go on a line under the
// name (NarrowMeta) instead of off the side of the table.
const WIDE = 'hidden @2xl:table-cell'

function NarrowMeta({ children }: { children: React.ReactNode }) {
  return <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-ink-100/55 @2xl:hidden">{children}</div>
}

function Table({ head, hide = [], children, empty, loading }: { head: string[]; hide?: number[]; children: React.ReactNode; empty: boolean; loading: boolean }) {
  return (
    <Card className="overflow-hidden">
      <div className="overflow-x-auto">
        <table className="w-full text-sm [&_td]:px-3 [&_th]:px-3 @2xl:[&_td]:px-5 @2xl:[&_th]:px-5">
          <thead className="border-b border-white/[0.08] text-left text-[11px] font-semibold uppercase tracking-[0.14em] text-ink-100/50">
            <tr>
              {head.map((h, i) => (
                <th key={i} className={cx('px-5 py-3', i === head.length - 1 && 'text-right', hide.includes(i) && WIDE)}>
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody className="divide-y divide-white/[0.05]">{children}</tbody>
        </table>
      </div>
      {empty && <div className="px-5 py-12 text-center text-sm text-ink-100/50">{loading ? 'Loading from your agents…' : 'Nothing here.'}</div>}
    </Card>
  )
}

const match = (q: string, ...xs: (string | undefined)[]) => !q || xs.some((x) => x?.toLowerCase().includes(q.toLowerCase()))

// ---------------- images ----------------

function ImagesTable({ rows, q, loading }: { rows: Row<ImageRes>[]; q: string; loading: boolean }) {
  const me = useMe()
  const confirm = useConfirm()
  const m = useResourceMutation()
  const list = rows.filter((r) => match(q, r.host.name, r.id, ...r.tags))
  const total = list.reduce((a, r) => a + r.size, 0)
  const unused = list.filter((r) => r.usedBy.length === 0).reduce((a, r) => a + r.size, 0)
  const operator = can(me.user, 'operator')
  const admin = can(me.user, 'admin')
  return (
    <>
      <Summary items={[`${list.length} images`, `${size(total)} on disk`, `${size(unused)} unused`]} />
      <Table head={['Image', 'Host', 'Size', 'Created', 'Used by', '']} hide={[1, 3, 4]} empty={list.length === 0} loading={loading}>
        {list.map((r) => {
          const tag = displayTag(r.tags)
          const kept = r.keptFor ?? []
          return (
            <tr key={r.host.id + r.id} className="transition hover:bg-white/[0.03]">
              <td className="px-5 py-3">
                <div className="mono text-[13px] text-white">{tag ?? <span className="text-ink-100/50">&lt;untagged&gt;</span>}</div>
                <div className="mono text-[11px] text-ink-100/40">
                  {r.id.replace('sha256:', '').slice(0, 12)}
                  {r.tags.length > 1 && ` · +${r.tags.length - 1} tags`}
                </div>
                <NarrowMeta>
                  <span>{r.host.name}</span>
                  <span>· {timeAgo(new Date(r.created * 1000).toISOString())}</span>
                  <UsedBy names={r.usedBy} />
                  {kept.length > 0 && <KeptBadge stacks={kept} />}
                </NarrowMeta>
              </td>
              <td className={cx('whitespace-nowrap px-5 py-3 text-ink-100/80', WIDE)}>{r.host.name}</td>
              <td className="mono whitespace-nowrap px-5 py-3 align-top text-ink-100/80 @2xl:align-middle">{size(r.size)}</td>
              <td className={cx('whitespace-nowrap px-5 py-3 text-ink-100/60', WIDE)}>{timeAgo(new Date(r.created * 1000).toISOString())}</td>
              <td className={cx('px-5 py-3', WIDE)}>
                <span className="flex flex-wrap items-center gap-1">
                  <UsedBy names={r.usedBy} />
                  {kept.length > 0 && <KeptBadge stacks={kept} />}
                </span>
              </td>
              <td className="px-5 py-3">
                {operator && (
                  <div className="flex justify-end gap-0.5">
                    {tag && !isRollbackTag(tag) && (
                      <IconButton
                        icon={RefreshCw}
                        label={`Pull ${tag} again (update)`}
                        tone="good"
                        onClick={() =>
                          m.mutate({
                            path: `/api/hosts/${r.host.id}/images/pull`,
                            method: 'POST',
                            body: { ref: tag },
                            done: (res) => `${tag} on ${r.host.name}: ${(res as { status?: string })?.status || 'pulled'}`,
                          })
                        }
                      />
                    )}
                    <IconButton
                      icon={Trash2}
                      label={
                        r.usedBy.length
                          ? 'In use: remove its containers first'
                          : kept.length && !admin
                            ? `Kept so ${kept.join(', ')} can be rolled back: only an admin can remove it`
                            : 'Remove image'
                      }
                      tone="bad"
                      disabled={r.usedBy.length > 0 || (kept.length > 0 && !admin)}
                      onClick={async () => {
                        const path = `/api/hosts/${r.host.id}/images/${encodeURIComponent(r.id)}`
                        if (kept.length > 0) {
                          if (
                            await confirm({
                              title: `Remove an image kept for rollback?`,
                              body: `TainerHub keeps ${tag ?? 'this image'} on ${r.host.name} so ${kept.join(', ')} can be rolled back to it. After removing it, rolling back fails with "the previous image is gone".`,
                              confirm: 'Remove anyway',
                              danger: true,
                            })
                          )
                            m.mutate({ path: path + '?force=1', method: 'DELETE', done: () => `Image removed from ${r.host.name}` })
                          return
                        }
                        if (await confirm({ title: `Remove ${tag ?? 'this image'}?`, body: `Deletes the image from ${r.host.name}. It can be pulled again later.`, confirm: 'Remove', danger: true }))
                          m.mutate({ path, method: 'DELETE', done: () => `Image removed from ${r.host.name}` })
                      }}
                    />
                  </div>
                )}
              </td>
            </tr>
          )
        })}
      </Table>
    </>
  )
}

// ---------------- volumes ----------------

function VolumesTable({ rows, q, loading }: { rows: Row<VolumeRes>[]; q: string; loading: boolean }) {
  const me = useMe()
  const confirm = useConfirm()
  const m = useResourceMutation()
  const list = rows.filter((r) => match(q, r.host.name, r.name, r.project, r.share && shareText(r.share)))
  const admin = can(me.user, 'admin')
  return (
    <>
      <Summary items={[`${list.length} volumes`, `${list.filter((v) => v.usedBy.length === 0).length} unused`]} />
      <Table head={['Volume', 'Host', 'Stack', 'Driver', 'Used by', '']} hide={[1, 2, 3, 4]} empty={list.length === 0} loading={loading}>
        {list.map((r) => (
          <tr key={r.host.id + r.name} className="transition hover:bg-white/[0.03]">
            <td className="px-5 py-3">
              <div className="mono max-w-[13rem] truncate text-[13px] text-white @2xl:max-w-xs" title={r.name}>
                {r.name}
              </div>
              <div className="mono max-w-[13rem] truncate text-[11px] text-ink-100/40 @2xl:max-w-xs" title={r.mountpoint}>
                {r.mountpoint}
              </div>
              <NarrowMeta>
                <span>{r.host.name}</span>
                {r.project && (
                  <span className="inline-flex items-center gap-1 text-cyan-300">
                    <Boxes className="size-3" />
                    {r.project}
                  </span>
                )}
                {r.share && <ShareBadge share={r.share} />}
                <UsedBy names={r.usedBy} />
              </NarrowMeta>
            </td>
            <td className={cx('whitespace-nowrap px-5 py-3 text-ink-100/80', WIDE)}>{r.host.name}</td>
            <td className={cx('px-5 py-3', WIDE)}>
              {r.project ? (
                <span className="inline-flex items-center gap-1 text-cyan-300">
                  <Boxes className="size-3.5" />
                  {r.project}
                </span>
              ) : (
                <span className="text-ink-100/40">–</span>
              )}
            </td>
            <td className={cx('px-5 py-3 text-ink-100/60', WIDE)}>{r.share ? <ShareBadge share={r.share} /> : r.driver}</td>
            <td className={cx('px-5 py-3', WIDE)}>
              <UsedBy names={r.usedBy} />
            </td>
            <td className="px-5 py-3 text-right">
              {admin && (
                <IconButton
                  icon={Trash2}
                  label={r.usedBy.length ? 'In use' : 'Delete volume and its data'}
                  tone="bad"
                  disabled={r.usedBy.length > 0}
                  onClick={async () => {
                    if (
                      await confirm({
                        title: `Delete volume ${r.name}?`,
                        body: (
                          <>
                            All data in this volume on {r.host.name} is <b>permanently deleted</b>. This can't be undone.
                            {ownResource(r, r.host.hello?.own_project) && <OwnVolumeNote />}
                          </>
                        ),
                        confirm: 'Delete volume',
                        danger: true,
                        ack: ownResource(r, r.host.hello?.own_project) ? 'I understand TainerHub may not come back without a backup.' : undefined,
                      })
                    )
                      m.mutate({ path: `/api/hosts/${r.host.id}/volumes/${encodeURIComponent(r.name)}`, method: 'DELETE', done: () => `Volume ${r.name} deleted` })
                  }}
                />
              )}
            </td>
          </tr>
        ))}
      </Table>
    </>
  )
}

// ---------------- networks ----------------

function NetworksTable({ rows, q, loading }: { rows: Row<NetworkRes>[]; q: string; loading: boolean }) {
  const me = useMe()
  const confirm = useConfirm()
  const m = useResourceMutation()
  const list = rows.filter((r) => match(q, r.host.name, r.name, r.project, r.driver))
  const operator = can(me.user, 'operator')
  return (
    <>
      <Summary items={[`${list.length} networks`, `${list.filter((n) => !n.builtin && n.usedBy.length === 0).length} unused`]} />
      <Table head={['Network', 'Host', 'Driver', 'Scope', 'Used by', '']} hide={[1, 2, 3, 4]} empty={list.length === 0} loading={loading}>
        {list.map((r) => (
          <tr key={r.host.id + r.id} className="transition hover:bg-white/[0.03]">
            <td className="px-5 py-3">
              <div className="flex items-center gap-2">
                <span className="mono text-[13px] text-white">{r.name}</span>
                {r.builtin && <span className="rounded-[2px] bg-white/10 px-1.5 py-[3px] font-mono text-[10.5px] font-medium uppercase leading-none tracking-wider text-ink-100/70">built-in</span>}
                {r.internal && <span className="rounded-[2px] bg-amber-400/10 px-1.5 py-[3px] font-mono text-[10.5px] font-medium uppercase leading-none tracking-wider text-amber-300">internal</span>}
              </div>
              {r.project && <div className="text-[11px] text-cyan-300">stack: {r.project}</div>}
              <NarrowMeta>
                <span>
                  {r.host.name} · {r.driver}
                </span>
                {!r.builtin && <UsedBy names={r.usedBy} />}
              </NarrowMeta>
            </td>
            <td className={cx('whitespace-nowrap px-5 py-3 text-ink-100/80', WIDE)}>{r.host.name}</td>
            <td className={cx('px-5 py-3 text-ink-100/60', WIDE)}>{r.driver}</td>
            <td className={cx('px-5 py-3 text-ink-100/60', WIDE)}>{r.scope}</td>
            <td className={cx('px-5 py-3', WIDE)}>{r.builtin ? <span className="text-xs text-ink-100/40">–</span> : <UsedBy names={r.usedBy} />}</td>
            <td className="px-5 py-3 text-right">
              {operator && !r.builtin && (
                <IconButton
                  icon={Trash2}
                  label={r.usedBy.length ? 'In use' : 'Remove network'}
                  tone="bad"
                  disabled={r.usedBy.length > 0}
                  onClick={async () => {
                    const own = ownResource(r, r.host.hello?.own_project)
                    const body = own ? (
                      <>
                        Removes it from {r.host.name}.
                        <OwnNote>
                          It belongs to TainerHub itself. Its containers can't start again without it until <code className="mono">docker compose up -d</code> is run in TainerHub's folder on {r.host.name}, which
                          creates it again.
                        </OwnNote>
                      </>
                    ) : (
                      `Removes it from ${r.host.name}.`
                    )
                    if (await confirm({ title: `Remove network ${r.name}?`, body, confirm: 'Remove', danger: true, ack: own ? 'I understand TainerHub may not start again until then.' : undefined }))
                      m.mutate({ path: `/api/hosts/${r.host.id}/networks/${encodeURIComponent(r.id)}`, method: 'DELETE', done: () => `Network ${r.name} removed` })
                  }}
                />
              )}
            </td>
          </tr>
        ))}
      </Table>
    </>
  )
}

const OWN_VOLUME_TEXT =
  "If it holds the hub's data or its database, every user, host and stack is lost, and every agent has to be reinstalled with a new join token. If it's an agent's, that host has to be reinstalled with one."

/** A warning about TainerHub's own volumes and networks. */
function OwnNote({ children }: { children: ReactNode }) {
  return (
    <div className="mt-3 flex gap-2.5 rounded-[3px] bg-amber-400/[0.07] p-3 text-amber-100 ring-1 ring-inset ring-amber-400/25">
      <AlertTriangle className="mt-0.5 size-4 shrink-0 text-amber-300" />
      <div>{children}</div>
    </div>
  )
}

function OwnVolumeNote() {
  return <OwnNote>It belongs to TainerHub itself. {OWN_VOLUME_TEXT}</OwnNote>
}

function Summary({ items }: { items: string[] }) {
  return (
    <div className="mb-3 flex flex-wrap gap-2 text-xs text-ink-100/70">
      {items.map((s) => (
        <span key={s} className="rounded-[2px] bg-white/[0.05] px-3 py-1 ring-1 ring-white/10">
          {s}
        </span>
      ))}
    </div>
  )
}

// ---------------- prune & pull ----------------

/** What each prune option removes, and what it leaves, as the menu says it. */
const PRUNE_OPTIONS: Record<Tab, { light: { label: string; description: string }; all?: { label: string; description: string } }> = {
  images: {
    light: { label: 'Dangling images', description: 'Untagged leftovers from rebuilds and newer pulls.' },
    all: { label: 'All unused images', description: "Every image no container uses, except those kept for rollback. They're pulled again when needed." },
  },
  volumes: {
    light: { label: 'Anonymous volumes', description: 'Unnamed volumes no container uses, left behind by removed containers. Named volumes and network shares stay.' },
    all: { label: 'All unused volumes', description: 'Every volume no container uses, named ones too: their data is deleted. Network shares stay.' },
  },
  networks: {
    light: { label: 'Unused networks', description: "Networks no container is attached to. Docker's built-in ones stay." },
  },
}

function PruneMenu({ tab, hosts, offline }: { tab: Tab; hosts: Host[]; offline: Host[] }) {
  const me = useMe()
  const qc = useQueryClient()
  const confirm = useConfirm()
  const m = useResourceMutation()
  const toast = useToast()
  const [busyAll, setBusyAll] = useState(false)
  const allowed = tab === 'volumes' ? can(me.user, 'admin') : can(me.user, 'operator')
  if (!allowed || hosts.length === 0) return null
  const copy = {
    images: { light: 'dangling images (untagged layers)', all: 'every image not used by a container' },
    volumes: { light: 'unused anonymous volumes', all: 'every unused volume, including named ones, but not network shares' },
    networks: { light: 'unused networks', all: 'unused networks' },
  }[tab]
  const go = async (h: Host, all: boolean) => {
    // Named volumes TainerHub itself uses that nothing runs with right now
    // (say, while the hub is being recreated): a full prune would delete them.
    const unusedVols = tab === 'volumes' && all ? (qc.getQueryData<VolumeRes[]>(['res', 'volumes', h.id]) ?? []).filter((v) => v.usedBy.length === 0) : []
    const ownUnused = unusedVols.filter((v) => !v.share && ownResource(v, h.hello?.own_project)).map((v) => v.name)
    // Network share volumes are never pruned (the agent skips them): they
    // only hold the share's address and login.
    const sharesKept = unusedVols.filter((v) => v.share).map((v) => v.name)
    const ok = await confirm({
      title: `Prune ${tab} on ${h.name}?`,
      body: (
        <>
          Removes {all ? copy.all : copy.light}.{tab === 'volumes' && <b> Data in those volumes is deleted permanently.</b>}
          {sharesKept.length > 0 && (
            <span className="mt-2 block">
              Unused network share {sharesKept.length === 1 ? 'volume' : 'volumes'} <span className="mono">{sharesKept.join(', ')}</span> {sharesKept.length === 1 ? 'stays' : 'stay'}: delete {sharesKept.length === 1 ? 'it' : 'them'} on {sharesKept.length === 1 ? 'its' : 'their'} own if you no longer need {sharesKept.length === 1 ? 'it' : 'them'}.
            </span>
          )}
          {ownUnused.length > 0 && (
            <OwnNote>
              That includes TainerHub's own {ownUnused.length === 1 ? 'volume' : 'volumes'} <span className="mono">{ownUnused.join(', ')}</span>, which no container uses right now. {OWN_VOLUME_TEXT}
            </OwnNote>
          )}
        </>
      ),
      confirm: 'Prune',
      danger: true,
      ack: ownUnused.length ? 'I understand TainerHub may not come back without a backup.' : undefined,
    })
    if (!ok) return
    m.mutate({
      path: `/api/hosts/${h.id}/${tab}/prune${all ? '?all=1' : ''}`,
      method: 'POST',
      done: (r) => `${h.name}: ${pruneText(r as PruneResult, tab)}`,
    })
  }
  // The build cache: layers docker build keeps to speed up the next build.
  // Its size comes from Docker's records, so asking is cheap.
  const goBuildCache = async (h: Host) => {
    let bc: BuildCacheRes
    try {
      bc = await api<BuildCacheRes>(`/api/hosts/${h.id}/build-cache`)
    } catch (e) {
      toast('bad', `${h.name}: couldn't read the build cache: ${errorText(e)}`)
      return
    }
    if (!bc.reclaimable) {
      toast('good', `${h.name}: no unused build cache${bc.size ? ` (${size(bc.size)} is in use by a build running now)` : ''}`)
      return
    }
    const ok = await confirm({
      title: `Prune the build cache on ${h.name}?`,
      body: (
        <>
          Frees about <b>{size(bc.reclaimable)}</b>: the layers <span className="mono">docker build</span> keeps to make the next build faster. Images and volumes stay; the next build on this host starts from scratch.
        </>
      ),
      confirm: 'Prune',
      danger: true,
    })
    if (!ok) return
    m.mutate({
      path: `/api/hosts/${h.id}/build-cache/prune`,
      method: 'POST',
      done: (r) => `${h.name}: freed ${size((r as PruneResult).reclaimed)} of build cache`,
    })
  }

  // ---- all hosts at once ----

  /** Asks every host at the same time; one that fails doesn't stop the others. */
  const askAll = <T,>(path: (h: Host) => string, method?: 'POST') =>
    Promise.all(
      hosts.map(async (h) => {
        try {
          return { h, data: await api<T>(path(h), method && { method }) }
        } catch (e) {
          return { h, error: errorText(e) }
        }
      }),
    )
  /** Prunes on these hosts at the same time, then shows how it went on each. */
  const runAll = async (on: Host[], path: (h: Host) => string, what: string) => {
    setBusyAll(true)
    const rs: HostPrune[] = await Promise.all(
      on.map(async (h) => {
        try {
          return { host: h.name, result: await api<PruneResult>(path(h), { method: 'POST' }) }
        } catch (e) {
          return { host: h.name, error: errorText(e) }
        }
      }),
    )
    setBusyAll(false)
    qc.invalidateQueries({ queryKey: ['res'] })
    await confirm({
      title: 'Prune finished',
      body: (
        <>
          {pruneTotal(rs, what)}.
          <PerHost
            rows={rs.map((r) => ({
              name: r.host,
              text: r.result ? (what === 'build cache' ? `freed ${size(r.result.reclaimed)}` : pruneText(r.result, what)) : `failed: ${r.error}`,
              bad: !r.result,
            }))}
          />
        </>
      ),
      confirm: null,
    })
  }
  const offlineNote = offline.length > 0 && <span className="mt-2 block">Offline, so left out: {offline.map((h) => h.name).join(', ')}.</span>

  const goAll = async (all: boolean) => {
    let on = hosts
    let preview: ReactNode = <PerHost rows={hosts.map((h) => ({ name: h.name }))} />
    let own: string[] = []
    let named = 0
    if (tab === 'volumes' && all) {
      // Deletes data on every host, so say exactly what, read just now. A
      // host that can't say what it would delete is left out.
      setBusyAll(true)
      const lists = await askAll<VolumeRes[]>((h) => `/api/hosts/${h.id}/volumes`)
      setBusyAll(false)
      const plans = lists.map((l) => ({ ...l, u: l.data && unusedVolumes(l.data, l.h.hello?.own_project) }))
      on = plans.filter((p) => p.u && p.u.named.length + p.u.anonymous > 0).map((p) => p.h)
      own = plans.flatMap((p) => p.u?.own.map((n) => `${n} (${p.h.name})`) ?? [])
      named = plans.reduce((n, p) => n + (p.u?.named.length ?? 0), 0)
      preview = (
        <PerHost
          rows={plans.map(({ h, u, error }) => ({
            name: h.name,
            bad: !u,
            text: !u ? `left out, couldn't read its volumes: ${error}` : u.named.length + u.anonymous === 0 ? 'nothing unused' : u.anonymous ? `${u.anonymous} anonymous${u.named.length ? ', and:' : ''}` : undefined,
            names: u?.named,
          }))}
        />
      )
      if (on.length === 0) {
        await confirm({ title: 'No unused volumes to prune', body: <>{preview}{offlineNote}</>, confirm: null })
        return
      }
    }
    const ok = await confirm({
      title: `Prune ${tab} on ${on.length === hosts.length ? 'all hosts' : `${on.length} ${on.length === 1 ? 'host' : 'hosts'}`}?`,
      body: (
        <>
          On each host, removes {all ? copy.all : copy.light}.{tab === 'volumes' && <b> Data in those volumes is deleted permanently.</b>}
          {preview}
          {offlineNote}
          {own.length > 0 && (
            <OwnNote>
              That includes TainerHub's own {own.length === 1 ? 'volume' : 'volumes'} <span className="mono">{own.join(', ')}</span>, which no container uses right now. {OWN_VOLUME_TEXT}
            </OwnNote>
          )}
        </>
      ),
      confirm: `Prune ${on.length} ${on.length === 1 ? 'host' : 'hosts'}`,
      danger: true,
      ack: own.length
        ? 'I understand TainerHub may not come back without a backup.'
        : named
          ? `I understand the data in ${named === 1 ? 'this named volume' : `these ${named} named volumes`} is deleted for good.`
          : undefined,
    })
    if (ok) await runAll(on, (h) => `/api/hosts/${h.id}/${tab}/prune${all ? '?all=1' : ''}`, tab)
  }

  const goBuildCacheAll = async () => {
    setBusyAll(true)
    const caches = await askAll<BuildCacheRes>((h) => `/api/hosts/${h.id}/build-cache`)
    setBusyAll(false)
    const on = caches.filter((c) => c.data?.reclaimable).map((c) => c.h)
    const preview = (
      <PerHost rows={caches.map((c) => ({ name: c.h.name, bad: !c.data, text: c.data ? (c.data.reclaimable ? `about ${size(c.data.reclaimable)}` : 'nothing unused') : `left out, couldn't read it: ${c.error}` }))} />
    )
    if (on.length === 0) {
      await confirm({ title: 'No unused build cache', body: <>{preview}{offlineNote}</>, confirm: null })
      return
    }
    const ok = await confirm({
      title: `Prune the build cache on ${on.length} ${on.length === 1 ? 'host' : 'hosts'}?`,
      body: (
        <>
          Frees about <b>{size(caches.reduce((n, c) => n + (c.data?.reclaimable ?? 0), 0))}</b> in all: the layers <span className="mono">docker build</span> keeps to make the next build faster. Images and volumes stay.
          {preview}
          {offlineNote}
        </>
      ),
      confirm: `Prune ${on.length} ${on.length === 1 ? 'host' : 'hosts'}`,
      danger: true,
    })
    if (ok) await runAll(on, (h) => `/api/hosts/${h.id}/build-cache/prune`, 'build cache')
  }

  const options = (group: string, prune: (all: boolean) => void, buildCache: () => void) => {
    const o = PRUNE_OPTIONS[tab]
    return [
      { group, label: o.light.label, description: o.light.description, icon: Eraser, onClick: () => prune(false) },
      ...(o.all ? [{ group, label: o.all.label, description: o.all.description, icon: Trash2, danger: true, onClick: () => prune(true) }] : []),
      ...(tab === 'images' ? [{ group, label: 'Build cache', description: 'Layers docker build keeps to speed up the next build. Images stay. Shows how much it frees first.', icon: Eraser, onClick: buildCache }] : []),
    ]
  }
  return (
    <Menu
      trigger={(toggle, menu) => (
        <Button {...menu} icon={Eraser} onClick={toggle} loading={m.isPending || busyAll}>
          Prune
        </Button>
      )}
      items={[
        ...(hosts.length > 1 ? options(`On all hosts (${hosts.length})`, goAll, goBuildCacheAll) : []),
        ...hosts.flatMap((h) => options(`On ${h.name}`, (all) => go(h, all), () => goBuildCache(h))),
      ]}
    />
  )
}

/** A line per host in a prune dialog, with the volumes it's about. */
function PerHost({ rows }: { rows: { name: string; text?: string; bad?: boolean; names?: string[] }[] }) {
  return (
    <ul className="mt-3 max-h-64 divide-y divide-line overflow-y-auto rounded-[3px] ring-1 ring-line">
      {rows.map((r) => (
        <li key={r.name} className="px-3 py-2">
          <span className="font-semibold text-white">{r.name}</span>
          {r.text && <span className={cx('ml-2 text-xs', r.bad ? 'text-rose-200' : 'text-ink-100/60')}>{r.text}</span>}
          {!!r.names?.length && <span className="mono mt-1 block break-all text-xs text-rose-200">{r.names.join(', ')}</span>}
        </li>
      ))}
    </ul>
  )
}

function PullModal({ open, onClose, hosts, defaultHost }: { open: boolean; onClose: () => void; hosts: Host[]; defaultHost?: string }) {
  const [ref, setRef] = useState('')
  const [hostId, setHostId] = useState<string | undefined>(undefined)
  const [error, setError] = useState<string | null>(null)
  const m = useResourceMutation()
  const target = hostId ?? defaultHost
  return (
    <Modal open={open} onClose={onClose} title="Pull an image">
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          setError(null)
          const h = hosts.find((x) => x.id === target)
          if (!h) return setError('Pick a host')
          m.mutate(
            { path: `/api/hosts/${h.id}/images/pull`, method: 'POST', body: { ref: ref.trim() }, done: (r) => `${h.name}: ${(r as { status?: string })?.status || 'pulled ' + ref}` },
            {
              onSuccess: () => {
                setRef('')
                onClose()
              },
              onError: (err) => setError(errorText(err)),
            },
          )
        }}
      >
        <Input label="Image" placeholder="nginx:1.27 or ghcr.io/org/app:tag" value={ref} onChange={(e) => setRef(e.target.value)} autoFocus required className="mono" hint="Private registries use the logins saved under Settings → Container registries." />
        <div>
          <span className="mb-1.5 block text-sm font-medium text-ink-100/80">Host</span>
          <div className="flex flex-wrap gap-2">
            {hosts.map((h) => (
              <button
                type="button"
                key={h.id}
                onClick={() => setHostId(h.id)}
                className={cx('rounded-[2px] px-3.5 py-1.5 text-sm font-semibold transition', target === h.id ? 'bg-lime-400 text-ink-950' : 'text-ink-100/75 ring-1 ring-inset ring-line hover:ring-lime-400/40')}
              >
                {h.name}
              </button>
            ))}
          </div>
        </div>
        <ErrorNote error={error} />
        <RegistryAuthHint error={error} />
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" icon={Download} loading={m.isPending}>
            {m.isPending ? 'Pulling…' : 'Pull'}
          </Button>
        </div>
      </form>
    </Modal>
  )
}
