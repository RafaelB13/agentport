import { useEffect, useRef, useState, type FormEvent } from 'react'
import { CircleCheck, KeyRound, LoaderCircle, TriangleAlert } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { errorText } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { connectApi, navigate, PROFILE_NAME, type SetupJob, type Target, type TestResult } from './connect-api'

export interface SetupRequest {
  target: Target
  // server is what the dialog calls the server: its alias or user@host.
  server: string
  profile: string
  test?: TestResult
}

// SetupDialog runs `agentport setup` for one server: it asks the profile name,
// streams the progress, relays ssh's password question and, at the end,
// switches to the new profile's panel.
export function SetupDialog({
  request,
  existingProfiles,
  onClose,
}: {
  request: SetupRequest | null
  existingProfiles: string[]
  onClose: () => void
}) {
  const { t } = useI18n()
  const [profile, setProfile] = useState('')
  const [job, setJob] = useState<SetupJob | null>(null)
  const [lines, setLines] = useState<string[]>([])
  const [startError, setStartError] = useState('')
  const [starting, setStarting] = useState(false)

  useEffect(() => {
    if (!request) return
    setProfile(request.profile)
    setJob(null)
    setLines([])
    setStartError('')
  }, [request])

  const running = job?.state === 'running' || job?.state === 'waiting'
  const jobId = job?.id

  // Follow the job: each request waits on the server for news.
  useEffect(() => {
    if (!jobId) return
    let stopped = false
    let after = 0
    let version = -1
    void (async () => {
      while (!stopped) {
        try {
          const next = await connectApi.job(jobId, after, version)
          if (stopped) return
          after = next.next
          version = next.version
          if (next.lines.length) setLines((current) => [...current, ...next.lines])
          setJob(next)
          if (next.state === 'done' || next.state === 'failed') return
        } catch {
          if (stopped) return
          await new Promise((resolve) => setTimeout(resolve, 1500))
        }
      }
    })()
    return () => {
      stopped = true
    }
  }, [jobId])

  // A finished setup hands over to the new profile's panel.
  useEffect(() => {
    if (job?.state !== 'done' || !job.url) return
    const timer = setTimeout(() => navigate(job.url!), 1500)
    return () => clearTimeout(timer)
  }, [job])

  const validName = PROFILE_NAME.test(profile)
  const replaces = existingProfiles.includes(profile)

  async function start(event?: FormEvent) {
    event?.preventDefault()
    if (!request || !validName || starting) return
    setStarting(true)
    setStartError('')
    try {
      const created = await connectApi.setup(request.target, profile)
      setLines([])
      setJob(created)
    } catch (error) {
      setStartError(errorText(error))
    } finally {
      setStarting(false)
    }
  }

  const server = request?.server ?? ''
  return (
    <Dialog open={request !== null} onOpenChange={(open) => !open && !running && onClose()}>
      <DialogContent
        className="sm:max-w-xl"
        onEscapeKeyDown={(event) => running && event.preventDefault()}
        onInteractOutside={(event) => running && event.preventDefault()}
      >
        {!job ? (
          <form onSubmit={start} className="contents">
            <DialogHeader>
              <DialogTitle>{t('Set up {server}', { server })}</DialogTitle>
              <DialogDescription className="leading-relaxed">
                {t('agentport installs itself on the server over SSH, registers with the coding agents it finds there and starts the Companion on this computer: what agentport setup does in a terminal.')}
              </DialogDescription>
            </DialogHeader>
            <div className="grid gap-1.5">
              <Label htmlFor="setup-profile">{t('Profile name')}</Label>
              <Input
                id="setup-profile"
                value={profile}
                onChange={(event) => setProfile(event.target.value)}
                className="font-mono"
                autoComplete="off"
                spellCheck={false}
                aria-invalid={!validName}
                autoFocus
              />
              <p className={cn('text-xs leading-snug', validName ? 'text-muted-foreground' : 'text-destructive')}>
                {!validName
                  ? t('Use letters, numbers, - and _ (at most 64).')
                  : replaces
                    ? t('A profile named {name} exists: setting up replaces it and stops its Companion.', { name: profile })
                    : t('The name of the server in the panel and in agentport commands.')}
              </p>
            </div>
            {request?.test?.outcome === 'password' && (
              <p className="flex items-start gap-2 rounded-md border bg-muted/40 px-3 py-2 text-sm leading-snug">
                <KeyRound className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                {t('The server asks for a password. You type it here once; setup then installs a dedicated agentport key.')}
              </p>
            )}
            {startError && <p className="text-sm text-destructive">{startError}</p>}
            <DialogFooter>
              <Button type="button" variant="outline" onClick={onClose}>
                {t('Cancel')}
              </Button>
              <Button type="submit" disabled={!validName || starting}>
                {starting && <LoaderCircle className="motion-safe:animate-spin" />}
                {t('Set up')}
              </Button>
            </DialogFooter>
          </form>
        ) : (
          <SetupProgress job={job} lines={lines} onClose={onClose} onRetry={() => setJob(null)} />
        )}
      </DialogContent>
    </Dialog>
  )
}

function SetupProgress({
  job,
  lines,
  onClose,
  onRetry,
}: {
  job: SetupJob
  lines: string[]
  onClose: () => void
  onRetry: () => void
}) {
  const { t } = useI18n()
  const log = useRef<HTMLDivElement>(null)

  useEffect(() => {
    log.current?.scrollTo({ top: log.current.scrollHeight })
  }, [lines.length])

  const title =
    job.state === 'done'
      ? t('{profile} is ready', { profile: job.profile })
      : job.state === 'failed'
        ? t('Setup of {server} failed', { server: job.destination })
        : t('Setting up {server}', { server: job.destination })

  return (
    <>
      <DialogHeader>
        <DialogTitle className="flex items-center gap-2">
          {job.state === 'done' ? (
            <CircleCheck className="size-5 text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
          ) : job.state === 'failed' ? (
            <TriangleAlert className="size-5 text-destructive" aria-hidden="true" />
          ) : (
            <LoaderCircle className="size-5 text-muted-foreground motion-safe:animate-spin" aria-hidden="true" />
          )}
          {title}
        </DialogTitle>
        <DialogDescription>
          {job.state === 'done'
            ? t('Opening the panel of {profile}…', { profile: job.profile })
            : job.state === 'failed'
              ? t('Nothing else was changed on this computer. Fix the cause and try again.')
              : t('Profile {profile}. This takes a minute when agentport is downloaded.', { profile: job.profile })}
        </DialogDescription>
      </DialogHeader>
      <div
        ref={log}
        className="max-h-56 min-h-28 overflow-y-auto rounded-md border bg-muted/40 px-3 py-2 font-mono text-xs leading-relaxed"
        role="log"
        aria-live="polite"
      >
        {lines.length === 0 ? (
          <p className="text-muted-foreground">{t('Checking SSH access…')}</p>
        ) : (
          lines.map((line, index) => (
            <p key={index} className="break-words">
              {line}
            </p>
          ))
        )}
      </div>
      {job.state === 'waiting' && job.prompt && <PromptForm job={job} />}
      {job.state === 'failed' && job.error && (
        <p className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 font-mono text-xs leading-relaxed text-destructive">
          {job.error}
        </p>
      )}
      <DialogFooter>
        {job.state === 'failed' && (
          <>
            <Button variant="outline" onClick={onClose}>
              {t('Close')}
            </Button>
            <Button onClick={onRetry}>{t('Try again')}</Button>
          </>
        )}
        {job.state === 'done' && job.url && <Button onClick={() => navigate(job.url!)}>{t('Open the panel')}</Button>}
      </DialogFooter>
    </>
  )
}

// PromptForm relays the question ssh asks (a password, or a new host key) to
// the person. The answer goes to ssh on this computer and is not kept.
function PromptForm({ job }: { job: SetupJob }) {
  const { t } = useI18n()
  const [value, setValue] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function send(body: { answer: string } | { cancel: true }) {
    setBusy(true)
    setError('')
    try {
      await connectApi.answer(job.id, body)
      setValue('')
    } catch (failure) {
      setError(errorText(failure))
    } finally {
      setBusy(false)
    }
  }

  return (
    <form
      className="grid gap-2 rounded-md border border-amber-500/30 bg-amber-500/5 p-3"
      onSubmit={(event) => {
        event.preventDefault()
        void send({ answer: value })
      }}
    >
      <Label htmlFor="setup-prompt" className="font-mono text-xs">
        {job.prompt}
      </Label>
      <div className="flex gap-2">
        <Input
          id="setup-prompt"
          type={job.secret ? 'password' : 'text'}
          value={value}
          onChange={(event) => setValue(event.target.value)}
          autoComplete="off"
          autoFocus
          disabled={busy}
        />
        <Button type="submit" disabled={busy}>
          {t('Send')}
        </Button>
        <Button type="button" variant="outline" disabled={busy} onClick={() => void send({ cancel: true })}>
          {t('Cancel')}
        </Button>
      </div>
      <p className="text-xs text-muted-foreground">
        {t('ssh on this computer asks this. The answer goes only to ssh and is not saved.')}
      </p>
      {error && <p className="text-xs text-destructive">{error}</p>}
    </form>
  )
}
