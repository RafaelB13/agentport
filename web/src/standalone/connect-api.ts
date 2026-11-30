// The connect screen's API (internal/standalone). Everything goes to the page's
// own server under its view token; nothing leaves this computer.
import { api } from '@/lib/api'
import type { ProfileEntry } from '@/lib/types'

export type Source = 'ssh_config' | 'vscode' | 'live' | 'putty' | 'history' | (string & {})

export interface Suggestion {
  id: string
  name: string
  destination: string
  user?: string
  host?: string
  port?: number
  identity_file?: string
  proxy_jump?: string
  sources: Source[]
  connected: boolean
  last_used?: string
  // setup_blocked says why Set up is not offered (needs_jump_host).
  setup_blocked?: string
  // profile is the saved profile that already uses this destination.
  profile?: string
  suggested_profile?: string
}

export interface SuggestionList {
  suggestions: Suggestion[]
  history_searched: boolean
}

export type Outcome =
  | 'installed'
  | 'key_works'
  | 'password'
  | 'key_rejected'
  | 'host_unknown'
  | 'host_changed'
  | 'unreachable'
  | 'timeout'
  | 'error'
  | (string & {})

export interface TestResult {
  outcome: Outcome
  version?: string
  message?: string
}

export type JobState = 'running' | 'waiting' | 'done' | 'failed' | (string & {})

export interface SetupJob {
  id: string
  destination: string
  profile: string
  state: JobState
  lines: string[]
  next: number
  version: number
  prompt?: string
  secret?: boolean
  url?: string
  error?: string
}

// Target names what to test or set up: a listed suggestion or a typed server.
export type Target = { id: string } | { destination: string }

export const connectApi = {
  suggestions: (history: boolean) =>
    api<SuggestionList>('GET', '/api/connect/suggestions' + (history ? '?history=1' : '')),
  test: (target: Target) => api<TestResult>('POST', '/api/connect/test', target),
  setup: (target: Target, profile: string) => api<SetupJob>('POST', '/api/connect/setup', { ...target, profile }),
  job: (id: string, after: number, version: number) =>
    api<SetupJob>('GET', `/api/connect/jobs/${encodeURIComponent(id)}?after=${after}&version=${version}`),
  answer: (id: string, body: { answer: string } | { cancel: true }) =>
    api<{ ok: boolean }>('POST', `/api/connect/jobs/${encodeURIComponent(id)}/answer`, body),
  profiles: () => api<{ profiles: ProfileEntry[] }>('GET', '/api/connect/profiles'),
  openProfile: (profile: string) => api<{ url: string }>('POST', '/api/connect/profiles/open', { profile }),
  status: () => api<{ mode: string; version: string }>('GET', '/api/status'),
}

// PROFILE_NAME is what the Companion accepts as a profile name.
export const PROFILE_NAME = /^[A-Za-z0-9_-]{1,64}$/

// address writes where a suggestion goes: user@host:port.
export function address(s: Pick<Suggestion, 'user' | 'host' | 'port'>): string {
  if (!s.host) return ''
  const host = s.host.includes(':') ? `[${s.host}]` : s.host
  return (s.user ? s.user + '@' : '') + host + (s.port && s.port !== 22 ? ':' + s.port : '')
}

// navigate opens another page of this computer: a Companion's panel.
export function navigate(url: string) {
  if (/^http:\/\/127\.0\.0\.1:\d+\//.test(url)) window.location.assign(url)
}
