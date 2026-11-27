import { Container, Layers } from 'lucide-react'
import { Tip } from '@/components/tip'
import { Badge } from '@/components/ui/badge'
import { useI18n } from '@/lib/i18n'
import { isContainer } from '@/lib/service'
import type { DetectedPort } from '@/lib/types'
import { cn } from '@/lib/utils'

// ServiceBadges shows what kind of service runs behind a port: a container
// badge with its image, or the framework the server recognised. A container
// shows only its image, which already names the service.
export function ServiceBadges({ info, className }: { info: DetectedPort | undefined; className?: string }) {
  const { t } = useI18n()
  if (!info) return null
  if (isContainer(info)) {
    const image = info.image || info.container || ''
    const engine = info.engine === 'podman' ? 'Podman' : 'Docker'
    return (
      <Tip
        side="top"
        label={
          <span className="flex max-w-80 flex-col gap-0.5">
            <span className="font-semibold">{engine}</span>
            <span className="break-all font-mono text-muted-foreground">
              {t('Container {name} from the image {image}', { name: info.container || '-', image: info.image || '-' })}
            </span>
          </span>
        }
      >
        <Badge variant="info" className={cn('min-w-0 max-w-48 gap-1 px-1.5 py-0 font-mono text-[11px] font-medium', className)}>
          <Container className="size-3 shrink-0" aria-label={engine} />
          <span className="truncate">{image}</span>
        </Badge>
      </Tip>
    )
  }
  if (!info.framework) return null
  return (
    <Badge variant="muted" className={cn('min-w-0 max-w-40 gap-1 px-1.5 py-0 text-[11px] font-medium', className)}>
      <Layers className="size-3 shrink-0" aria-hidden="true" />
      <span className="truncate">{info.framework}</span>
    </Badge>
  )
}
