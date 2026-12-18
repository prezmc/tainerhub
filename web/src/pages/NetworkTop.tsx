import { Link } from '@tanstack/react-router'
import { ArrowDownUp } from 'lucide-react'
import type { Host } from '../api'

/** "Which containers?": the host's containers, busiest network first. */
export function NetworkTopLink({ host, label = 'Which containers?' }: { host: Host; label?: string }) {
  return (
    <Link
      to="/containers"
      search={{ host: host.id, sort: 'network' }}
      className="inline-flex shrink-0 items-center gap-1 text-lime-300 hover:text-lime-200 hover:underline"
      title={`Show ${host.name}'s containers, busiest network first`}
    >
      <ArrowDownUp className="size-3" />
      {label}
    </Link>
  )
}
