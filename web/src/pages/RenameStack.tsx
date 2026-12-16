import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, Ban, Check, PencilLine } from 'lucide-react'
import { api, ApiError, errorText, size, type StackSummary } from '../api'
import { Button, ErrorNote, Input, Modal, useToast } from '../ui'
import { useOpenJob } from '../stacks'
import { useDebounced } from '../takeover'
import { renamedVolume, stackNameProblem, type RenameReport } from '../rename'

/**
 * Renames a stack: its compose project on the host, so its containers stop
 * and start again under the new name, and the volumes named after it are
 * copied to the new name first (see internal/api/rename.go).
 */
export function RenameStackDialog({ s, onClose }: { s: StackSummary; onClose: () => void }) {
  const [name, setName] = useState(s.name)
  const [ack, setAck] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const qc = useQueryClient()
  const toast = useToast()
  const openJob = useOpenJob()
  const typed = name.trim()
  const problem = stackNameProblem(typed, s.name)
  const settled = useDebounced(typed, 500)
  const check = useQuery({
    queryKey: ['rename-check', s.id, settled],
    queryFn: () => api<RenameReport>(`/api/stacks/${s.id}/rename?name=${encodeURIComponent(settled)}`),
    enabled: settled === typed && !problem,
    staleTime: 0,
    retry: false,
  })
  const rep = check.data?.newName === typed ? check.data : undefined
  const rename = useMutation({
    mutationFn: () => api<{ jobId: string }>(`/api/stacks/${s.id}/rename`, { method: 'POST', body: { name: typed } }),
    onSuccess: (res) => {
      qc.invalidateQueries({ queryKey: ['stacks'] })
      qc.invalidateQueries({ queryKey: ['stack', s.id] })
      toast('good', `Renaming ${s.name} to ${typed}`)
      openJob(res.jobId)
      onClose()
    },
    onError: (e) => {
      if (e instanceof ApiError && e.status === 409) check.refetch()
      setError(errorText(e))
    },
  })
  const ready = !problem && rep && rep.blockers.length === 0 && ack && !check.isFetching

  return (
    <Modal open onClose={onClose} title={`Rename ${s.name}`} wide>
      <form
        className="space-y-5 text-sm text-ink-100/80"
        onSubmit={(e) => {
          e.preventDefault()
          if (ready) rename.mutate()
        }}
      >
        <Input
          label="New name"
          value={name}
          autoFocus
          spellCheck={false}
          autoCapitalize="off"
          onChange={(e) => {
            setName(e.target.value.toLowerCase()) // compose allows no capitals
            setError(null)
          }}
          hint={problem && typed !== s.name ? problem : 'Lowercase letters, digits, - and _. It becomes the compose project name on ' + s.hostName + '.'}
        />

        {!problem && (
          <div className="space-y-3">
            <h3 className="text-xs font-semibold uppercase tracking-wide text-ink-100/50">What happens</h3>
            {!rep && check.isFetching && <p className="text-xs text-ink-100/50">Checking {s.hostName}…</p>}
            {check.isError && <ErrorNote error={errorText(check.error)} />}
            {rep && <RenameSteps rep={rep} />}
          </div>
        )}

        {rep && rep.blockers.length === 0 && (
          <label className="flex items-start gap-2.5 rounded-[3px] bg-white/[0.03] p-3 text-xs ring-1 ring-inset ring-white/[0.08]">
            <input type="checkbox" checked={ack} onChange={(e) => setAck(e.target.checked)} className="mt-0.5 accent-lime-400" />
            <span>
              I understand {s.name}'s containers stop and start again under the new name, so it's down for a short while
              {rep.copy.length > 0 ? ', longer the more data its volumes hold' : ''}.
            </span>
          </label>
        )}

        <ErrorNote error={error} />
        <div className="flex flex-wrap items-center justify-end gap-2">
          <Button variant="ghost" type="button" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" icon={PencilLine} disabled={!ready} loading={rename.isPending}>
            {typed && !problem ? `Rename to ${typed}` : 'Rename'}
          </Button>
        </div>
      </form>
    </Modal>
  )
}

function RenameSteps({ rep }: { rep: RenameReport }) {
  if (rep.blockers.length > 0)
    return (
      <ul className="space-y-1.5 rounded-[3px] bg-rose-500/10 p-3 text-xs text-rose-100 ring-1 ring-inset ring-rose-500/20">
        {rep.blockers.map((b) => (
          <li key={b} className="flex gap-2">
            <Ban className="mt-0.5 size-3.5 shrink-0" />
            {b}
          </li>
        ))}
      </ul>
    )
  return (
    <div className="space-y-3">
      <ol className="list-decimal space-y-1 pl-5 text-xs leading-relaxed">
        <li>
          Stop it on {rep.host}. <strong className="text-white">It's down from here</strong> until it starts under the new name.
        </li>
        <li>
          {rep.copy.length === 0 ? (
            'Nothing to copy: no volume is named after the stack.'
          ) : (
            <>
              Copy {rep.copy.map((c) => `${c.name} to ${renamedVolume(c.name, rep.name, rep.newName)}`).join(', ')}
              {rep.totalBytes > 0 && ` (${rep.sizeUnknown ? 'at least ' : ''}${size(rep.totalBytes)}${rep.diskFree ? `; ${size(rep.diskFree)} free` : ''})`}.
            </>
          )}
        </li>
        <li>Remove its old containers and network. The old volumes stay on {rep.host} as a backup until you delete them.</li>
        <li>
          Rename its folder to {rep.newName} (with any data kept there, such as <span className="mono">./data</span>) and start it as {rep.newName}.
        </li>
      </ol>
      <p className="flex items-center gap-1.5 text-xs text-ink-100/50">
        <Check className="size-3.5 text-lime-400" />
        If anything fails, the copies are removed and it starts again as {rep.name}.
      </p>
      {rep.kept.length > 0 && <p className="text-xs text-ink-100/60">Used as they are (external, or a fixed name): {rep.kept.join(', ')}.</p>}
      {rep.remade.length > 0 && <p className="text-xs text-ink-100/60">Created again with the same settings (their data lives elsewhere, such as NFS): {rep.remade.join(', ')}.</p>}
      {rep.warnings.length > 0 && (
        <ul className="space-y-1.5 rounded-[3px] bg-amber-500/10 p-3 text-xs text-amber-100 ring-1 ring-inset ring-amber-500/20">
          {rep.warnings.map((w) => (
            <li key={w} className="flex gap-2">
              <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
              {w}
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
