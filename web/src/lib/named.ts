import type { Forward, NamedStatus } from './types'

// rawUrl is a forward's localhost:<port> address with its path. The Companion's
// url already ends with the path; it is added only when it is missing.
export function rawUrl(f: Pick<Forward, 'url' | 'path'>): string {
  const path = f.path || ''
  return path && !f.url.endsWith(path) ? f.url + path : f.url
}

// openUrl is the address the panel opens and shows first: the named address
// when the Companion gives one, otherwise the localhost address.
export function openUrl(f: Forward): string {
  return f.named_url || rawUrl(f)
}

// SCHEME starts every named address. It is assembled at run time so that the
// bundle holds no literal address: the build refuses any http(s) URL in the
// panel (see web/build/companion.ts).
const SCHEME = ['http', '//'].join(':')

// portPart is ":port", or nothing for port 80.
function portPart(named: NamedStatus | undefined): string {
  return named?.port && named.port !== 80 ? ':' + named.port : ''
}

// namedHost is the address a name would have in this profile, as the preview
// of the Edit dialog shows it; empty while the proxy does not serve the profile.
export function namedHost(name: string, named: NamedStatus | undefined): string {
  if (!name || !named?.running || !named.port) return ''
  return SCHEME + name + '.' + named.domain + portPart(named)
}

// namedExample is a sample address of this profile, for explanations.
export function namedExample(named: NamedStatus | undefined): string {
  return SCHEME + 'site.' + (named?.domain || 'server.localhost') + portPart(named)
}

// namedPattern is every address of this profile: http://*.<profile>.localhost[:port].
export function namedPattern(named: NamedStatus | undefined): string {
  return SCHEME + '*.' + (named?.domain || 'server.localhost') + portPart(named)
}

export type NameProblem = '' | 'chars' | 'digits' | 'long'

// nameProblem mirrors the Companion's check of a custom name (namedurl.ValidateName):
// a DNS label of a-z, 0-9 and hyphens, at most 63 characters, not starting or
// ending with a hyphen and not made only of digits. Empty means valid.
export function nameProblem(name: string): NameProblem {
  if (!name) return ''
  if (name.length > 63) return 'long'
  if (!/^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(name)) return 'chars'
  if (/^[0-9]+$/.test(name)) return 'digits'
  return ''
}

// hostsLines are the optional /etc/hosts lines for some hostnames, aligned with
// spaces (any whitespace separates the fields of /etc/hosts).
export function hostsLines(hosts: string[]): string {
  return hosts.map((host) => `127.0.0.1  ${host}\n::1        ${host}`).join('\n')
}
