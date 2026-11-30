import { LoaderCircle } from 'lucide-react'
import { Tip } from '@/components/tip'
import { Badge } from '@/components/ui/badge'
import { useI18n } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import type { TestResult } from './connect-api'
import { lookOf } from './test-look'

// TestBadge shows a test's outcome, or that one runs.
export function TestBadge({ result, testing, className }: { result?: TestResult; testing?: boolean; className?: string }) {
  const { t } = useI18n()
  if (testing) {
    return (
      <Badge variant="muted" className={cn('gap-1.5 font-medium', className)}>
        <LoaderCircle className="size-3.5 motion-safe:animate-spin" aria-hidden="true" />
        {t('Testing…')}
      </Badge>
    )
  }
  if (!result) return null
  const look = lookOf(t, result)
  return (
    <Tip
      side="top"
      label={
        <span className="flex max-w-xs flex-col gap-1">
          <span>{look.hint}</span>
          {result.message && <span className="break-words font-mono text-[11px] opacity-80">{result.message}</span>}
        </span>
      }
    >
      <span tabIndex={0} className={cn('inline-flex min-w-0 rounded-md focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring', className)}>
        <Badge variant={look.variant} className="min-w-0 cursor-default gap-1.5 font-medium">
          <look.Icon className="size-3.5 shrink-0" aria-hidden="true" />
          <span className="truncate">{look.label}</span>
        </Badge>
      </span>
    </Tip>
  )
}
