import { CacheModeField, CachePolicyFields } from '../components/CachePolicyFields'
import { cachePolicyFromInput, cachePolicyInput, initialCacheMode } from '../lib/cachePolicy'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { AlertCircle, ArrowLeft, ChevronRight, Cloud, Globe2, Network, Plus, Trash2 } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { Button, EmptyState, Field, inputClass, LoadingRows, Modal } from '../components/ui'
import { CertificateFleet } from '../components/CertificateFleet'
import { api } from '../lib/api'
import { useToast } from '../lib/toast-context'
import type { CacheMode, DNSDomain, DNSRecordSet, DNSRecordType, DNSZone } from '../types'

const domainsKey = ['dns-domains'] as const
const recordTypes: DNSRecordType[] = ['A', 'AAAA', 'CNAME', 'TXT', 'MX']
const proxyLabels = {
  draft: 'Proxy draft', preparing: 'Preparing proxy', active: 'Proxied', unavailable: 'Edge unavailable',
}

function withoutDot(name: string) {
  return name.replace(/\.$/, '')
}

function RecordForm({ initial, save, close, busy, canPublish, enableProxy }: {
  initial?: DNSRecordSet
  save: (record: DNSRecordSet, publish: boolean) => void
  close: () => void
  busy: boolean
  canPublish: boolean
  enableProxy?: boolean
}) {
  const [mode, setMode] = useState(() => initialCacheMode(initial?.proxy ?? { cache_ttl: 0 }))
  const [cachePolicy, setCachePolicy] = useState(() => cachePolicyInput(initial?.proxy?.cache_policy))
  const [owner, setOwner] = useState(initial?.owner ?? '')
  const [type, setType] = useState<DNSRecordType>(initial?.type ?? 'A')
  const [ttl, setTTL] = useState(initial?.ttl ?? 60)
  const [proxied, setProxied] = useState(Boolean(initial?.route || enableProxy))
  const [origin, setOrigin] = useState(initial?.proxy?.origin ?? '')
  const [cacheTTL, setCacheTTL] = useState(initial?.proxy?.cache_ttl ?? 0)
  const [values, setValues] = useState(initial?.values?.join('\n') ?? '')
  const isProxy = type === 'A' && proxied
  const hasLegacyRoute = Boolean(initial?.route && !initial.proxy && initial.owner === owner)

  function changeMode(value: CacheMode) {
    setMode(value)
    if (value !== 'proxy_only' && cacheTTL === 0) setCacheTTL(60)
  }

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const submitter = (event.nativeEvent as SubmitEvent).submitter
    const publish = submitter?.getAttribute('value') === 'publish'
    const lines = values.split('\n')
    const entries = type === 'TXT' ? lines : lines.map((value) => value.trim()).filter(Boolean)
    const record: DNSRecordSet = { owner, type, ttl, values: entries }
    if (isProxy && origin.trim()) {
      record.proxy = { origin: origin.trim(), cache_ttl: cacheTTL, cache_mode: mode, cache_policy: mode === 'selective' ? cachePolicyFromInput(cachePolicy) : undefined }
    } else if (isProxy) {
      record.route = initial?.route
      record.values = []
    }
    save(record, publish)
  }

  return (
    <form onSubmit={submit}>
      <div className="space-y-4 p-6">
        <Field label="Name"><input className={inputClass} required autoFocus value={owner} onChange={(e) => setOwner(e.target.value)} placeholder="www or @" /></Field>
        <div className="grid grid-cols-2 gap-3">
          <Field label="Type"><select className={inputClass} value={type} onChange={(e) => { setType(e.target.value as DNSRecordType); setProxied(false) }}>
            {recordTypes.map((option) => <option key={option}>{option}</option>)}
          </select></Field>
          <Field label="DNS TTL (seconds)"><input className={inputClass} type="number" required min="30" max="86400" value={ttl} onChange={(e) => setTTL(e.target.valueAsNumber)} /></Field>
        </div>
        {type === 'A' && <label className="flex items-center justify-between gap-4 rounded-xl border border-slate-200 px-4 py-3">
          <span>
            <span className="flex items-center gap-2 text-sm font-semibold text-slate-900"><Cloud size={18} aria-hidden="true" /> Proxy through CDN</span>
            <span className="mt-1 block text-xs text-slate-500">Serve this hostname from your Edge nodes.</span>
          </span>
          <input type="checkbox" role="switch" checked={proxied} onChange={(e) => setProxied(e.target.checked)}
            className="h-5 w-5 shrink-0 accent-red-600" />
        </label>}
        {isProxy && <>
          <Field label="Origin URL">
            <input className={inputClass} type="url" required={!hasLegacyRoute} placeholder="https://origin.example.com" value={origin} onChange={(e) => setOrigin(e.target.value)} />
          </Field>
          {hasLegacyRoute && !origin && <p className="text-xs text-slate-500">Enter an origin to manage this route from the DNS record.</p>}
          <CacheModeField value={mode} onChange={changeMode} />
          {mode !== 'proxy_only' && <Field label="Cache TTL (seconds)">
            <input className={inputClass} type="number" required min="1" step="1" value={cacheTTL} onChange={(e) => setCacheTTL(e.target.valueAsNumber)} />
          </Field>}
          {mode === 'selective' && <CachePolicyFields value={cachePolicy} onChange={setCachePolicy} />}
        </>}
        {(!isProxy || !hasLegacyRoute || origin) && <Field label={isProxy ? 'DNS-only IPv4 addresses (optional)' : 'Values (one per line)'}>
          <textarea className={`${inputClass} h-20 py-2`} required={!isProxy && type !== 'TXT'} value={values} onChange={(e) => setValues(e.target.value)}
            placeholder={type === 'MX' ? '10 mail.example.com.' : undefined} />
          {isProxy && <span className="mt-1 block text-xs font-normal text-slate-500">Saved for when you switch back to DNS only.</span>}
        </Field>}
      </div>
      <div className="flex flex-wrap justify-end gap-2 border-t border-slate-100 p-5">
        <Button type="button" variant="ghost" onClick={close}>Cancel</Button>
        <Button type="submit" variant={canPublish ? 'secondary' : 'primary'} disabled={busy}>Save draft</Button>
        {canPublish && <Button type="submit" value="publish" disabled={busy}>{isProxy ? 'Save and enable proxy' : 'Save and publish'}</Button>}
      </div>
    </form>
  )
}

export function DNSPage() {
  const [params, setParams] = useSearchParams()
  const [adding, setAdding] = useState(false)
  const [name, setName] = useState('')
  const domains = useQuery({
    queryKey: domainsKey, queryFn: api.listDNSDomains,
    refetchInterval: (query) => query.state.data?.some((domain) => domain.deleting) ? 3000 : false,
  })
  const client = useQueryClient()
  const create = useMutation({
    mutationFn: () => api.createDNSDomain(name.trim()),
    onSuccess: async (domain) => {
      await client.invalidateQueries({ queryKey: domainsKey })
      setAdding(false)
      setName('')
      setParams({ zone: withoutDot(domain.zone) })
    },
  })
  const selected = params.get('zone')
  const domain = domains.data?.find((item) => withoutDot(item.zone) === selected)
  if (domains.isPending) return <LoadingRows />
  if (!domains.data) return <EmptyState icon={<Network size={20} />} title="DNS unavailable" description="Check the control panel’s PowerDNS configuration." />
  if (domain) return <DomainRecords key={domain.zone} domain={domain} onDeleted={() => setParams({}, { replace: true })} />

  return (
    <div className="space-y-5">
      <div className="flex justify-end">
        <Button onClick={() => { create.reset(); setAdding(true) }}><Plus size={17} />Add domain</Button>
      </div>
      <div className="overflow-hidden rounded-2xl border border-slate-200 bg-white shadow-sm">
        {domains.data.map((item) => <Link key={item.zone} to={`?zone=${encodeURIComponent(withoutDot(item.zone))}`}
          className="flex items-center gap-4 border-b border-slate-100 p-4 last:border-b-0 hover:bg-slate-50 sm:p-5">
          <Globe2 aria-hidden="true" className="shrink-0 text-slate-400" size={20} />
          <span className="min-w-0 flex-1">
            <span className="block break-words font-semibold text-slate-900">{withoutDot(item.zone)}</span>
            <span className="block break-words text-sm text-slate-500">{item.deleting ? 'Deleting…' : item.nameservers.map(withoutDot).join(' · ')}</span>
          </span>
          <ChevronRight className="shrink-0 text-slate-400" aria-hidden="true" size={18} />
        </Link>)}
      </div>
      {adding && <Modal title="Add domain" onClose={() => setAdding(false)}>
        <form onSubmit={(event) => { event.preventDefault(); create.mutate() }}>
          <div className="space-y-3 p-6">
            <Field label="Domain name"><input className={inputClass} autoFocus required value={name} onChange={(event) => setName(event.target.value)} placeholder="example.com" /></Field>
            {create.error && <p role="alert" className="text-sm text-red-700">{create.error.message}</p>}
          </div>
          <div className="flex justify-end gap-2 border-t border-slate-100 p-5">
            <Button type="button" variant="secondary" onClick={() => setAdding(false)}>Cancel</Button>
            <Button disabled={create.isPending}>Add domain</Button>
          </div>
        </form>
      </Modal>}
    </div>
  )
}

function DomainRecords({ domain, onDeleted }: { domain: DNSDomain; onDeleted: () => void }) {
  const queryClient = useQueryClient()
  const { notify } = useToast()
  const [editing, setEditing] = useState<{ zone: DNSZone; index: number; enableProxy?: boolean } | null>(null)
  const [confirmation, setConfirmation] = useState<{ zone: DNSZone; action: 'rollback' | 'remove'; index?: number } | null>(null)
  const [confirmDelete, setConfirmDelete] = useState(false)
  const queryKey = ['dns-zone', domain.zone] as const
  const zoneQuery = useQuery({
    queryKey, queryFn: () => api.getDNSZone(domain.zone),
    enabled: !domain.deleting,
    refetchInterval: (query) => query.state.data?.pending_revision || query.state.data?.preparing ? 3000 : 15000,
  })
  const deletion = useMutation({
    mutationFn: () => api.deleteDNSDomain(domain.zone),
    onSuccess: async (result) => {
      setConfirmDelete(false)
      if (result?.status === 'deleting') {
        notify('Deletion is pending. The panel will retry.')
      } else {
        queryClient.removeQueries({ queryKey, exact: true })
        notify('Domain deleted.')
        onDeleted()
      }
      await queryClient.invalidateQueries({ queryKey: domainsKey })
    },
  })
  const fleetQuery = useQuery({
    queryKey: ['certificate-fleet'], queryFn: api.getCertificates, retry: false,
    enabled: Boolean(zoneQuery.data), refetchInterval: (query) => query.state.data ? 5000 : false,
  })
  const mutation = useMutation({
    mutationFn: async (operation: { action: 'edit' | 'publish' | 'rollback'; revision: number; records?: DNSRecordSet[]; publish?: boolean }) => {
      const result = await (operation.action === 'edit'
        ? api.editDNSZone(domain.zone, operation.revision, operation.records ?? [], Boolean(operation.publish))
        : operation.action === 'publish'
          ? api.publishDNSZone(domain.zone, operation.revision)
          : api.rollbackDNSZone(domain.zone, operation.revision))
      if (result?.status === 'preparing') return 'Preparing CDN routes and certificates.'
      if (result?.status === 'pending') return 'Publication is pending verification.'
      if (operation.action === 'edit' && !operation.publish) return 'DNS draft saved.'
      return 'DNS revision published.'
    },
    onSuccess: (message) => { notify(message); setEditing(null); setConfirmation(null) },
    onError: (error) => notify(error.message, 'error'),
    onSettled: async () => { await queryClient.invalidateQueries({ queryKey }) },
  })
  const back = <Link to="/dns" className="inline-flex items-center gap-2 text-sm font-semibold text-slate-600 hover:text-slate-900"><ArrowLeft size={16} />Domains</Link>
  const hostname = withoutDot(domain.zone)
  const deleteControls = <>
    <Button variant="danger" disabled={domain.deleting || deletion.isPending} onClick={() => { deletion.reset(); setConfirmDelete(true) }}>
      <Trash2 size={16} aria-hidden="true" />Delete domain
    </Button>
    {confirmDelete && <Modal title={`Delete ${hostname}?`} description="This permanently removes the domain’s DNS zone and all of its records."
      onClose={() => { if (!deletion.isPending) setConfirmDelete(false) }}>
      {deletion.error && <p role="alert" className="px-6 pt-5 text-sm text-red-700">{deletion.error.message}</p>}
      <div className="flex justify-end gap-2 p-5">
        <Button variant="secondary" disabled={deletion.isPending} onClick={() => setConfirmDelete(false)}>Cancel</Button>
        <Button variant="danger" disabled={deletion.isPending} onClick={() => deletion.mutate()}>{deletion.isPending ? 'Deleting…' : 'Delete domain'}</Button>
      </div>
    </Modal>}
  </>
  if (domain.deleting) return <div className="space-y-4">{back}<EmptyState icon={<Trash2 size={20} />} title={`Deleting ${hostname}`} description="The panel will retry until the DNS zone has been removed." /></div>
  if (zoneQuery.isPending) return <div className="space-y-4">{back}<LoadingRows /></div>
  if (!zoneQuery.data) return <div className="space-y-4">{back}<EmptyState icon={<Network size={20} />} title="DNS zone unavailable" description="Refresh the page to try again." />{deleteControls}</div>
  const zone = zoneQuery.data
  const busy = mutation.isPending
  const publishing = Boolean(zone.pending_revision)
  const clean = zone.desired_revision === zone.served_revision
  const fleet = fleetQuery.data
  const certificates = fleet?.certificates.filter((certificate) => certificate.hostname === hostname || certificate.hostname.endsWith('.' + hostname))

  return (
    <div className="space-y-5">
      {back}
      <section className="rounded-2xl border border-slate-200 bg-white p-5">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0">
            <h2 className="break-words text-lg font-bold text-slate-900">{hostname}</h2>
            <p className="mt-1 text-sm text-slate-600">Publish your existing DNS records before setting these nameservers at your registrar.</p>
            <ul className="mt-1 flex flex-wrap gap-x-3 break-all font-mono text-sm text-slate-700">
              {domain.nameservers.map((nameserver) => <li key={nameserver}>{withoutDot(nameserver)}</li>)}
            </ul>
          </div>
          <div className="flex flex-wrap gap-2">
            <Button variant="secondary" onClick={() => setConfirmation({ zone, action: 'rollback' })} disabled={busy || !zone.can_rollback}>Roll back</Button>
            <Button onClick={() => mutation.mutate({ action: 'publish', revision: zone.desired_revision })} disabled={busy || clean || publishing || zone.preparing}>Publish revision</Button>
            {deleteControls}
          </div>
        </div>
        <p className="mt-4 text-sm text-slate-600" role="status">{publishing ? 'Verifying PowerDNS publication' : zone.preparing ? 'Waiting for Proxy readiness. DNS still serves the published revision.' : clean ? 'All changes published' : 'Unpublished DNS changes'} · Published revision {zone.served_revision}</p>
        {zone.last_publication_error && <p role={zone.preparing ? 'status' : 'alert'} className="mt-2 flex items-center gap-2 text-sm text-slate-700"><AlertCircle className="shrink-0" size={16} />{zone.last_publication_error}</p>}
      </section>
      <section className="rounded-2xl border border-slate-200 bg-white p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h2 className="font-bold text-slate-900">DNS records</h2>
          <Button onClick={() => setEditing({ zone, index: -1 })} disabled={busy || publishing}><Plus size={16} />Add record</Button>
        </div>
        <div className="mt-3 overflow-x-auto">
          <table className="w-full min-w-[640px] text-left text-sm text-slate-700">
            <thead className="border-b border-slate-200"><tr>{['Name', 'Type', 'TTL', 'Status', 'Value or Origin', 'Actions'].map((label) => <th key={label} className="p-2">{label}</th>)}</tr></thead>
            <tbody>{zone.records.map((record, index) => <tr key={`${record.owner} ${record.type}`} className="border-b border-slate-100 last:border-b-0">
              <td className="p-2 font-semibold">{withoutDot(record.owner)}</td><td className="p-2">{record.type}</td><td className="p-2">{record.ttl}</td>
              <td className="p-2">{record.proxy_status ? proxyLabels[record.proxy_status] : 'DNS only'}</td>
              <td className="max-w-72 break-all p-2">{record.proxy?.origin ?? record.route ?? record.values?.join(', ')}
                {record.proxy && <span className="block text-xs text-slate-500">{initialCacheMode(record.proxy) === 'proxy_only' || record.proxy.cache_ttl === 0 ? 'Proxy only' : `Cache TTL ${record.proxy.cache_ttl}s`}</span>}
              </td>
              <td className="whitespace-nowrap p-2">
                {record.type === 'A' && !record.route && <Button variant="ghost" disabled={publishing}
                  onClick={() => setEditing({ zone, index, enableProxy: true })}><Cloud size={16} aria-hidden="true" />Enable proxy</Button>}
                <Button variant="ghost" disabled={publishing} onClick={() => setEditing({ zone, index })}>Edit</Button>
                <Button variant="ghost" disabled={publishing} onClick={() => setConfirmation({ zone, action: 'remove', index })}>Remove</Button>
              </td>
            </tr>)}</tbody>
          </table>
          {zone.records.length === 0 && <p className="p-2 text-sm text-slate-500">No records yet.</p>}
        </div>
      </section>
      <details className="rounded-2xl border border-slate-200 bg-white p-5">
        <summary className="cursor-pointer font-semibold text-slate-900">Effective draft answers</summary>
        <ul className="mt-3 space-y-2 break-all font-mono text-sm text-slate-700">
          {zone.answers.map((answer) => <li key={`${answer.owner} ${answer.type}`}>{answer.owner} {answer.ttl} {answer.type} {answer.values?.join(' · ')}</li>)}
        </ul>
      </details>
      {fleet && certificates && <CertificateFleet fleet={{ ...fleet, certificates }} />}
      {editing && <Modal title={editing.enableProxy ? 'Enable proxy' : editing.index < 0 ? 'Add record' : 'Edit record'} onClose={() => setEditing(null)}>
        <RecordForm initial={editing.zone.records[editing.index]} enableProxy={editing.enableProxy} canPublish={editing.zone.desired_revision === editing.zone.served_revision} close={() => setEditing(null)} busy={busy} save={(record, publish) => {
          const records = [...editing.zone.records]
          if (editing.index < 0) records.push(record)
          else records[editing.index] = record
          mutation.mutate({ action: 'edit', revision: editing.zone.desired_revision, records, publish })
        }} />
      </Modal>}
      {confirmation && <Modal title={confirmation.action === 'rollback' ? 'Publish previous DNS revision?' : 'Remove this record from the draft?'} onClose={() => setConfirmation(null)}>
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
