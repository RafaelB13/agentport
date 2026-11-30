import { Tip } from '@/components/tip'
import { useI18n } from '@/lib/i18n'
import { usageParts } from '@/lib/service'
import type { DetectedPort } from '@/lib/types'
import { cn } from '@/lib/utils'

const HIGH = 'text-amber-600 dark:text-amber-400'

// UsageText is the CPU and memory of a port's owner on the server, as one
// small muted line such as "1.2% · 84 MB". A high value turns amber. It is
// hidden on narrow screens and absent when the server measured nothing.
export function UsageText({ info, className }: { info: DetectedPort | undefined; className?: string }) {
  const { t, lang } = useI18n()
  const usage = usageParts(lang, info)
  if (!usage.cpu && !usage.mem) return null
  return (
    <Tip side="top" label={t('CPU · memory (server)')}>
      <span
        className={cn(
          'hidden shrink-0 whitespace-nowrap pr-1.5 font-mono text-xs tabular-nums text-muted-foreground sm:inline',
          className,
        )}
      >
        {usage.cpu && <span className={cn(usage.cpuHigh && HIGH)}>{usage.cpu}</span>}
        {usage.cpu && usage.mem && ' · '}
        {usage.mem && <span className={cn(usage.memHigh && HIGH)}>{usage.mem}</span>}
      </span>
    </Tip>
  )
}
