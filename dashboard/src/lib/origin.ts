export type OriginFields = {
  protocol: 'http' | 'https'
  host: string
  port: string
  path: string
}

export const emptyOrigin: OriginFields = { protocol: 'https', host: '', port: '', path: '' }

export function splitOrigin(value: string, existing = false): OriginFields | undefined {
  const parts = /^(https?):\/\/(\[[^\]]+\]|[^\s:/?#]+)(?::(\d+))?([^?#]*)([?#].*)?$/i.exec(value.trim())
  if (!parts || (parts[5] && !existing)) return

  const fields: OriginFields = {
    protocol: parts[1].toLowerCase() === 'http' ? 'http' : 'https',
    host: parts[2],
    port: parts[3] ?? '',
    path: parts[4] === '/' ? '' : parts[4],
  }
  if ('url' in buildOrigin(fields)) return fields
}

export function buildOrigin(fields: OriginFields): { url: string } | { error: string } {
  const host = fields.host.trim()
  const port = fields.port.trim()
  const path = fields.path.trim()
  const hostError = 'Enter a hostname or IP address, or paste a complete HTTP or HTTPS origin URL.'

  if (!host || /[\s/@?#\\%]/.test(host) || (host.includes(':') && !/^\[[^\]]+\]$/.test(host))) {
    return { error: hostError }
  }
  if (port && (!/^\d+$/.test(port) || Number(port) < 1 || Number(port) > 65535)) {
    return { error: 'Origin port must be a whole number from 1 to 65535.' }
  }
  if (path && (!path.startsWith('/') || /[?#\\]/.test(path) || /%(?![\da-f]{2})/i.test(path))) {
    return { error: 'Origin base path must start with / and contain valid path characters.' }
  }

  try {
    const address = new URL(`${fields.protocol}://${host}${port ? `:${port}` : ''}`)
    // Keep an explicit port and the supplied base path, including any escaped slashes.
    return { url: `${fields.protocol}://${address.hostname}${port ? `:${port}` : ''}${path}` }
  } catch {
    return { error: hostError }
  }
}
