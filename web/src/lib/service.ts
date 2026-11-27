import { remoteProcessName } from './format'
import type { Translate } from './i18n'
import type { DetectedPort } from './types'

// What the server says runs behind a port. The server names it (display_name:
// the compose service, the container, or the project and framework, see
// portscan.DisplayName); an older server does not, and the process name stands in.

// serviceName is the name of a port the user has not labelled. Empty when the
// server has not said.
export function serviceName(info: DetectedPort | undefined): string {
  if (!info) return ''
  return info.display_name || remoteProcessName(info)
}

// serviceSearchFields are what the search matches for a port, besides its
// name: typing "postgres", the compose service or the project finds it.
export function serviceSearchFields(info: DetectedPort | undefined): string[] {
  if (!info) return []
  return [
    info.display_name,
    info.process,
    info.cmdline,
    info.container,
    info.image,
    info.compose_service,
    info.compose_project,
    info.project,
    info.framework,
    info.cwd,
    info.project_dir,
    info.compose_dir,
  ].filter((value): value is string => Boolean(value))
}

// serviceFacts lists the container and project facts of a port for the
// details and the search preview, only those the server knows. The third
// item says the value reads better in the code font.
export function serviceFacts(t: Translate, info: DetectedPort | undefined): [string, string, boolean][] {
  if (!info) return []
  const container = info.container
    ? info.container + (info.engine && info.engine !== 'docker' ? ' (' + info.engine + ')' : '')
    : ''
  const facts: [string, string | undefined, boolean][] = [
    [t('Container'), container, true],
    [t('Image'), info.image, true],
    [t('Compose service'), info.compose_service, false],
    [t('Compose project'), info.compose_project, false],
    [t('Container port'), info.container_port, true],
    [t('Compose folder'), info.compose_dir, true],
    [t('Project'), info.project, false],
    [t('Project folder'), info.project_dir, true],
    [t('Framework'), info.framework, false],
  ]
  return facts.filter((fact): fact is [string, string, boolean] => Boolean(fact[1]))
}

// isContainer says the port belongs to a docker or podman container.
export function isContainer(info: DetectedPort | undefined): boolean {
  return Boolean(info && (info.container || info.image))
}
