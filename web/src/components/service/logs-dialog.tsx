import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import {
  Copy,
  Download,
  LoaderCircle,
  Radio,
  RefreshCw,
  RotateCw,
  ScrollText,
  SquareTerminal,
  TriangleAlert,
  WrapText,
} from 'lucide-react'
import { toast } from 'sonner'
import { Tip } from '@/components/tip'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Toggle } from '@/components/ui/toggle'
import { errorText } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { appendCapped, dropRepeated, followStart, logFileName, MAX_LINES } from '@/lib/logs.js'
import {
  canRestart,
  DEFAULT_TAIL,
  fetchLogs,
  followURL,
  type ServiceRef,
  type ServiceResult,
  type ServiceTarget,
  type StreamEnd,
} from '@/lib/service-api'
import { restartLabel, serviceReasonText, targetSummary } from '@/lib/service-context'
import { cn } from '@/lib/utils'
import { LogView } from './log-view'

export interface LogsDialogProps {
  // service is the port to show, with who the panel saw there; null closes the dialog.
  service: (ServiceRef & { name: string }) | null
  onClose: () => void
  onRestart: (port: number, target: ServiceTarget) => void
  onTerminal: () => void
}

// LogsDialog shows the last lines of the service behind a port, and follows
// new ones while Follow is on. Closing the dialog stops the follow: the
// browser drops the event stream and the Companion kills the server command.
export function LogsDialog(props: LogsDialogProps) {
  const { service, onClose } = props
  return (
    <Dialog open={service !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent
        className="flex h-[min(46rem,calc(100dvh-2rem))] w-[calc(100vw-2rem)] max-w-5xl flex-col gap-0 overflow-hidden p-0 focus:outline-none sm:rounded-xl"
        // The panel's keys (tabs, search) wait while the dialog is open.
        onKeyDown={(event) => event.stopPropagation()}
        // Focus the dialog itself, so no toggle looks pressed when it opens.
        onOpenAutoFocus={(event) => {
          event.preventDefault()
          ;(event.currentTarget as HTMLElement | null)?.focus()
        }}
      >
        {service && <LogsBody key={service.port + ':' + (service.containerId || service.pid || '')} {...props} service={service} />}
      </DialogContent>
    </Dialog>
  )
}

type Phase = 'loading' | 'ready' | 'failed'

function LogsBody({ service, onRestart, onTerminal }: LogsDialogProps & { service: ServiceRef & { name: string } }) {
  const { t, lang } = useI18n()
  const [phase, setPhase] = useState<Phase>('loading')
  const [result, setResult] = useState<ServiceResult | null>(null)
  const [error, setError] = useState('')
  const [lines, setLines] = useState<string[]>([])
  const [wrap, setWrap] = useState(false)
  const [following, setFollowing] = useState(false)
  const [notice, setNotice] = useState('')
  const [updated, setUpdated] = useState<Date | null>(null)
  const source = useRef<EventSource | null>(null)
  const pending = useRef<string[]>([])

  const stopFollow = useCallback(() => {
    source.current?.close()
    source.current = null
    setFollowing(false)
  }, [])

  const load = useCallback(async (): Promise<ServiceResult | null> => {
    setPhase((current) => (current === 'ready' ? current : 'loading'))
    try {
      const answer = await fetchLogs(service, DEFAULT_TAIL)
      setResult(answer)
      setLines(answer.lines || [])
      setUpdated(new Date())
      setPhase('ready')
      return answer
    } catch (reason) {
      setError(errorText(reason))
      setPhase('failed')
      return null
    }
  }, [service])

  useEffect(() => {
    void load()
  }, [load])

  // The follow ends with the dialog.
  useEffect(() => () => source.current?.close(), [])

  async function startFollow() {
    setNotice('')
    // A fresh snapshot gives the cursor to resume from, and the lines of its
    // second that the follow repeats.
    const answer = await load()
    if (!answer?.ok) return
    pending.current = followStart(answer.lines || [], answer.boundary).pending
    const events = new EventSource(followURL(service, answer.cursor))
    source.current = events
    setFollowing(true)
    events.addEventListener('lines', (event) => {
      let incoming: string[] = []
      try {
        incoming = JSON.parse((event as MessageEvent<string>).data) as string[]
      } catch {
        return
      }
      const kept = dropRepeated(pending.current, incoming)
      pending.current = kept.pending
      if (kept.lines.length) setLines((current) => appendCapped(current, kept.lines))
    })
    events.addEventListener('end', (event) => {
      let end: StreamEnd = {}
      try {
        end = JSON.parse((event as MessageEvent<string>).data) as StreamEnd
      } catch {
        // An unreadable end is still an end.
      }
      events.close()
      if (source.current === events) source.current = null
      setFollowing(false)
      setNotice(end.reason ? serviceReasonText(t, end) : t('The log command ended on the server.'))
    })
    events.onerror = () => {
      // EventSource would reconnect and replay; the reader decides instead.
      if (source.current !== events) return
      events.close()
      source.current = null
      setFollowing(false)
      setNotice(t('The log stream stopped. Turn Follow on again to resume.'))
    }
  }

  async function copy() {
    try {
      await navigator.clipboard.writeText(lines.join('\n'))
      toast.success(t('Copied {n} lines', { n: lines.length }))
    } catch {
      toast.error(t('Could not copy'))
    }
  }

  function download() {
    const blob = new Blob([lines.join('\n') + '\n'], { type: 'text/plain;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = url
    link.download = logFileName(service.name, service.port, new Date())
    document.body.appendChild(link)
    link.click()
    link.remove()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }

  const target = result?.target
  const ok = phase === 'ready' && result?.ok
  const restartable = ok && canRestart(target)
  const summary = targetSummary(t, target)

  return (
    <>
      <DialogHeader className="space-y-1 border-b px-5 py-4 pr-12 text-left">
        <DialogTitle className="flex min-w-0 items-center gap-2 text-base">
          <ScrollText className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
          <span className="truncate">{t('Logs of {name}', { name: service.name })}</span>
          <Badge variant="outline" className="shrink-0 font-mono">
            :{service.port}
          </Badge>
          {following && (
            <Badge variant="success" className="shrink-0 gap-1">
              <span className="size-1.5 rounded-full bg-current motion-safe:animate-pulse" aria-hidden="true" />
              {t('Following')}
            </Badge>
          )}
        </DialogTitle>
        <DialogDescription className="truncate font-mono text-[13px]">
          {summary || (phase === 'loading' ? t('Asking the server…') : ' ')}
        </DialogDescription>
      </DialogHeader>

      <div className="flex flex-wrap items-center gap-1 border-b px-3 py-2 sm:px-4">
        <Toggle
          size="sm"
          variant="outline"
          pressed={following}
          disabled={!ok && !following}
          onPressedChange={(on) => (on ? void startFollow() : stopFollow())}
          aria-label={t('Follow')}
          className="gap-1.5 px-2.5 data-[state=on]:border-emerald-600/40 data-[state=on]:bg-emerald-600/10 data-[state=on]:text-emerald-700 dark:data-[state=on]:text-emerald-300"
        >
          <Radio />
          {t('Follow')}
        </Toggle>
        <Toggle size="sm" variant="outline" pressed={wrap} onPressedChange={setWrap} aria-label={t('Wrap lines')} className="gap-1.5 px-2.5">
          <WrapText />
          {t('Wrap')}
        </Toggle>
        <Tip label={t('Read the last lines again')}>
          <Button variant="ghost" size="sm" className="h-8 gap-1.5" disabled={following || phase === 'loading'} onClick={() => void load()}>
            <RefreshCw className={cn(phase === 'loading' && 'motion-safe:animate-spin')} />
            <span className="max-sm:sr-only">{t('Refresh')}</span>
          </Button>
        </Tip>
        <div className="ml-auto flex items-center gap-1">
          <Tip label={t('Copy the lines')}>
            <Button variant="ghost" size="sm" className="h-8 gap-1.5" disabled={!lines.length} onClick={() => void copy()}>
              <Copy />
              <span className="max-sm:sr-only">{t('Copy')}</span>
            </Button>
          </Tip>
          <Tip label={t('Download as a .txt file')}>
            <Button variant="ghost" size="sm" className="h-8 gap-1.5" disabled={!lines.length} onClick={download}>
              <Download />
              <span className="max-sm:sr-only">{t('Download')}</span>
            </Button>
          </Tip>
          {restartable && target && (
            <Button variant="outline" size="sm" className="h-8 gap-1.5" onClick={() => onRestart(service.port, target)}>
              <RotateCw />
              {restartLabel(t, target)}
            </Button>
          )}
        </div>
      </div>

      {phase === 'loading' && !lines.length ? (
        <Centered>
          <LoaderCircle className="size-5 text-muted-foreground motion-safe:animate-spin" aria-hidden="true" />
          <p className="text-sm text-muted-foreground">{t('Reading the logs on the server…')}</p>
        </Centered>
      ) : phase === 'failed' ? (
        <Centered>
          <TriangleAlert className="size-5 text-destructive" aria-hidden="true" />
          <p className="max-w-lg text-center text-sm text-destructive">{t('The logs could not be read: {error}', { error })}</p>
        </Centered>
      ) : result && !result.ok ? (
        <Unavailable result={result} onTerminal={onTerminal} />
      ) : lines.length ? (
        <LogView lines={lines} wrap={wrap} label={t('Logs of {name}', { name: service.name })} />
      ) : (
        <Centered>
          <ScrollText className="size-5 text-muted-foreground" aria-hidden="true" />
          <p className="text-sm text-muted-foreground">{t('No log lines yet.')}</p>
        </Centered>
      )}

      <div className="flex min-h-9 flex-wrap items-center gap-x-4 gap-y-1 border-t px-4 py-2 text-xs text-muted-foreground">
        {ok && (
          <span className="tabular-nums">
            {lines.length >= MAX_LINES
              ? t('The newest {n} lines', { n: lines.length })
              : t('{n} lines', { n: lines.length })}
            {!following && updated ? ' · ' + t('read at {time}', { time: updated.toLocaleTimeString(lang) }) : ''}
          </span>
        )}
        {ok && result?.truncated && <span>{t('Only the end of a very long output is shown.')}</span>}
        {ok && result?.note && <span className="min-w-0 truncate" title={result.note}>{result.note}</span>}
        {notice && <span className="text-amber-700 dark:text-amber-300">{notice}</span>}
      </div>
    </>
  )
}

function Centered({ children }: { children: ReactNode }) {
  return <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-3 bg-muted/40 p-6">{children}</div>
}

// Unavailable says why there are no logs, with the way forward.
function Unavailable({ result, onTerminal }: { result: ServiceResult; onTerminal: () => void }) {
  const { t } = useI18n()
  const terminal = result.reason === 'plain_process' || result.reason === 'unknown_owner'
  return (
    <Centered>
      <TriangleAlert className="size-5 text-amber-600 dark:text-amber-400" aria-hidden="true" />
      <p className="max-w-lg text-center text-sm">{serviceReasonText(t, result)}</p>
      {result.reason === 'outdated' && <code className="rounded-md bg-background px-2 py-1 font-mono text-[13px]">agentport upgrade</code>}
      {result.message && result.reason !== 'outdated' && (
        <p className="max-w-lg break-words text-center font-mono text-xs text-muted-foreground">{result.message}</p>
      )}
      {terminal && (
        <Button variant="outline" size="sm" className="gap-1.5" onClick={onTerminal}>
          <SquareTerminal />
          {t('Open terminal')}
        </Button>
      )}
    </Centered>
  )
}
