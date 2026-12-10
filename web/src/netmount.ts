// The host network row on a host card, and adding the read-only
// /proc/1/net/dev mount to an agent that lacks it (POST
// /api/hosts/{id}/network-mount), like "Turn on lighter stats" does for the
// cgroup mount.
import type { HostLoad } from './api'

/** The compose volume line the agent needs to see the host's network. */
export const NET_MOUNT = '/proc/1/net/dev:/host/proc/net/dev:ro'

/**
 * What the Network row shows: nothing (an agent too old to send network
 * figures, or none yet), the figures, or that the mount is missing.
 */
export function netState(load?: HostLoad): 'hidden' | 'figures' | 'needs-mount' {
  if (!load) return 'hidden'
  if (load.noNet) return 'needs-mount'
  return load.netRx === undefined ? 'hidden' : 'figures'
}

/** Whether to offer the one-click mount: admins, online hosts whose agent says it lacks it. */
export function offerNetMount(admin: boolean, online: boolean, load?: HostLoad): boolean {
  return admin && online && netState(load) === 'needs-mount'
}

/**
 * Whether the agent came back with the mount: a sample taken after the
 * request (so not the old agent's last one) that no longer says it's missing.
 */
export function netMountAdded(load: HostLoad | undefined, requestedAt: number): boolean {
  return !!load && !load.noNet && new Date(load.at).getTime() > requestedAt
}

/** What the update card says beside a host whose update also adds the mount. */
export const NET_MOUNT_ON_UPDATE = 'also adds a read-only network mount'

/** The update dialog's sentence about the network mount, or '' when no host in it gets one. */
export function netMountOnUpdateNote(hosts: { name: string; addsNetMount?: boolean }[]): string {
  const names = hosts.filter((h) => h.addsNetMount).map((h) => h.name)
  if (!names.length) return ''
  return (
    ` Also adds a read-only network mount (/proc/1/net/dev) for ${names.join(', ')}, in a compose.override.yml next to the agent's compose file, so the Hosts page can show network figures.` +
    " If the agent doesn't start with it, or that file is one TainerHub didn't write, the update goes ahead without it."
  )
}
