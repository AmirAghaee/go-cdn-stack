import { Field, inputClass } from './ui'
import type { CacheMode } from '../types'
import type { CachePolicyInput } from '../lib/cachePolicy'

export function CachePolicyFields({ value, onChange }: { value: CachePolicyInput; onChange: (value: CachePolicyInput) => void }) {
  return (
    <fieldset className="space-y-3 rounded-xl border border-slate-200 px-4 pb-4">
      <legend className="px-1 text-sm font-semibold text-slate-800">Cache filters</legend>
      <p className="text-xs text-slate-500">A response must meet every filter you enter. Leave these fields blank to use the default cache policy.</p>
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Request path">
          <input className={inputClass} value={value.path} onChange={(event) => onChange({ ...value, path: event.target.value })} placeholder="/media/*" autoCapitalize="none" spellCheck={false} />
        </Field>
        <Field label="Origin Content-Type">
          <input className={inputClass} value={value.contentType} onChange={(event) => onChange({ ...value, contentType: event.target.value })} placeholder="image/*" autoCapitalize="none" spellCheck={false} />
        </Field>
      </div>
      <Field label="File extensions (comma separated)">
        <input className={inputClass} value={value.extensions} onChange={(event) => onChange({ ...value, extensions: event.target.value })} placeholder=".jpg, .jpeg" autoCapitalize="none" spellCheck={false} />
      </Field>
    </fieldset>
  )
}

export function CacheModeField({ value, onChange }: { value: CacheMode; onChange: (mode: CacheMode) => void }) {
  return (
    <Field label="Cache mode">
      <select className={inputClass} value={value} onChange={(event) => onChange(event.target.value as CacheMode)}>
        <option value="proxy_only">Proxy only</option>
        <option value="standard">Standard cache</option>
        <option value="selective">Selective cache</option>
      </select>
    </Field>
  )
}
