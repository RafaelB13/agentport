import { Copy, LoaderCircle, RotateCw, SquareTerminal } from 'lucide-react'
import { toast } from 'sonner'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button, buttonVariants } from '@/components/ui/button'
import { useI18n } from '@/lib/i18n'
import type { ServiceTarget } from '@/lib/service-api'
import { restartLabel, serviceReasonText } from '@/lib/service-context'
import { DetailList } from '@/components/ports/common'

export interface RestartRequest {
  port: number
  name: string
  // target is undefined while the server is asked what serves the port.
  target?: ServiceTarget
  // error says why the server could not tell.
  error?: string
}

// RestartDialog confirms the restart of a container or of a user unit, naming
// it. A system unit is not restarted from the panel: the dialog gives the sudo
// command to run on the server instead.
export function RestartDialog({
  request,
  onClose,
  onConfirm,
  onTerminal,
}: {
  request: RestartRequest | null
  onClose: () => void
  onConfirm: (port: number, target: ServiceTarget) => void
  onTerminal: () => void
}) {
  const { t } = useI18n()
  const target = request?.target
  const name = request?.name || ''
  const systemUnit = target?.kind === 'systemd' && !target.user_unit && !target.other_user
  const runnable = target && (target.kind === 'container' || (target.kind === 'systemd' && target.user_unit && !target.other_user))
  const sudo = target?.unit ? 'sudo systemctl restart ' + target.unit : ''

  let title = t('Restart :{port}?', { port: request?.port ?? 0 })
  let description = ''
  if (!target && !request?.error) description = t('Asking the server what serves this port…')
  else if (request?.error) description = request.error
  else if (target?.kind === 'container') {
    title = t('Restart container {name}?', { name: target.container || target.container_id || name })
    description = t('The container stops and starts again on the server. Connections to :{port} drop for a moment.', { port: request?.port ?? 0 })
  } else if (systemUnit) {
    title = t('Restart {unit} with sudo', { unit: target?.unit || '' })
    description = t('This is a system service. agentport does not restart it for you; run this command on the server:')
  } else if (runnable) {
    title = t('Restart service {unit}?', { unit: target?.unit || '' })
    description = t('The user service restarts on the server with systemctl --user. Connections to :{port} drop for a moment.', { port: request?.port ?? 0 })
  } else if (target) {
    description = serviceReasonText(t, { reason: target.other_user ? 'other_user_unit' : 'plain_process', target })
  }

  async function copySudo() {
    try {
      await navigator.clipboard.writeText(sudo)
      toast.success(t('Copied'))
    } catch {
      toast.error(t('Could not copy'))
    }
  }

  return (
    <AlertDialog open={request !== null} onOpenChange={(open) => !open && onClose()}>
      <AlertDialogContent className="sm:max-w-lg" onKeyDown={(event) => event.stopPropagation()}>
        <AlertDialogHeader>
          <AlertDialogTitle className="break-words">{title}</AlertDialogTitle>
          <AlertDialogDescription className="flex items-start gap-2">
            {!target && !request?.error && <LoaderCircle className="mt-0.5 size-4 shrink-0 motion-safe:animate-spin" aria-hidden="true" />}
            <span>{description}</span>
          </AlertDialogDescription>
        </AlertDialogHeader>
        {target?.kind === 'container' && (
          <div className="rounded-md border bg-muted/30 px-3 py-2.5">
            <DetailList
              className="lg:grid-cols-2"
              items={[
                [t('Container'), target.container || '-'],
                [t('Image'), target.image || '-'],
                [t('Container ID'), target.container_id || '-'],
                [t('Engine'), target.engine || 'docker'],
              ]}
            />
          </div>
        )}
        {runnable && target?.kind === 'systemd' && (
          <div className="rounded-md border bg-muted/30 px-3 py-2.5">
            <DetailList
              className="lg:grid-cols-2"
              items={[
                [t('Unit'), target.unit || '-'],
                [t('Process'), [target.process, target.pid ? 'pid ' + target.pid : ''].filter(Boolean).join(' · ') || '-'],
              ]}
            />
          </div>
        )}
        {systemUnit && sudo && (
          <div className="flex items-center gap-2 rounded-md border bg-muted/40 py-1.5 pl-3 pr-1.5">
            <code className="min-w-0 flex-1 truncate font-mono text-[13px]" title={sudo}>
              {sudo}
            </code>
            <Button variant="ghost" size="sm" className="h-7 shrink-0 gap-1.5" onClick={() => void copySudo()}>
              <Copy />
              {t('Copy')}
            </Button>
          </div>
        )}
        <AlertDialogFooter className="gap-2 sm:gap-0">
          {runnable ? (
            <>
              <AlertDialogCancel>{t('Cancel')}</AlertDialogCancel>
              <AlertDialogAction
                className={buttonVariants({ variant: 'destructive' })}
                onClick={() => {
                  if (request && target) onConfirm(request.port, target)
                }}
              >
                <RotateCw />
                {restartLabel(t, target)}
              </AlertDialogAction>
            </>
          ) : (
            <>
              {systemUnit && (
                <Button
                  variant="outline"
                  className="gap-1.5"
                  onClick={() => {
                    onClose()
                    onTerminal()
                  }}
                >
                  <SquareTerminal />
                  {t('Open terminal')}
                </Button>
              )}
              <AlertDialogCancel>{t('Close')}</AlertDialogCancel>
            </>
          )}
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
