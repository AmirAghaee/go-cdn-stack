import type { CacheMode, CachePolicy } from '../types'

export type CachePolicyInput = { path: string; contentType: string; extensions: string }

export function cachePolicyInput(policy?: CachePolicy): CachePolicyInput {
  return {
    path: policy?.path ?? '',
    contentType: policy?.content_type ?? '',
    extensions: policy?.extensions?.join(', ') ?? '',
  }
}

export function cachePolicyFromInput(input: CachePolicyInput): CachePolicy {
  return {
    path: input.path.trim(),
    content_type: input.contentType.trim(),
    extensions: input.extensions.split(',').map(extension => extension.trim()).filter(Boolean),
  }
}

export function initialCacheMode(config: { cache_mode?: CacheMode; cache_ttl: number; cache_policy?: CachePolicy }): CacheMode {
  if (config.cache_mode) return config.cache_mode
  if (config.cache_ttl === 0) return 'proxy_only'
  const policy = config.cache_policy
  return policy?.path || policy?.content_type || policy?.extensions?.length ? 'selective' : 'standard'
}
