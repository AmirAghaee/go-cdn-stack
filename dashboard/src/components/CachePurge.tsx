import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { api } from '../lib/api'
import type { CachePurgeOperation, CDN } from '../types'
import { Button, Field, inputClass, Modal } from './ui'

function PurgeHistory({ operations }: { operations: CachePurgeOperation[] }) {
  if (operations.length === 0) return <p className="text-sm text-slate-500">No recent purge operations.</p>

  return (
    <ul className="max-h-64 space-y-3 overflow-y-auto" aria-label="Recent purge operations">
      {operations.map((operation) => (
        <li key={operation.id} className="rounded-xl border border-slate-200 px-3 py-2">
          <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
            <code className="break-all text-sm text-slate-800">{operation.uri ?? operation.hostname}</code>
            <time className="text-xs text-slate-500" dateTime={operation.created_at}>
              {new Date(operation.created_at).toLocaleString()}
            </time>
          </div>
          <dl className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs">
            {operation.targets.map((target) => (
              <div key={target.edge_id} className="flex items-center gap-1">
                <dt className="font-medium text-slate-700">{target.edge_id}</dt>
                <dd className={
                  target.state === 'applied' ? 'text-emerald-700' :
                  target.state === 'failed' ? 'text-red-700' : 'text-slate-600'
                }>{target.state}</dd>
              </div>
            ))}
          </dl>
        </li>
      ))}
    </ul>
  )
}

export function CachePurge({ cdn, onClose }: { cdn: CDN, onClose: () => void }) {
  const [scope, setScope] = useState<'url' | 'hostname'>('url')
  const [url, setURL] = useState('')
  const [message, setMessage] = useState('')
  const client = useQueryClient()
  const queryKey = ['cache-purges', cdn.id]
  const history = useQuery({
    queryKey,
    queryFn: () => api.listCachePurges(cdn.id),
    refetchInterval: (query) => query.state.data?.some(({ targets }) =>
      targets.some(({ state }) => state === 'pending' || state === 'failed')) ? 3000 : false,
  })
  const purge = useMutation({
    mutationFn: () => api.createCachePurge(cdn.id, scope === 'url' ? { scope, url: url.trim() } : { scope }),
    onSuccess: (operation) => {
      client.setQueryData<CachePurgeOperation[]>(queryKey, (previous) =>
        [operation, ...(previous ?? []).filter(({ id }) => id !== operation.id)].slice(0, 50))
      setMessage('Purge queued.')
      void client.invalidateQueries({ queryKey })
    },
  })

  function submit(event: FormEvent) {
    event.preventDefault()
    setMessage('')
    purge.mutate()
  }

  return (
    <Modal title={`Purge cache for ${cdn.domain}`} onClose={onClose}>
      <div className="space-y-5 p-6">
        <form className="space-y-4" onSubmit={submit}>
          <Field label="Scope">
            <select className={inputClass} value={scope} onChange={(event) => {
              setScope(event.target.value === 'hostname' ? 'hostname' : 'url')
            }}>
              <option value="url">Exact URL</option>
              <option value="hostname">Entire hostname</option>
            </select>
          </Field>
          {scope === 'url' ? (
            <Field label="URL">
              <input className={inputClass} type="url" required maxLength={8192}
                value={url} placeholder={`https://${cdn.domain}/path`}
                onChange={(event) => setURL(event.target.value)} />
            </Field>
          ) : <p className="text-sm text-slate-600">All cached URLs for {cdn.domain} will be invalidated.</p>}
          <div className="flex items-center justify-between gap-3">
            <div className="text-sm" aria-live="polite">
              {purge.isError ? <span className="text-red-700">
                {purge.error.message}
              </span> : <span className="text-slate-600">{message}</span>}
            </div>
            <Button disabled={purge.isPending}>{purge.isPending ? 'Queuing…' : 'Queue purge'}</Button>
          </div>
        </form>
        <section className="space-y-3 border-t border-slate-100 pt-4">
          <h3 className="text-sm font-bold text-slate-800">Recent operations</h3>
          {history.isLoading && <p className="text-sm text-slate-500">Loading…</p>}
          {history.isError && <p role="alert" className="text-sm text-red-700">{history.error.message}</p>}
          {history.data && <PurgeHistory operations={history.data} />}
        </section>
      </div>
    </Modal>
  )
}
