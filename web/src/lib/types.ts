// Shapes of the Companion API the panel reads. They mirror internal/ports,
// internal/portsproto and internal/companion.

export type ForwardState = 'active' | 'reserved' | 'session_ended' | (string & {})

export interface Forward {
  remote_port: number
  local_port: number
  url: string
  // name is the forward's named-address name; custom_name is set when the user
  // chose it. named_url (http://<name>.<profile>.localhost[:port]) is empty
  // when named addresses are off or the proxy is not running.
  name?: string
  custom_name?: string
  named_url?: string
  label?: string
  path?: string
  group?: string
  origin: 'manual' | 'agent' | (string & {})
  state: ForwardState
  owners: string[] | null
  mine?: boolean
  pinned: boolean
  created_at: string
  uptime_seconds: number
  // muted turns off the down/up alerts; health is the Companion monitor's
  // verdict on the service behind the port (absent before the first check).
  muted?: boolean
  health?: ForwardHealth
}

export interface ForwardHealth {
  state: 'up' | 'down' | 'unknown' | (string & {})
  since: string
  last_error?: string
}

export interface PendingPort {
  remote_port: number
  label?: string
  path?: string
}

export interface PendingRequest {
  id: string
  session: string
  agent: string
  cwd?: string
  reason: string
  group?: string
  ports: PendingPort[]
  created_at: string
}

export interface ClosedForward {
  remote_port: number
  local_port: number
  label?: string
  path?: string
  name?: string
  reason: string
  closed_at: string
}

export interface ActivityEntry {
  at: string
  kind: 'ok' | 'ask' | 'no' | 'info' | (string & {})
  text: string
}

export interface PortsState {
  forwards: Forward[] | null
  pending: PendingRequest[] | null
  closed: ClosedForward[] | null
  activity: ActivityEntry[] | null
}

export interface DetectedPort {
  port: number
  bind: string
  // display_name is the server's name for the port: the compose service, the
  // container, or the project and framework (portscan.DisplayName).
  display_name?: string
  pid?: number
  process?: string
  cmdline?: string
  user?: string
  cwd?: string
  container?: string
  container_id?: string
  image?: string
  container_port?: string
  compose_project?: string
  compose_service?: string
  compose_dir?: string
  engine?: string
  project?: string
  project_dir?: string
  framework?: string
  // cpu_percent is the owner's CPU share since the server's previous scan
  // (percent of one core), absent on the first scan; mem_bytes its resident
  // memory. Both are absent when the server cannot read them.
  cpu_percent?: number
  mem_bytes?: number
  forwarded: boolean
  local_port?: number
}

export interface DetectedResponse {
  ports: DetectedPort[] | null
  updated_at: string
  error?: string
}

export interface LocalCheck {
  port: number
  status: 'free' | 'open_port' | 'other_profile' | 'process' | (string & {})
  remote_port?: number
  process?: string
  pid?: number
  kind?: string
  stoppable: boolean
}

export interface LocalHealth {
  port: number
  tcp: boolean
  tcp_error?: string
  http_status?: number
  http_latency_ms?: number
  checked_at: string
}

export interface TunnelStatus {
  connected: boolean
  last_error?: string
  updated_at?: string
}

// NamedStatus mirrors companion.NamedStatus: the local proxy that serves the
// named addresses of this profile.
export interface NamedStatus {
  enabled: boolean
  running: boolean
  port?: number
  domain: string
  addresses?: string[] | null
  preferred_port?: number
  fallback_port?: number
  preferred_error?: string
  error?: string
  rewrite_host: boolean
  hosts?: string[] | null
}

export interface CompanionStatus {
  profile: string
  destination?: string
  version?: string
  started_at?: string
  tunnel?: TunnelStatus
  named?: NamedStatus
  // desktop_notifications is false where the Companion cannot show system
  // notifications; the panel then notifies in the browser.
  desktop_notifications?: boolean
}

export interface PanelSettings {
  auto_open: boolean
  notify: boolean
  named_addresses: boolean
  rewrite_host: boolean
}

export interface ProfileEntry {
  name: string
  destination: string
  current: boolean
  running: boolean
  url?: string
  forwards?: number
}

export interface PortResult {
  remote_port: number
  state: string
  local_port?: number
  url?: string
  name?: string
  named_url?: string
  message?: string
}

export type Duration = 'session' | '1h' | 'pin'

// A preset is a saved, named group of ports (internal/ports/presets.go). The
// forwards it opens get its name as their group.
export interface PresetEntry {
  remote_port: number
  local_port?: number
  label?: string
  path?: string
}

export interface Preset {
  name: string
  entries: PresetEntry[]
  duration?: Duration | ''
  created_at: string
  updated_at: string
  // open_ports and state come from the Companion; the panel recomputes them
  // from the open forwards so they follow every change at once.
  open_ports?: number[]
  state?: PresetState
}

export type PresetState = 'open' | 'partial' | 'closed'

export interface PresetPortResult {
  remote_port: number
  requested_local_port: number
  local_port?: number
  url?: string
  named_url?: string
  group?: string
  state: 'opened' | 'already_open' | 'error' | (string & {})
  message?: string
}
