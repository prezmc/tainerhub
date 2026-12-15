import { Server, UserRound } from 'lucide-react'
import { cx } from './ui'

/** A host filter for the Containers and Stacks pages ("" = every host). */
export function HostPicker({ hosts, value, onChange }: { hosts: readonly { id: string; name: string }[]; value: string; onChange: (id: string) => void }) {
  return (
    <label
      className={cx(
        'relative flex items-center gap-1.5 rounded-[2px] py-1.5 pl-2.5 pr-1 font-display text-[12px] font-semibold uppercase tracking-[0.08em] ring-1 ring-inset transition',
        value ? 'bg-lime-400/10 text-lime-200 ring-lime-400/40' : 'text-ink-100/75 ring-line hover:text-white hover:ring-lime-400/40',
      )}
    >
      <Server className="size-3.5 shrink-0" aria-hidden />
      <span className="sr-only">Host</span>
      <select
        value={value}
        onChange={(e) => onChange(e.target.value)}
        aria-label="Show containers on"
        className="max-w-40 cursor-pointer appearance-none truncate bg-transparent pr-4 uppercase outline-none [&>option]:bg-ink-900 [&>option]:normal-case [&>option]:text-white"
      >
        <option value="">All hosts</option>
        {[...hosts]
          .sort((a, b) => a.name.localeCompare(b.name))
          .map((h) => (
            <option key={h.id} value={h.id}>
              {h.name}
            </option>
          ))}
      </select>
      <span className="pointer-events-none absolute right-1.5 text-[9px] opacity-70" aria-hidden>
        ▼
      </span>
    </label>
  )
}

/** "Only mine": narrows a list to what the caller created. */
export function MineToggle({ on, onChange }: { on: boolean; onChange: (on: boolean) => void }) {
  return (
    <button
      onClick={() => onChange(!on)}
      aria-pressed={on}
      title={on ? 'Showing only what you created: show everything' : 'Show only what you created'}
      className={cx(
        'flex items-center gap-1.5 whitespace-nowrap rounded-[2px] px-3 py-1.5 font-display text-[12px] font-semibold uppercase tracking-[0.08em] transition',
        on ? 'bg-lime-400 text-ink-950' : 'text-ink-100/75 ring-1 ring-inset ring-line hover:text-white hover:ring-lime-400/40',
      )}
    >
      <UserRound className="size-3.5" aria-hidden />
      Only mine
    </button>
  )
}
