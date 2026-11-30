import { useEffect } from 'react'
import { RotateCw, ScrollText } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { useI18n } from '@/lib/i18n'
import { canRestart } from '@/lib/service-api'
import { restartLabel, useService } from '@/lib/service-context'

// ServiceActions are the logs and restart buttons of a port's details. A
// container's restart is known from the port list; for a process the server
// is asked once whether it runs in a systemd unit. A plain process gets no
// restart button.
export function ServiceActions({ port }: { port: number }) {
  const { t } = useI18n()
  const service = useService()
  const target = service.targetOf(port)
  const { lookup } = service

  useEffect(() => {
    lookup(port)
  }, [lookup, port])

  return (
    <div className="flex flex-wrap items-center gap-2">
      <Button variant="outline" size="sm" className="h-8 gap-1.5" onClick={() => service.openLogs(port)}>
        <ScrollText />
        {t('Logs')}
      </Button>
      {target && canRestart(target) && (
        <Button variant="outline" size="sm" className="h-8 gap-1.5" onClick={() => service.openRestart(port)}>
          <RotateCw />
          {restartLabel(t, target)}
        </Button>
      )}
    </div>
  )
}
