import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { RefreshCw } from 'lucide-react'
import { api, timeAgo, type Host } from './api'
import { Button, useToast } from './ui'
import { lastChecked, summarizeImages, type UpdateCheck } from './checkupdates'

/**
 * "Check for updates": asks each online host in hosts to check its
 * registries for newer images now (it also happens every few hours), then
 * refreshes the update badges. summarize turns the hosts' answers, by host
 * ID, into the message shown; by default, how many newer images there are.
 * Operators and up (POST /api/hosts/{id}/check-updates).
 */
export function CheckUpdatesButton({ hosts, summarize = summarizeImages }: { hosts: Host[]; summarize?: (results: Map<string, UpdateCheck>) => string }) {
  const toast = useToast()
  const qc = useQueryClient()
  const [busy, setBusy] = useState(false)
  const online = hosts.filter((h) => h.online)
  const run = async () => {
    setBusy(true)
    const results = new Map<string, UpdateCheck>()
    const failed: string[] = []
    await Promise.all(
      online.map(async (h) => {
        try {
          results.set(h.id, await api<UpdateCheck>(`/api/hosts/${h.id}/check-updates`, { method: 'POST' }))
        } catch {
          failed.push(h.name)
        }
      }),
    )
    setBusy(false)
    // The hub records the answer when the agent's next report arrives.
    setTimeout(() => qc.invalidateQueries({ queryKey: ['containers'] }), 1500)
    qc.invalidateQueries({ queryKey: ['hosts'] })
    toast(failed.length ? 'bad' : 'good', `${summarize(results)}${failed.length ? ` (couldn't check ${failed.join(', ')})` : ''}`)
  }
  const checked = lastChecked(online)
  return (
    <Button
      icon={RefreshCw}
      loading={busy}
      disabled={online.length === 0}
      onClick={run}
      title={`Ask ${online.length === 1 ? `${online[0].name}'s` : "each host's"} registry for newer images now (also happens every few hours)${checked ? `. Last checked ${timeAgo(checked)}` : ''}`}
    >
      Check for updates
    </Button>
  )
}

/** The small "update" tag next to a container's image. */
export function UpdateTag() {
  return (
    <span title="A newer image is available for this tag" className="shrink-0 rounded-[2px] bg-lime-400/15 px-1 py-[2px] font-mono text-[10px] uppercase leading-none tracking-wider text-lime-300 ring-1 ring-inset ring-lime-400/30">
      update
    </span>
  )
}
