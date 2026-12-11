// A container's own network figures (internal/agent/containernet.go): what
// to show, and what to say when there's nothing of its own to show. Kept free
// of React so `npm test` can check it.

import { rate } from './trends.ts'

type Ctr = { state?: string; net_rx?: number; net_tx?: number; hostNetwork?: boolean; networkOf?: string }

/** Whether the agent sent this container's network figures. */
export function hasNet(c: Ctr): boolean {
  return c.state === 'running' && Number.isFinite(c.net_rx) && Number.isFinite(c.net_tx)
}

/** "↓ 1.2 MB/s · ↑ 40 KB/s", or "–" without figures. */
export function netText(c: Ctr): string {
  return hasNet(c) ? `↓ ${rate(c.net_rx)} · ↑ ${rate(c.net_tx)}` : '–'
}

/**
 * Why a container's figures aren't its own, or why it has none. owner is
 * the name of the container whose network it shares (networkOf), users the
 * containers sharing its own. undefined when the figures are simply its own.
 */
export function netNote(c: Ctr, owner?: string, users: string[] = []): string | undefined {
  if (c.hostNetwork) return "It uses the host's network, so it has no figures of its own: see the host's Network chart."
  if (c.networkOf) return `It runs in ${owner ?? 'another container'}'s network: these are that network's totals, shared with everything in it.`
  if (users.length) return `${users.join(', ')} ${users.length === 1 ? 'runs' : 'run'} in this container's network: these totals include ${users.length === 1 ? 'its' : 'their'} traffic.`
  return undefined
}

/**
 * Why there are no figures for a running container that has its own
 * network: the agent can't see it (no host /proc mount, or an older agent),
 * or it only just started.
 */
export function noNetText(hostNoNet: boolean | undefined): string {
  return hostNoNet
    ? "The agent can't see network figures on this host. Add the network mount from the host's Network row on the Hosts page."
    : 'No figures yet. They appear after the next sample or two; an agent older than this feature sends none, so update it on the Hosts page if this stays.'
}
