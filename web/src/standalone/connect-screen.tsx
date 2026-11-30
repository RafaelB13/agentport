import { useCallback, useEffect, useState, type FormEvent, type ReactNode } from 'react'
import { ArrowRight, History, LoaderCircle, Play, RotateCw, Search, ServerCog, ShieldCheck } from 'lucide-react'
import { toast } from 'sonner'
import { EmptyState, ListCard } from '@/components/ports/common'
import { Tip } from '@/components/tip'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { ScrollArea } from '@/components/ui/scroll-area'
import { errorText } from '@/lib/api'
import { useI18n } from '@/lib/i18n'
import type { ProfileEntry } from '@/lib/types'
import { cn } from '@/lib/utils'
import { address, connectApi, navigate, type Source, type Suggestion, type Target, type TestResult } from './connect-api'
import { SetupDialog, type SetupRequest } from './setup-dialog'
import { TestBadge } from './test-badge'

type Tests = Record<string, TestResult | 'testing'>

// ConnectScreen lists the servers this computer knows, tests them and sets one
// up. Typing user@host does the same for a server it does not list.
export function ConnectScreen() {
  const { t } = useI18n()
  const [list, setList] = useState<Suggestion[]>([])
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState('')
  const [history, setHistory] = useState(false)
  const [tests, setTests] = useState<Tests>({})
  const [typed, setTyped] = useState('')
  const [profiles, setProfiles] = useState<ProfileEntry[]>([])
  const [setup, setSetup] = useState<SetupRequest | null>(null)

  const load = useCallback(async (withHistory: boolean) => {
    setLoading(true)
    setLoadError('')
    try {
      const result = await connectApi.suggestions(withHistory)
      setList(result.suggestions)
    } catch (error) {
      setLoadError(errorText(error))
    } finally {
      setLoading(false)
    }
  }, [])

  const loadProfiles = useCallback(async () => {
    try {
      setProfiles((await connectApi.profiles()).profiles)
    } catch {
      // The list of saved servers is a convenience; the screen works without it.
    }
  }, [])

  useEffect(() => {
    void load(history)
  }, [history, load])

  useEffect(() => {
    void loadProfiles()
  }, [loadProfiles])

  async function test(key: string, target: Target) {
    setTests((current) => ({ ...current, [key]: 'testing' }))
    try {
      const result = await connectApi.test(target)
      setTests((current) => ({ ...current, [key]: result }))
    } catch (error) {
      setTests((current) => {
        const next = { ...current }
        delete next[key]
        return next
      })
      toast.error(errorText(error))
    }
  }

  const typedKey = 'typed:' + typed.trim()
  const typedResult = tests[typedKey]

  function submitTyped(event: FormEvent) {
    event.preventDefault()
    if (typed.trim()) void test(typedKey, { destination: typed.trim() })
  }

  function setUpTyped() {
    const server = typed.trim()
    if (!server) return
    const host = server.replace(/^ssh:\/\//, '').split('@').pop() ?? server
    const result = typedResult !== 'testing' ? typedResult : undefined
    setSetup({ target: { destination: server }, server, profile: profileName(host), test: result })
  }

  return (
    <div className="mx-auto flex min-h-0 w-full max-w-screen-xl flex-1 flex-col gap-4 px-4 py-4 sm:px-6 sm:py-5">
      <div className="flex shrink-0 flex-col gap-1">
        <h1 className="text-xl font-semibold tracking-tight">{t('Connect to a server')}</h1>
        <p className="max-w-3xl text-sm leading-relaxed text-muted-foreground">
          {t('These are the servers this computer already knows. Test one to see whether its key works, then set it up. Nothing is sent anywhere until you test or set up a server.')}
        </p>
      </div>

      <Card className="shrink-0 rounded-lg p-3 shadow-sm sm:px-4">
        <form onSubmit={submitTyped} className="flex flex-col gap-2 sm:flex-row sm:items-center">
          <Label htmlFor="connect-typed" className="shrink-0 text-sm font-semibold">
            {t('Another server')}
          </Label>
          <div className="relative min-w-0 flex-1">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
            <Input
              id="connect-typed"
              value={typed}
              onChange={(event) => setTyped(event.target.value)}
              placeholder={t('user@host, user@host:port or an alias')}
              className="pl-8 font-mono"
              autoComplete="off"
              spellCheck={false}
            />
          </div>
          <div className="flex shrink-0 items-center gap-2">
            <TestBadge result={typedResult === 'testing' ? undefined : typedResult} testing={typedResult === 'testing'} />
            <Button type="submit" variant="outline" disabled={!typed.trim() || typedResult === 'testing'}>
              {t('Test')}
            </Button>
            <Button type="button" disabled={!typed.trim()} onClick={setUpTyped}>
              {t('Set up')}
            </Button>
          </div>
        </form>
      </Card>

      <div className="grid min-h-0 flex-1 gap-4 lg:grid-cols-[minmax(0,1fr)_19rem]">
        <ListCard className="min-h-80">
          <div className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-2 border-b px-3 py-2.5 sm:px-4">
            <h2 className="flex items-center gap-2 text-sm font-semibold">
              {t('Found on this computer')}
              <span className="rounded-md bg-muted-foreground/10 px-1.5 py-px text-xs tabular-nums text-muted-foreground">{list.length}</span>
            </h2>
            <div className="ml-auto flex items-center gap-2">
              <Tip
                side="top"
                label={
                  <span className="block max-w-xs">
                    {t('Reads ~/.zsh_history and ~/.bash_history to find ssh user@host commands. Only the hosts are shown; nothing is sent or saved.')}
                  </span>
                }
              >
                <div className="flex items-center gap-2">
                  <Checkbox id="connect-history" checked={history} onCheckedChange={(checked) => setHistory(checked === true)} />
                  <Label htmlFor="connect-history" className="cursor-pointer text-sm font-medium">
                    {t('Also search my shell history')}
                  </Label>
                </div>
              </Tip>
              <Tip label={t('Look again')}>
                <Button variant="ghost" size="icon" className="size-8 text-muted-foreground" aria-label={t('Look again')} onClick={() => void load(history)} disabled={loading}>
                  <RotateCw className={cn(loading && 'motion-safe:animate-spin')} />
                </Button>
              </Tip>
            </div>
          </div>
          {loading && !list.length ? (
            <EmptyState icon={<LoaderCircle className="motion-safe:animate-spin" />}>{t('Looking for servers on this computer…')}</EmptyState>
          ) : loadError ? (
            <EmptyState icon={<ServerCog />}>{t('The list could not be read: {error}', { error: loadError })}</EmptyState>
          ) : !list.length ? (
            <EmptyState icon={<ServerCog />}>
              {t('No servers were found in ~/.ssh/config, VS Code or the ssh sessions open now. Type one above.')}
            </EmptyState>
          ) : (
            <ScrollArea className="min-h-0 flex-1">
              {list.map((suggestion) => (
                <SuggestionRow
                  key={suggestion.id}
                  suggestion={suggestion}
                  test={tests[suggestion.id]}
                  onTest={() => void test(suggestion.id, { id: suggestion.id })}
                  onSetUp={() => {
                    const result = tests[suggestion.id]
                    setSetup({
                      target: { id: suggestion.id },
                      server: suggestion.name,
                      profile: suggestion.suggested_profile || profileName(suggestion.name),
                      test: result === 'testing' ? undefined : result,
                    })
                  }}
                />
              ))}
            </ScrollArea>
          )}
        </ListCard>
        <SavedServers profiles={profiles} />
      </div>

      <SetupDialog
        request={setup}
        existingProfiles={profiles.map((p) => p.name)}
        onClose={() => {
          setSetup(null)
          void loadProfiles()
        }}
      />
    </div>
  )
}

// profileName turns a host into a profile name the Companion accepts.
function profileName(host: string): string {
  const name = host
    .replace(/[^A-Za-z0-9_-]+/g, '-')
    .replace(/^[-_]+|[-_]+$/g, '')
    .slice(0, 64)
  return name || 'server'
}

function SourceBadges({ sources }: { sources: Source[] }) {
  const { t } = useI18n()
  return (
    <>
      {sources.map((source) => {
        switch (source) {
          case 'live':
            return (
              <Badge key={source} variant="success" className="gap-1 px-1.5 py-0 text-[11px] font-medium">
                <span className="size-1.5 rounded-full bg-emerald-500" aria-hidden="true" />
                {t('connected now')}
              </Badge>
            )
          case 'ssh_config':
            return <SourceBadge key={source}>{t('SSH config')}</SourceBadge>
          case 'vscode':
            return <SourceBadge key={source}>{t('VS Code')}</SourceBadge>
          case 'putty':
            return <SourceBadge key={source}>{t('PuTTY')}</SourceBadge>
          case 'history':
            return (
              <SourceBadge key={source}>
                <History className="size-3" aria-hidden="true" />
                {t('History')}
              </SourceBadge>
            )
          default:
            return null
        }
      })}
    </>
  )
}

function SourceBadge({ children }: { children: ReactNode }) {
  return (
    <Badge variant="muted" className="gap-1 px-1.5 py-0 text-[11px] font-medium">
      {children}
    </Badge>
  )
}

function SuggestionRow({
  suggestion: s,
  test,
  onTest,
  onSetUp,
}: {
  suggestion: Suggestion
  test?: TestResult | 'testing'
  onTest: () => void
  onSetUp: () => void
}) {
  const { t } = useI18n()
  const where = address(s)
  const details = [
    where && where !== s.name ? where : '',
    s.identity_file ? t('key {path}', { path: s.identity_file }) : '',
    s.proxy_jump ? t('via {host}', { host: s.proxy_jump }) : '',
  ].filter(Boolean)
  const result = test === 'testing' ? undefined : test
  const blocked = s.setup_blocked
    ? t('This host needs its jump host, which only ~/.ssh/config can carry. Add it there to set it up.')
    : result?.outcome === 'host_changed'
      ? t('The server\'s host key changed. Check it before you set it up.')
      : ''

  return (
    <div className="grid grid-cols-[minmax(0,1fr)] items-center gap-x-4 gap-y-2 border-b px-3 py-2.5 last:border-b-0 hover:bg-muted/30 sm:px-4 md:grid-cols-[minmax(0,1fr)_auto]">
      <div className="min-w-0">
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          <span
            className={cn('size-2 shrink-0 rounded-full', s.connected ? 'bg-emerald-500' : 'bg-muted-foreground/30')}
            aria-hidden="true"
          />
          <span className="min-w-0 truncate font-mono text-sm font-semibold" title={s.destination}>
            {s.name}
          </span>
          <SourceBadges sources={s.sources} />
          {s.profile && (
            <Badge variant="info" className="px-1.5 py-0 text-[11px] font-medium">
              {t('profile {name}', { name: s.profile })}
            </Badge>
          )}
        </div>
        {details.length > 0 && (
          <p className="mt-0.5 truncate pl-3.5 font-mono text-[13px] text-muted-foreground" title={details.join(' · ')}>
            {details.join(' · ')}
          </p>
        )}
      </div>
      <div className="flex items-center justify-end gap-2 pl-3.5 md:pl-0">
        <TestBadge result={result} testing={test === 'testing'} className="max-w-[16rem]" />
        <Button variant="outline" size="sm" onClick={onTest} disabled={test === 'testing'}>
          {t('Test')}
        </Button>
        {blocked ? (
          <Tip side="left" label={<span className="block max-w-xs">{blocked}</span>}>
            <span tabIndex={0}>
              <Button size="sm" disabled>
                {t('Set up')}
              </Button>
            </span>
          </Tip>
        ) : (
          <Button size="sm" onClick={onSetUp}>
            {t('Set up')}
          </Button>
        )}
      </div>
    </div>
  )
}

// SavedServers lists the profiles already set up on this computer and opens
// their panels.
function SavedServers({ profiles }: { profiles: ProfileEntry[] }) {
  const { t } = useI18n()
  const [opening, setOpening] = useState('')

  async function open(profile: ProfileEntry) {
    setOpening(profile.name)
    try {
      navigate((await connectApi.openProfile(profile.name)).url)
    } catch (error) {
      toast.error(errorText(error))
      setOpening('')
    }
  }

  return (
    <div className="flex min-h-0 flex-col gap-4">
      <Card className="flex min-h-0 flex-col overflow-hidden rounded-lg shadow-sm">
        <h2 className="shrink-0 border-b px-4 py-2.5 text-sm font-semibold">{t('Servers on this computer')}</h2>
        {profiles.length === 0 ? (
          <p className="px-4 py-3 text-sm text-muted-foreground">{t('No servers are set up yet.')}</p>
        ) : (
          <ScrollArea className="min-h-0">
            {profiles.map((p) => (
              <div key={p.name} className="flex items-center gap-2.5 border-b px-4 py-2 last:border-b-0">
                <span className={cn('size-2 shrink-0 rounded-full', p.running ? 'bg-emerald-500' : 'bg-muted-foreground/40')} aria-hidden="true" />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-sm font-semibold">{p.name}</span>
                  <span className="block truncate font-mono text-xs text-muted-foreground">{p.destination}</span>
                </span>
                <Button
                  variant="ghost"
                  size="sm"
                  className="shrink-0 gap-1"
                  disabled={opening !== ''}
                  onClick={() => void open(p)}
                >
                  {opening === p.name ? (
                    <LoaderCircle className="motion-safe:animate-spin" />
                  ) : p.running ? (
                    <ArrowRight />
                  ) : (
                    <Play />
                  )}
                  {p.running ? t('Open panel') : t('Start')}
                </Button>
              </div>
            ))}
          </ScrollArea>
        )}
      </Card>
      <Card className="shrink-0 rounded-lg px-4 py-3 shadow-sm">
        <h2 className="flex items-center gap-2 text-sm font-semibold">
          <ShieldCheck className="size-4 text-muted-foreground" aria-hidden="true" />
          {t('What this screen reads')}
        </h2>
        <p className="mt-1.5 text-xs leading-relaxed text-muted-foreground">
          {t('~/.ssh/config and its Include files, the Remote-SSH settings of VS Code, the ssh processes running now and, on Windows, PuTTY\'s saved sessions. known_hosts is not read. The shell history is read only when you tick the option.')}
        </p>
      </Card>
    </div>
  )
}
