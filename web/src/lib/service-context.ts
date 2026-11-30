import { createContext, useContext } from 'react'
import type { Translate } from './i18n'
import type { ServiceResult, ServiceTarget } from './service-api'

// The logs and restart actions of a port, offered by ServiceProvider to the
// port details, the row menus and the search.
export interface ServiceActions {
  openLogs: (port: number) => void
  openRestart: (port: number) => void
  // targetOf is what serves a port, as far as the panel knows: a container
  // from the port list, or what the server answered to lookup.
  targetOf: (port: number) => ServiceTarget | undefined
  // lookup asks the server once what serves a port (a systemd unit or a plain
  // process cannot be told from the port list).
  lookup: (port: number) => void
}

export const ServiceContext = createContext<ServiceActions | null>(null)

export function useService(): ServiceActions {
  const value = useContext(ServiceContext)
  if (!value) throw new Error('useService outside ServiceProvider')
  return value
}

// restartLabel names the restart of a target.
export function restartLabel(t: Translate, target: ServiceTarget): string {
  return target.kind === 'container' ? t('Restart container') : t('Restart service')
}

// targetSummary is one line about what serves a port, in the code font.
export function targetSummary(t: Translate, target: ServiceTarget | undefined): string {
  if (!target) return ''
  if (target.kind === 'container') {
    return [target.container || target.container_id, target.image, target.engine].filter(Boolean).join(' · ')
  }
  if (target.kind === 'systemd') {
    return [target.unit, target.user_unit ? t('user unit') : t('system unit'), target.pid ? 'pid ' + target.pid : ''].filter(Boolean).join(' · ')
  }
  return [target.process, target.pid ? 'pid ' + target.pid : ''].filter(Boolean).join(' · ')
}

// serviceReasonText words why logs or a restart did not happen.
export function serviceReasonText(t: Translate, result: Pick<ServiceResult, 'reason' | 'message' | 'command' | 'target'>): string {
  const error = result.message || '-'
  switch (result.reason) {
    case 'outdated':
      return t('Update agentport on the server (agentport upgrade).')
    case 'not_installed':
      return t('agentport was not found on the server.')
    case 'unreachable':
      return t('The server could not be reached: {error}', { error })
    case 'plain_process':
      return t('Logs are not available for a plain process. Open the terminal to look at it there.')
    case 'unknown_owner':
      return t('The process on this port belongs to another user, so agentport cannot see what it is.')
    case 'owner_changed':
      return t('The port changed hands since the list was read. Refresh and try again.')
    case 'not_listening':
      return t('Nothing listens on this port any more.')
    case 'other_user_unit':
      return t('This service runs under the systemd of another user; agentport cannot reach it.')
    case 'unsupported_engine':
      return t('Containers of {engine} are not supported; only Docker and Podman are.', { engine: result.target?.engine || '-' })
    case 'tool_missing':
      return t('A tool it needs is not installed on the server: {error}', { error })
    case 'system_unit':
      return t('This is a system service. Run on the server: {command}', { command: result.command || '-' })
    case 'unavailable':
      return error
  }
  return t('It failed: {error}', { error })
}
