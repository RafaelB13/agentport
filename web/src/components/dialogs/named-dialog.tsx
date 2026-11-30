import { useState } from 'react'
import { CircleAlert, CircleCheck, CircleDashed, Copy } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { copyText } from '@/lib/clipboard'
import { useI18n } from '@/lib/i18n'
import { hostsLines, namedExample } from '@/lib/named'
import { usePanel } from '@/lib/panel'
import type { NamedStatus } from '@/lib/types'
import { cn } from '@/lib/utils'

export function NamedDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  return (
    <Dialog open={open} onOpenChange={(next) => !next && onClose()}>
      {open && <NamedForm onClose={onClose} />}
    </Dialog>
  )
}

// NamedState is the one-line proxy status: serving, off, or why it is not running.
export function NamedState({ named, className }: { named: NamedStatus | undefined; className?: string }) {
  const { t } = useI18n()
  if (!named?.enabled) {
    return (
      <p className={cn('flex items-start gap-2 text-sm text-muted-foreground', className)}>
        <CircleDashed className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
        {t('Named addresses are off. Ports open at localhost:<port>.')}
      </p>
    )
  }
  if (!named.running) {
    return (
      <p className={cn('flex items-start gap-2 text-sm text-destructive', className)}>
        <CircleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
        <span className="min-w-0 break-words">{t('The proxy is not running: {error}', { error: named.error || '—' })}</span>
      </p>
    )
  }
  return (
    <p className={cn('flex items-start gap-2 text-sm', className)}>
      <CircleCheck className="mt-0.5 size-4 shrink-0 text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
      <span className="min-w-0 break-words">
        {t('Proxy on port {port}, listening on {addresses}.', {
          port: named.port ?? '—',
          addresses: (named.addresses || []).join(', ') || '127.0.0.1',
        })}
      </span>
    </p>
  )
}

function NamedForm({ onClose }: { onClose: () => void }) {
  const { t } = useI18n()
  const panel = usePanel()
  const named = panel.status?.named
  const enabled = panel.settings.named_addresses
  const [port, setPort] = useState(String(named?.fallback_port || 47080))
  const value = Number(port)
  const portValid = /^\d+$/.test(port.trim()) && value >= 1024 && value <= 65535
  const portChanged = portValid && value !== named?.fallback_port
  const hosts = named?.hosts || []
  const example = namedExample(named)

  return (
    <DialogContent className="sm:max-w-lg">
      <DialogHeader>
        <DialogTitle>{t('Named addresses')}</DialogTitle>
        <DialogDescription>
          {t('Each open port gets an address like {example}, served by a local proxy on this machine.', { example })}
        </DialogDescription>
      </DialogHeader>
      <div className="grid gap-5">
        <div className="grid gap-2">
          <div className="flex items-center gap-2">
            <Checkbox
              id="named-enabled"
              checked={enabled}
              onCheckedChange={(checked) => void panel.saveSettings({ named_addresses: checked === true })}
            />
            <Label htmlFor="named-enabled" className="font-medium">
              {t('Use named addresses')}
            </Label>
          </div>
          <NamedState named={named} className="pl-6" />
          {named?.running && named.port !== 80 && named.preferred_error && (
            <p className="pl-6 text-xs text-muted-foreground">
              {t('Port 80 needs administrator rights on a loopback address, so the proxy uses port {port}.', { port: named.port ?? '' })}
            </p>
          )}
        </div>

        <div className="grid gap-1">
          <div className="flex items-center gap-2">
            <Checkbox
              id="named-rewrite"
              checked={panel.settings.rewrite_host}
              disabled={!enabled}
              onCheckedChange={(checked) => void panel.saveSettings({ rewrite_host: checked === true })}
            />
            <Label htmlFor="named-rewrite" className="font-medium">
              {t('Send Host as localhost:<port>')}
            </Label>
          </div>
          <p className="pl-6 text-xs text-muted-foreground">
            {t('For dev servers that only accept localhost. The original host goes in X-Forwarded-Host.')}
          </p>
        </div>

        <form
          className="grid gap-1.5"
          onSubmit={(event) => {
            event.preventDefault()
            if (portChanged) void panel.setProxyPort(value)
          }}
        >
          <Label htmlFor="named-port">{t('Fallback port')}</Label>
          <div className="flex items-center gap-2">
            <Input
              id="named-port"
              className="w-28 font-mono"
              inputMode="numeric"
              maxLength={5}
              value={port}
              aria-invalid={!portValid}
              onChange={(event) => setPort(event.target.value)}
            />
            <Button type="submit" variant="outline" size="sm" disabled={!portChanged}>
              {t('Save port')}
            </Button>
          </div>
          <p className={cn('text-xs', portValid ? 'text-muted-foreground' : 'text-destructive')}>
            {portValid
              ? t('Used when port 80 is not available. It applies to every server on this machine.')
              : t('Use a port between 1024 and 65535.')}
          </p>
        </form>

        <div className="grid gap-2 rounded-md border bg-muted/40 p-3">
          <p className="text-xs text-muted-foreground">
            {t('Chrome, Firefox, Safari and curl find *.localhost addresses by themselves. For other programs, add these lines to /etc/hosts yourself (sudo), or run agentport hosts.')}
          </p>
          {hosts.length > 0 && (
            <>
              <pre className="max-h-32 overflow-auto rounded bg-background px-2 py-1.5 font-mono text-[11.5px] leading-relaxed">
                {hostsLines(hosts)}
              </pre>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                className="h-7 w-fit gap-1.5 px-2 text-xs"
                onClick={() => void copyText(t, hostsLines(hosts) + '\n')}
              >
                <Copy className="size-3.5" />
                {t('Copy lines')}
              </Button>
            </>
          )}
        </div>
      </div>
      <DialogFooter>
        <Button type="button" onClick={onClose}>
          {t('Close')}
        </Button>
      </DialogFooter>
    </DialogContent>
  )
}
