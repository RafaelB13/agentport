import { useEffect, useMemo, useState } from 'react'
import { Plus, Trash2, X } from 'lucide-react'
import { Button } from '@/components/ui/button'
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
import { ScrollArea } from '@/components/ui/scroll-area'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { useI18n } from '@/lib/i18n'
import { usePanel } from '@/lib/panel'
import {
  PRESET_ENTRIES_MAX,
  PRESET_NAME_MAX,
  sameName,
  usePresets,
  validPresetName,
  type PresetEditOptions,
} from '@/lib/presets'
import { serviceName } from '@/lib/service'
import type { Duration, PresetEntry } from '@/lib/types'
import { useConfirmDeletePreset } from './use-confirm-delete'

const SESSION = 'session'

// Row is an entry being edited: the local port is text until it is saved.
interface Row {
  remote: number
  local: string
  label: string
  path: string
}

function rowOf(e: PresetEntry): Row {
  return { remote: e.remote_port, local: e.local_port ? String(e.local_port) : '', label: e.label || '', path: e.path || '' }
}

function validPort(text: string): boolean {
  if (!/^\d{1,5}$/.test(text)) return false
  const n = Number(text)
  return n >= 1 && n <= 65535
}

export function PresetDialog({ options, onClose }: { options: PresetEditOptions | null; onClose: () => void }) {
  return (
    <Dialog open={options !== null} onOpenChange={(open) => !open && onClose()}>
      {options && <PresetForm key={options.preset?.name ?? 'new'} options={options} onClose={onClose} />}
    </Dialog>
  )
}

function PresetForm({ options: o, onClose }: { options: PresetEditOptions; onClose: () => void }) {
  const { t } = useI18n()
  const panel = usePanel()
  const presets = usePresets()
  const confirmDelete = useConfirmDeletePreset()
  const original = o.preset
  const [name, setName] = useState(original?.name ?? o.name ?? '')
  const [rows, setRows] = useState<Row[]>(() => (original?.entries ?? o.entries ?? []).map(rowOf))
  const [duration, setDuration] = useState<string>(original?.duration || SESSION)
  const [adding, setAdding] = useState('')
  const [busy, setBusy] = useState(false)

  // The server's listening ports feed the "add a detected port" list.
  const { loadDetected, portInfo } = panel
  useEffect(() => {
    void loadDetected(false)
  }, [loadDetected])

  const taken = useMemo(() => new Set(rows.map((r) => r.remote)), [rows])
  const choices = useMemo(() => {
    const ports = new Map<number, string>()
    for (const [port, info] of portInfo) ports.set(port, serviceName(info) || info.process || '')
    for (const f of panel.forwards) if (!ports.has(f.remote_port)) ports.set(f.remote_port, f.label || '')
    return [...ports].filter(([port]) => !taken.has(port)).sort((a, b) => a[0] - b[0])
  }, [portInfo, panel.forwards, taken])

  const trimmed = name.trim()
  const duplicate = presets.presets.some((p) => sameName(p.name, trimmed) && (!original || !sameName(p.name, original.name)))
  const nameError = !trimmed
    ? ''
    : !validPresetName(trimmed)
      ? t('Use up to {n} letters, digits, spaces, -, _ or ., starting and ending with a letter or digit.', { n: PRESET_NAME_MAX })
      : duplicate
        ? t('A preset with this name already exists.')
        : ''
  const badRow = rows.find((r) => (r.local !== '' && !validPort(r.local)) || (r.path !== '' && !r.path.startsWith('/')))
  const full = rows.length >= PRESET_ENTRIES_MAX
  const addError = adding !== '' && !validPort(adding) ? t('Use a number between 1 and 65535.') : adding !== '' && taken.has(Number(adding)) ? t('This port is already in the preset.') : ''
  const canSave = Boolean(trimmed) && !nameError && rows.length > 0 && !badRow && !busy

  function addPort(port: number, label = '') {
    if (!Number.isInteger(port) || port < 1 || port > 65535 || taken.has(port) || full) return
    setRows((current) => [...current, { remote: port, local: '', label, path: '' }])
  }

  function update(index: number, patch: Partial<Row>) {
    setRows((current) => current.map((r, i) => (i === index ? { ...r, ...patch } : r)))
  }

  async function save() {
    if (!canSave) return
    setBusy(true)
    const entries: PresetEntry[] = rows.map((r) => {
      const e: PresetEntry = { remote_port: r.remote }
      if (r.local && Number(r.local) !== r.remote) e.local_port = Number(r.local)
      if (r.label.trim()) e.label = r.label.trim()
      if (r.path.trim()) e.path = r.path.trim()
      return e
    })
    const ok = await presets.save(
      { name: trimmed, entries, duration: duration === SESSION ? '' : (duration as Duration) },
      original,
    )
    setBusy(false)
    if (ok) onClose()
  }

  return (
    <DialogContent className="gap-5 sm:max-w-xl">
      <DialogHeader>
        <DialogTitle className="text-base">
          {original ? t('Edit preset {name}', { name: original.name }) : t('New preset')}
        </DialogTitle>
        <DialogDescription>
          {t('A preset opens and closes a group of ports together. The ports it opens get its name as their group.')}
        </DialogDescription>
      </DialogHeader>
      <form
        className="grid gap-4"
        onSubmit={(event) => {
          event.preventDefault()
          void save()
        }}
      >
        <div className="grid gap-1.5 sm:grid-cols-[minmax(0,1fr)_11rem] sm:gap-3">
          <div className="grid gap-1.5">
            <Label htmlFor="preset-name">{t('Name')}</Label>
            <Input
              id="preset-name"
              value={name}
              maxLength={PRESET_NAME_MAX}
              placeholder={t('e.g. shop')}
              autoFocus
              aria-invalid={Boolean(nameError)}
              onChange={(e) => setName(e.target.value)}
            />
          </div>
          <div className="grid gap-1.5">
            <Label htmlFor="preset-duration">{t('Keep the ports for')}</Label>
            <Select value={duration} onValueChange={setDuration}>
              <SelectTrigger id="preset-duration" aria-label={t('How long to keep the ports open')}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={SESSION}>{t('This session')}</SelectItem>
                <SelectItem value="1h">{t('1 hour')}</SelectItem>
                <SelectItem value="pin">{t('Until I close it')}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          {nameError && <p className="text-xs text-destructive sm:col-span-2">{nameError}</p>}
        </div>

        <div className="grid gap-2">
          <div className="flex items-baseline justify-between">
            <Label>{t('Ports')}</Label>
            <span className="text-xs tabular-nums text-muted-foreground">
              {rows.length}/{PRESET_ENTRIES_MAX}
            </span>
          </div>
          <div className="overflow-hidden rounded-md border">
            <div className="grid grid-cols-[4.5rem_5.5rem_minmax(0,1fr)_2rem] items-center gap-2 border-b bg-muted/50 px-2.5 py-1.5 text-xs font-medium text-muted-foreground">
              <span>{t('Server')}</span>
              <span>{t('Local')}</span>
              <span>{t('Name')}</span>
              <span className="sr-only">{t('Remove')}</span>
            </div>
            <ScrollArea className="max-h-56">
              {!rows.length && (
                <p className="px-3 py-6 text-center text-sm text-muted-foreground">{t('No ports yet. Add one below.')}</p>
              )}
              {rows.map((r, index) => (
                <div
                  key={r.remote}
                  className="grid grid-cols-[4.5rem_5.5rem_minmax(0,1fr)_2rem] items-center gap-2 border-b px-2.5 py-1.5 last:border-b-0"
                >
                  <span className="font-mono text-sm font-semibold tabular-nums">:{r.remote}</span>
                  <Input
                    className="h-8 px-2 font-mono text-xs"
                    inputMode="numeric"
                    maxLength={5}
                    placeholder={String(r.remote)}
                    value={r.local}
                    aria-label={t('Local port for :{port}', { port: r.remote })}
                    aria-invalid={r.local !== '' && !validPort(r.local)}
                    onChange={(e) => update(index, { local: e.target.value.trim() })}
                  />
                  <Input
                    className="h-8 px-2 text-xs"
                    maxLength={64}
                    placeholder={serviceName(portInfo.get(r.remote)) || t('No name')}
                    value={r.label}
                    aria-label={t('Name for :{port}', { port: r.remote })}
                    onChange={(e) => update(index, { label: e.target.value })}
                  />
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    className="size-8 text-muted-foreground hover:text-destructive"
                    aria-label={t('Remove :{port}', { port: r.remote })}
                    onClick={() => setRows((current) => current.filter((_, i) => i !== index))}
                  >
                    <X />
                  </Button>
                </div>
              ))}
            </ScrollArea>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Select
              value=""
              disabled={full || !choices.length}
              onValueChange={(value) => {
                const port = Number(value)
                addPort(port, choices.find(([p]) => p === port)?.[1] || '')
              }}
            >
              <SelectTrigger className="h-8 w-auto min-w-48 flex-1 text-[13px] sm:flex-none" aria-label={t('Add a detected port')}>
                <SelectValue placeholder={choices.length ? t('Add a detected port') : t('No other detected port')} />
              </SelectTrigger>
              <SelectContent>
                {choices.map(([port, label]) => (
                  <SelectItem key={port} value={String(port)}>
                    <span className="font-mono text-xs">:{port}</span>
                    {label && <span className="ml-2 text-xs text-muted-foreground">{label}</span>}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <div className="flex items-center gap-1.5">
              <Input
                className="h-8 w-24 font-mono text-xs"
                inputMode="numeric"
                maxLength={5}
                placeholder={t('Port')}
                value={adding}
                disabled={full}
                aria-label={t('Port number to add')}
                aria-invalid={Boolean(addError)}
                onChange={(e) => setAdding(e.target.value.trim())}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault()
                    if (!addError && adding) {
                      addPort(Number(adding))
                      setAdding('')
                    }
                  }
                }}
              />
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="h-8"
                disabled={!adding || Boolean(addError) || full}
                onClick={() => {
                  addPort(Number(adding))
                  setAdding('')
                }}
              >
                <Plus />
                {t('Add')}
              </Button>
            </div>
          </div>
          {(addError || badRow) && (
            <p className="text-xs text-destructive">
              {addError || t('Check the local ports: use a number between 1 and 65535.')}
            </p>
          )}
        </div>

        <DialogFooter className="gap-2 sm:items-center sm:justify-between sm:gap-0">
          {original ? (
            <Button
              type="button"
              variant="ghost"
              className="text-destructive hover:bg-destructive/10 hover:text-destructive sm:mr-auto"
              onClick={() => {
                onClose()
                confirmDelete(original)
              }}
            >
              <Trash2 />
              {t('Delete preset')}
            </Button>
          ) : (
            <span />
          )}
          <div className="flex flex-col-reverse gap-2 sm:flex-row">
            <Button type="button" variant="outline" onClick={onClose}>
              {t('Cancel')}
            </Button>
            <Button type="submit" disabled={!canSave}>
              {original ? t('Save') : t('Save preset')}
            </Button>
          </div>
        </DialogFooter>
      </form>
    </DialogContent>
  )
}
