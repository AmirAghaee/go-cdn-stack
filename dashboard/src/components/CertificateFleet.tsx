import { useState, type FormEvent } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import type { CertificateFleet as Fleet } from '../types'
import { api } from '../lib/api'
import { Button, Field, inputClass } from './ui'

const labels = {
  queued: 'Queued', validating_dns: 'Verifying DNS', issued: 'Issued', failed: 'Issuance failed', paused: 'CDN route inactive',
}

export function CertificateFleet({ fleet }: { fleet: Fleet }) {
  const [hostname, setHostname] = useState('')
  const queries = useQueryClient()
  const request = useMutation({
    mutationFn: () => api.requestCertificate(hostname.trim()),
    onSuccess: async () => {
      setHostname('')
      await queries.invalidateQueries({ queryKey: ['certificate-fleet'] })
    },
  })
  function submit(e: FormEvent) {
    e.preventDefault()
    request.mutate()
  }
  return (
    <section className="space-y-4 rounded-2xl border border-slate-200 bg-white p-5">
      <h2 className="font-bold text-slate-900">Certificates</h2>
      <form className="space-y-3" onSubmit={submit}>
        <Field label="CDN hostname">
          <input required value={hostname} className={inputClass} onChange={(event) => setHostname(event.target.value)} />
        </Field>
        <Button disabled={request.isPending}>Get certificate</Button>
        {request.error && <p role="alert" className="text-sm text-red-700">{request.error.message}</p>}
      </form>
      <div className="space-y-2 text-sm text-slate-700">
        <h3 className="font-semibold">Registered edges</h3>
        {fleet.nodes.length === 0 && <p>No edges registered.</p>}
        <ul className="space-y-1">
          {fleet.nodes.map((node) => <li key={node.id}>
            {node.id}{node.public_ip && ` · ${node.public_ip}`}{node.region && ` · ${node.region}`} · {node.online ? 'Online' : 'Offline'} · Last seen {new Date(node.seen_at).toLocaleString()}
          </li>)}
        </ul>
      </div>
      <ul className="divide-y divide-slate-200">
        {fleet.certificates.map((certificate) => {
          const entries = Object.entries(certificate.edges)
          const active = entries.filter(([, state]) => state === 'active').length
          return <li className="space-y-2 py-3 text-sm text-slate-700" key={certificate.hostname}>
            <p className="font-semibold">{certificate.hostname} · {labels[certificate.status]} · {active} of {entries.length} edges active</p>
            {certificate.version && <p>Expires {new Date(certificate.expiry).toLocaleString()}</p>}
            <ul className="flex flex-wrap gap-3">{entries.map(([edge, state]) => <li key={edge}>{edge} · {state}</li>)}</ul>
            {certificate.message && <p role="alert" className="text-red-700">{certificate.message}</p>}
            {certificate.warning && <p role="alert" className="text-red-700">Certificate rotation needs attention before expiry.</p>}
          </li>
        })}
      </ul>
    </section>
  )
}
