export interface User {
  id: string
  email: string
  created_at: string
}

export interface CDN {
  id: string
  origin: string
  domain: string
  is_active: boolean
  cache_ttl: number
}

export interface CDNInput {
  origin: string
  domain: string
  is_active: boolean
  cache_ttl: number
}

export interface LoginResponse {
  token: string
  user: User
}

export interface MessageResponse {
  message: string
}

export interface NodeHealth {
  id: string
  service: string
  instance: string
  status: string
  timestamp: string
  version: string
}
export type DNSRecordType = 'A' | 'AAAA' | 'CNAME' | 'TXT'

export interface DNSRecordSet {
  owner: string
  type: DNSRecordType
  ttl: number
  values: string[] | null
  route?: string
}

export interface DNSZone {
  zone: string
  desired_revision: number
  served_revision: number
  pending_revision?: number
  served_serial: number
  can_rollback: boolean
  last_publication_error: string
  records: DNSRecordSet[]
  answers: (Omit<DNSRecordSet, 'type'> & { type: DNSRecordType | 'NS' })[]
}

export interface CertificateFleet {
  nodes: { id: string; online: boolean; seen_at: string; public_ip: string; region: string }[]
  certificates: {
    hostname: string
    status: 'queued' | 'validating_dns' | 'issued' | 'failed' | 'paused'
    version: string
    expiry: string
    warning: boolean
    edges: Record<string, 'pending' | 'active' | 'failed' | 'offline'>
    message: string
  }[]
}
