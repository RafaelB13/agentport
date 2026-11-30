import { useCallback, useMemo, useRef, useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import { useI18n } from '@/lib/i18n'
import { usePanel } from '@/lib/panel'
import { serviceName } from '@/lib/service'
import {
  fetchTarget,
  restartService,
  serviceRef,
  targetFromInfo,
  type ServiceRef,
  type ServiceTarget,
} from '@/lib/service-api'
import { ServiceContext, serviceReasonText } from '@/lib/service-context'
import { LogsDialog } from './logs-dialog'
import { RestartDialog, type RestartRequest } from './restart-dialog'

// refKey names a port and who holds it, so a lookup is redone when the owner changes.
function refKey(ref: ServiceRef): string {
  return ref.port + ':' + (ref.containerId || ref.pid || '')
}

// ServiceProvider offers the logs and the restart of a port, and owns their
// dialogs. openTerminal is the panel's terminal, for what has no logs.
export function ServiceProvider({ openTerminal, children }: { openTerminal: () => void; children: ReactNode }) {
  const { t } = useI18n()
  const panel = usePanel()
  const [logs, setLogs] = useState<(ServiceRef & { name: string }) | null>(null)
  const [restart, setRestart] = useState<RestartRequest | null>(null)
  const [targets, setTargets] = useState<Map<string, ServiceTarget>>(new Map())
  const asked = useRef(new Set<string>())

  const portInfo = panel.portInfo
  const forwards = panel.forwards
  const nameOf = useCallback(
    (port: number) => {
      const label = forwards.find((f) => f.remote_port === port)?.label
      return label || serviceName(portInfo.get(port)) || ':' + port
    },
    [forwards, portInfo],
  )

  const targetOf = useCallback(
    (port: number) => {
      const info = portInfo.get(port)
      return targetFromInfo(port, info) ?? targets.get(refKey(serviceRef(port, info)))
    },
    [portInfo, targets],
  )

  const remember = useCallback((ref: ServiceRef, target: ServiceTarget) => {
    setTargets((current) => new Map(current).set(refKey(ref), target))
  }, [])

  const lookup = useCallback(
    (port: number) => {
      const info = portInfo.get(port)
      const ref = serviceRef(port, info)
      const key = refKey(ref)
      if (targetFromInfo(port, info) || !ref.pid || asked.current.has(key)) return
      asked.current.add(key)
      fetchTarget(ref)
        .then((answer) => {
          if (answer.target) remember(ref, answer.target)
        })
        .catch(() => asked.current.delete(key))
    },
    [portInfo, remember],
  )

  const openLogs = useCallback(
    (port: number) => setLogs({ ...serviceRef(port, portInfo.get(port)), name: nameOf(port) }),
    [portInfo, nameOf],
  )

  const openRestartWith = useCallback(
    (port: number, known?: ServiceTarget) => {
      const info = portInfo.get(port)
      const ref = serviceRef(port, info)
      const target = known ?? targetFromInfo(port, info) ?? targets.get(refKey(ref))
      setRestart({ port, name: nameOf(port), target })
      if (target) return
      fetchTarget(ref)
        .then((answer) => {
          if (answer.target) remember(ref, answer.target)
          setRestart((current) =>
            current && current.port === port
              ? { ...current, target: answer.ok ? answer.target : undefined, error: answer.ok ? undefined : serviceReasonText(t, answer) }
              : current,
          )
        })
        .catch((reason: unknown) => {
          setRestart((current) => (current && current.port === port ? { ...current, error: String(reason) } : current))
        })
    },
    [portInfo, targets, nameOf, remember, t],
  )

  const confirmRestart = useCallback(
    async (port: number, target: ServiceTarget) => {
      setRestart(null)
      const name = target.container || target.unit || nameOf(port)
      const ref: ServiceRef =
        target.kind === 'container' && target.container_id ? { port, containerId: target.container_id } : { port, pid: target.pid }
      const id = toast.loading(t('Restarting {name}…', { name }))
      try {
        const answer = await restartService(ref)
        if (answer.ok) toast.success(t('{name} restarted', { name }), { id })
        else toast.error(serviceReasonText(t, answer), { id })
      } catch (reason) {
        toast.error(t('It failed: {error}', { error: String(reason) }), { id })
      }
      asked.current.clear()
      await panel.loadDetected(true)
    },
    [nameOf, panel, t],
  )

  const value = useMemo(
    () => ({ openLogs, openRestart: (port: number) => openRestartWith(port), targetOf, lookup }),
    [openLogs, openRestartWith, targetOf, lookup],
  )

  return (
    <ServiceContext.Provider value={value}>
      {children}
      <LogsDialog
        service={logs}
        onClose={() => setLogs(null)}
        onRestart={(port, target) => openRestartWith(port, target)}
        onTerminal={() => {
          setLogs(null)
          openTerminal()
        }}
      />
      <RestartDialog
        request={restart}
        onClose={() => setRestart(null)}
        onConfirm={(port, target) => void confirmRestart(port, target)}
        onTerminal={() => {
          setLogs(null)
          openTerminal()
        }}
      />
    </ServiceContext.Provider>
  )
}
