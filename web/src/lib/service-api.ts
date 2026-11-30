import { api, BASE } from './api'
import { isContainer } from './service'
import type { DetectedPort } from './types'

// The panel's service routes (internal/companion/service.go): logs, follow,
// what serves a port, and restart. They take only numbers and a hex
// container id; the server resolves the port itself (agentport svc).

export type ServiceKind = 'container' | 'systemd' | 'process' | (string & {})

// ServiceTarget mirrors svc.Target.
export interface ServiceTarget {
  kind: ServiceKind
  port?: number
  pid?: number
  process?: string
  container_id?: string
  container?: string
  image?: string
  engine?: string
  unit?: string
  user_unit?: boolean
  other_user?: boolean
}

// ServiceResult mirrors svc.Result. Reasons: invalid, not_listening,
// plain_process, unknown_owner, owner_changed, system_unit, other_user_unit,
// unsupported_engine, tool_missing, failed, and from the Companion outdated,
// not_installed, unreachable.
export interface ServiceResult {
  v: number
  ok: boolean
  reason?: string
  message?: string
  target?: ServiceTarget
  lines?: string[]
  cursor?: number
  boundary?: number
  tail?: number
  truncated?: boolean
  command?: string
  note?: string
}

// StreamEnd is the last event of a follow; no reason means the log command ended.
export interface StreamEnd {
  reason?: string
  message?: string
}

const HEX_ID = /^[0-9a-f]{12,64}$/

// ServiceRef is how the panel names a port to the server: the port, and who
// it saw there (a container id, or a pid), so the server can refuse when the
// port changed hands.
export interface ServiceRef {
  port: number
  containerId?: string
  pid?: number
}

export function serviceRef(port: number, info: DetectedPort | undefined): ServiceRef {
  const id = info?.container_id
  if (id && HEX_ID.test(id)) return { port, containerId: id }
  if (!isContainer(info) && info?.pid && info.pid > 0) return { port, pid: info.pid }
  return { port }
}

function query(ref: ServiceRef, extra: Record<string, number | undefined> = {}): string {
  const params = new URLSearchParams({ port: String(ref.port) })
  if (ref.containerId) params.set('container', ref.containerId)
  else if (ref.pid) params.set('pid', String(ref.pid))
  for (const [key, value] of Object.entries(extra)) {
    if (value !== undefined) params.set(key, String(Math.trunc(value)))
  }
  return params.toString()
}

export const DEFAULT_TAIL = 200

export function fetchLogs(ref: ServiceRef, tail = DEFAULT_TAIL): Promise<ServiceResult> {
  return api<ServiceResult>('GET', '/api/service/logs?' + query(ref, { tail }))
}

export function fetchTarget(ref: ServiceRef): Promise<ServiceResult> {
  return api<ServiceResult>('GET', '/api/service/target?' + query(ref))
}

export function restartService(ref: ServiceRef): Promise<ServiceResult> {
  const body: Record<string, number | string> = { port: ref.port }
  if (ref.containerId) body.container_id = ref.containerId
  else if (ref.pid) body.pid = ref.pid
  return api<ServiceResult>('POST', '/api/service/restart', body)
}

// followURL is the server-sent events address of a follow from since (a unix
// second of the server's clock).
export function followURL(ref: ServiceRef, since?: number): string {
  return BASE + '/api/service/logs/stream?' + query(ref, { since: since && since > 0 ? since : undefined })
}

// canRestart says whether a target has a restart from the panel: a container,
// or a systemd unit (a system unit shows the sudo command instead).
export function canRestart(target: ServiceTarget | undefined): boolean {
  if (!target) return false
  if (target.kind === 'container') return Boolean(target.container_id)
  return target.kind === 'systemd' && !target.other_user
}

// targetFromInfo is what the port list already says about a port: enough to
// offer "Restart container" without asking the server first.
export function targetFromInfo(port: number, info: DetectedPort | undefined): ServiceTarget | undefined {
  if (!info || !isContainer(info) || !info.container_id) return undefined
  return {
    kind: 'container',
    port,
    container_id: info.container_id,
    container: info.container,
    image: info.image,
    engine: info.engine,
  }
}
