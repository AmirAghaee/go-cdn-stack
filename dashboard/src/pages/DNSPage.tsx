import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { AlertCircle, Network, Plus } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { Button, EmptyState, Field, inputClass, LoadingRows, Modal } from '../components/ui'
import { CertificateFleet } from '../components/CertificateFleet'
import { api } from '../lib/api'
import { useToast } from '../lib/toast-context'
import type { DNSRecordSet, DNSRecordType, DNSZone } from '../types'

const queryKey = ['dns-zone'] as const
const recordTypes: DNSRecordType[] = ['A', 'AAAA', 'CNAME', 'TXT']

function RecordForm({ initial, save, close, busy }: {
  initial?: DNSRecordSet
  save: (record: DNSRecordSet) => void
  close: () => void
  busy: boolean
}) {
  const [owner, setOwner] = useState(initial?.owner ?? '')
  const [type, setType] = useState<DNSRecordType>(initial?.type ?? 'A')
  const [ttl, setTTL] = useState(initial?.ttl ?? 60)
  const [proxied, setProxied] = useState(Boolean(initial?.route))
  const [route, setRoute] = useState(initial?.route ?? '')
  const [values, setValues] = useState(initial?.values?.join('\n') ?? '')
  function submit(event: FormEvent) {
    event.preventDefault()
    const isProxy = type === 'A' && proxied
    save({ owner, type, ttl, values: isProxy ? [] : values.split('\n'), route: isProxy ? route : undefined })
  }
  return (
    <form onSubmit={submit}>
      <div className="space-y-4 p-6">
        <Field label="Owner"><input className={inputClass} required autoFocus value={owner} onChange={(e) => setOwner(e.target.value)} placeholder="app.cdn.test or @" /></Field>
        <div className="grid grid-cols-2 gap-3">
          <Field label="Type"><select className={inputClass} value={type} onChange={(e) => { setType(e.target.value as DNSRecordType); setProxied(false) }}>
            {recordTypes.map((option) => <option key={option}>{option}</option>)}
          </select></Field>
          <Field label="TTL (seconds)"><input className={inputClass} type="number" required min="30" max="86400" value={ttl} onChange={(e) => setTTL(e.target.valueAsNumber)} /></Field>
        </div>
        {type === 'A' && <Field label="Mode"><select className={inputClass} value={proxied ? 'proxied' : 'dns'} onChange={(e) => setProxied(e.target.value === 'proxied')}>
          <option value="dns">DNS only</option><option value="proxied">Proxied</option>
        </select></Field>}
        {type === 'A' && proxied
          ? <Field label="CDN hostname"><input className={inputClass} required value={route} onChange={(e) => setRoute(e.target.value)} placeholder="app.cdn.test" /></Field>
          : <Field label="Values (one per line)"><textarea className={`${inputClass} h-24 py-2`} required={type !== 'TXT'} value={values} onChange={(e) => setValues(e.target.value)} /></Field>}
      </div>
      <div className="flex justify-end gap-2 border-t border-slate-100 p-5">
        <Button type="button" variant="secondary" onClick={close}>Cancel</Button>
        <Button disabled={busy}>Save draft</Button>
      </div>
    </form>
  )
}

export function DNSPage() {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [editing, setEditing] = useState<{ zone: DNSZone; index: number } | null>(null)
  const [confirmation, setConfirmation] = useState<{ zone: DNSZone; action: 'rollback' | 'remove'; index?: number } | null>(null)
  const zoneQuery = useQuery({ queryKey, queryFn: api.getDNSZone, refetchInterval: (query) => query.state.data?.pending_revision ? 3000 : false })
  const fleetQuery = useQuery({
    queryKey: ['certificate-fleet'], queryFn: api.getCertificates, retry: false,
    enabled: Boolean(zoneQuery.data), refetchInterval: (query) => query.state.data ? 5000 : false,
  })
  const mutation = useMutation({
    mutationFn: async (operation: { action: 'edit' | 'publish' | 'rollback'; revision: number; records?: DNSRecordSet[] }) => {
      if (operation.action === 'edit') {
        await api.editDNSZone(operation.revision, operation.records ?? [])
        return 'DNS draft saved.'
      }
      const result = await (operation.action === 'publish' ? api.publishDNSZone(operation.revision) : api.rollbackDNSZone(operation.revision))
      return result?.status === 'pending' ? 'Publication is pending verification.' : 'DNS revision published.'
    },
    onSuccess: (message) => { notify(message); setEditing(null); setConfirmation(null) },
    onError: (error) => notify(error.message, 'error'),
    onSettled: async () => { await queryClient.invalidateQueries({ queryKey }) },
  })
  if (zoneQuery.isPending) return <LoadingRows />
  if (!zoneQuery.data) return <EmptyState icon={<Network size={20} />} title="DNS zone unavailable" description="Check the control panel’s PowerDNS configuration." />
  const zone = zoneQuery.data
  const busy = mutation.isPending

  return (
    <div className="space-y-5">
      <section className="rounded-2xl border border-slate-200 bg-white p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="text-lg font-bold text-slate-900">{zone.zone}</h2>
          <div className="flex flex-wrap gap-2">
            <Button variant="secondary" onClick={() => zoneQuery.refetch()} disabled={zoneQuery.isFetching}>Refresh</Button>
            <Button variant="secondary" onClick={() => setConfirmation({ zone, action: 'rollback' })} disabled={busy || !zone.can_rollback}>Roll back</Button>
            <Button onClick={() => mutation.mutate({ action: 'publish', revision: zone.desired_revision })} disabled={busy || zone.desired_revision === zone.served_revision || Boolean(zone.pending_revision)}>Publish revision</Button>
          </div>
        </div>
        <dl className="mt-4 flex flex-wrap gap-x-8 gap-y-2 text-sm text-slate-700">
          <div><dt>Desired revision</dt><dd className="font-semibold">{zone.desired_revision}</dd></div>
          <div><dt>Served revision</dt><dd className="font-semibold">{zone.served_revision}</dd></div>
          <div><dt>Served SOA serial</dt><dd className="font-semibold">{zone.served_serial || 'Awaiting confirmation'}</dd></div>
          {zone.pending_revision && <div><dt>Pending revision</dt><dd className="font-semibold">{zone.pending_revision}</dd></div>}
        </dl>
        {zone.last_publication_error && <p role="alert" className="mt-4 flex gap-2 text-sm text-red-700"><AlertCircle size={16} />{zone.last_publication_error}</p>}
      </section>
      <section className="rounded-2xl border border-slate-200 bg-white p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="font-bold text-slate-900">Draft record sets</h2>
          <Button onClick={() => setEditing({ zone, index: -1 })} disabled={busy}><Plus size={16} />Add record set</Button>
        </div>
        <div className="mt-3 overflow-x-auto">
          <table className="w-full min-w-[640px] text-left text-sm text-slate-700">
            <thead className="border-b border-slate-200"><tr>{['Owner', 'Type', 'TTL', 'Mode', 'Values or CDN hostname', 'Actions'].map((label) => <th key={label} className="p-2">{label}</th>)}</tr></thead>
            <tbody>{zone.records.map((record, index) => <tr key={`${record.owner} ${record.type}`} className="border-b border-slate-100">
              <td className="p-2 font-semibold">{record.owner}</td><td className="p-2">{record.type}</td><td className="p-2">{record.ttl}</td>
              <td className="p-2">{record.route ? 'Proxied' : 'DNS only'}</td><td className="p-2 break-all">{record.route ?? record.values?.join(', ')}</td>
              <td className="whitespace-nowrap p-2"><Button variant="ghost" onClick={() => setEditing({ zone, index })}>Edit</Button><Button variant="ghost" onClick={() => setConfirmation({ zone, action: 'remove', index })}>Remove</Button></td>
            </tr>)}</tbody>
          </table>
          {zone.records.length === 0 && <p className="p-2 text-sm text-slate-500">No custom record sets.</p>}
        </div>
      </section>
      <section className="rounded-2xl border border-slate-200 bg-white p-5">
        <h2 className="font-bold text-slate-900">Effective draft answers</h2>
        <ul className="mt-3 space-y-2 font-mono text-sm text-slate-700">
          {zone.answers.map((answer) => <li key={`${answer.owner} ${answer.type}`} className="break-all">{answer.owner} {answer.ttl} {answer.type} {answer.values?.join(' · ')}</li>)}
        </ul>
      </section>
      {fleetQuery.data && <CertificateFleet fleet={fleetQuery.data} />}
      {editing && <Modal title={editing.index < 0 ? 'Add record set' : 'Edit record set'} onClose={() => setEditing(null)}>
        <RecordForm initial={editing.zone.records[editing.index]} close={() => setEditing(null)} busy={busy} save={(record) => {
          const records = [...editing.zone.records]
          if (editing.index < 0) records.push(record)
          else records[editing.index] = record
          mutation.mutate({ action: 'edit', revision: editing.zone.desired_revision, records })
        }} />
      </Modal>}
      {confirmation && <Modal title={confirmation.action === 'rollback' ? 'Publish previous DNS revision?' : 'Remove this record set from the draft?'} onClose={() => setConfirmation(null)}>
        <div className="flex justify-end gap-2 p-5">
          <Button variant="secondary" onClick={() => setConfirmation(null)}>Cancel</Button>
          <Button disabled={busy} onClick={() => mutation.mutate(confirmation.action === 'rollback'
            ? { action: 'rollback', revision: confirmation.zone.desired_revision }
            : { action: 'edit', revision: confirmation.zone.desired_revision, records: confirmation.zone.records.filter((_, index) => index !== confirmation.index) })}>Confirm</Button>
        </div>
      </Modal>}
    </div>
  )
}
