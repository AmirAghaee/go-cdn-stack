import assert from 'node:assert/strict'
import test from 'node:test'
import { buildOrigin, emptyOrigin, splitOrigin } from '../src/lib/origin.ts'

test('defaults to HTTPS and leaves the default port implicit for either protocol', () => {
  const fields = { ...emptyOrigin, host: 'origin.example.com' }
  assert.deepEqual(buildOrigin(fields), { url: 'https://origin.example.com' })
  assert.deepEqual(buildOrigin({ ...fields, protocol: 'http' }), { url: 'http://origin.example.com' })
})

test('splits a pasted origin and keeps raw path escaping and the explicit port', () => {
  const url = 'http://origin.example.com:8081/assets%2Fimages'
  const fields = splitOrigin(url)
  assert.deepEqual(fields, { protocol: 'http', host: 'origin.example.com', port: '8081', path: '/assets%2Fimages' })
  assert.deepEqual(buildOrigin(fields), { url })
  assert.equal(splitOrigin('https://origin.example.com:443').port, '443')
})

test('accepts a bracketed IPv6 origin with a custom HTTPS port', () => {
  const url = 'https://[2001:db8::1]:8443/assets'
  assert.deepEqual(buildOrigin(splitOrigin(url)), { url })
})

test('rejects invalid addresses, ports, paths and unsupported pasted protocols', () => {
  const fields = { ...emptyOrigin, host: 'origin.example.com' }
  for (const port of ['0', '65536', '1.5', 'https']) {
    assert.ok('error' in buildOrigin({ ...fields, port }))
  }
  assert.ok('error' in buildOrigin({ ...fields, host: 'origin.example.com:8081' }))
  assert.ok('error' in buildOrigin({ ...fields, path: 'assets' }))
  assert.equal(splitOrigin('ftp://origin.example.com'), undefined)
  assert.equal(splitOrigin('https://origin.example.com/assets?version=1'), undefined)
  assert.equal(splitOrigin('https://origin.example.com/assets?version=1', true).path, '/assets')
})
