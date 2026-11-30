import { useState } from 'react'
import { Layers, MoreHorizontal, Pencil, Play, Plus, Square, Trash2 } from 'lucide-react'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Tip } from '@/components/tip'
import { useDialogs } from '@/lib/dialogs'
import { useI18n } from '@/lib/i18n'
import { usePresets } from '@/lib/presets'
import type { Preset } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useConfirmDeletePreset } from './use-confirm-delete'

// PresetsBar is the row of saved presets above the open ports: one chip per
// preset, whose button opens it (or closes it when all its ports are open),
// and a menu to edit or delete it. It shows only when presets exist.
export function PresetsBar() {
  const { t } = useI18n()
  const presets = usePresets()
  const dialogs = useDialogs()
  if (!presets.presets.length) return null
  return (
    <section aria-label={t('Presets')} className="flex shrink-0 flex-wrap items-center gap-2">
      <span className="flex items-center gap-1.5 text-[13px] font-medium text-muted-foreground">
        <Layers className="size-4" aria-hidden="true" />
        {t('Presets')}
      </span>
      {presets.presets.map((preset) => (
        <PresetChip key={preset.name} preset={preset} />
      ))}
      <Tip label={t('New preset')}>
        <Button
          variant="ghost"
          size="icon"
          className="size-8 text-muted-foreground"
          aria-label={t('New preset')}
          onClick={() => dialogs.editPreset({})}
        >
          <Plus />
        </Button>
      </Tip>
    </section>
  )
}

function PresetChip({ preset }: { preset: Preset }) {
  const { t } = useI18n()
  const presets = usePresets()
  const dialogs = useDialogs()
  const confirmDelete = useConfirmDeletePreset()
  const [busy, setBusy] = useState(false)
  const { open, state } = presets.statusOf(preset)
  const total = preset.entries.length
  const isOpen = state === 'open'
  const ports = preset.entries.map((e) => ':' + e.remote_port).join(' · ')

  async function run(action: (p: Preset) => Promise<void>) {
    setBusy(true)
    try {
      await action(preset)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div
      className={cn(
        'flex h-8 items-center rounded-md border bg-card shadow-sm transition-colors',
        state !== 'closed' && 'border-emerald-500/40 bg-emerald-500/[0.06]',
      )}
    >
      <Tip label={(isOpen ? t('Close {name}', { name: preset.name }) : t('Open {name}', { name: preset.name })) + ' — ' + ports}>
        <button
          type="button"
          disabled={busy}
          aria-pressed={isOpen}
          className="flex h-full min-w-0 items-center gap-2 rounded-l-md pl-2.5 pr-2 text-[13px] font-medium transition-colors hover:bg-foreground/[0.05] focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring disabled:opacity-60"
          onClick={() => void run(presets.toggle)}
        >
          {isOpen ? (
            <Square className="size-3 shrink-0 fill-current text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
          ) : (
            <Play className="size-3 shrink-0 fill-current text-muted-foreground" aria-hidden="true" />
          )}
          <span className="max-w-40 truncate">{preset.name}</span>
          <span
            className={cn(
              'rounded px-1 text-xs tabular-nums',
              state === 'closed' ? 'text-muted-foreground' : 'text-emerald-700 dark:text-emerald-400',
            )}
          >
            {open.length}/{total}
          </span>
        </button>
      </Tip>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <button
            type="button"
            className="flex h-full items-center rounded-r-md border-l px-1.5 text-muted-foreground transition-colors hover:bg-foreground/[0.05] hover:text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring"
            aria-label={t('Actions for {name}', { name: preset.name })}
          >
            <MoreHorizontal className="size-4" />
          </button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start" className="w-52">
          <DropdownMenuLabel className="truncate font-mono text-xs font-normal text-muted-foreground">{ports}</DropdownMenuLabel>
          <DropdownMenuSeparator />
          {state !== 'open' && (
            <DropdownMenuItem onSelect={() => void run(presets.open)}>
              <Play />
              {state === 'partial' ? t('Open the rest') : t('Open')}
            </DropdownMenuItem>
          )}
          {state !== 'closed' && (
            <DropdownMenuItem onSelect={() => void run(presets.close)}>
              <Square />
              {t('Close')}
            </DropdownMenuItem>
          )}
          <DropdownMenuItem onSelect={() => dialogs.editPreset({ preset })}>
            <Pencil />
            {t('Edit')}
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          <DropdownMenuItem className="text-destructive focus:text-destructive" onSelect={() => confirmDelete(preset)}>
            <Trash2 />
            {t('Delete')}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  )
}
