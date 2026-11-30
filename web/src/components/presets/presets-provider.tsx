import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import { errorText, portsApi } from '@/lib/api'
import { useI18n, type Translate } from '@/lib/i18n'
import { usePanel } from '@/lib/panel'
import { presetStatus, PresetsContext, type PresetInput, type Presets } from '@/lib/presets'
import type { Preset, PresetPortResult } from '@/lib/types'

function presetPath(name: string): string {
  return '/presets/' + encodeURIComponent(name)
}

// PresetsProvider keeps the profile's saved presets and opens, closes and
// changes them. The list is read again whenever the panel's state is, which
// the Companion signals after every preset change too.
export function PresetsProvider({ children }: { children: ReactNode }) {
  const { t: translateNow } = useI18n()
  const tRef = useRef(translateNow)
  tRef.current = translateNow
  const t = useCallback<Translate>((key, vars) => tRef.current(key, vars), [])
  const panel = usePanel()
  const [presets, setPresets] = useState<Preset[]>([])

  const load = useCallback(async () => {
    try {
      const data = await portsApi<{ presets: Preset[] | null }>('GET', '/presets')
      setPresets(data.presets || [])
    } catch {
      // An older Companion has no presets; keep what is shown.
    }
  }, [])

  const { forwards, loadState } = panel
  useEffect(() => {
    void load()
  }, [load, forwards])

  const statusOf = useCallback((preset: Preset) => presetStatus(preset, forwards), [forwards])

  const open = useCallback(
    async (preset: Preset) => {
      try {
        const out = await portsApi<{ results: PresetPortResult[] }>('POST', presetPath(preset.name) + '/open', {})
        const opened = out.results.filter((r) => r.state === 'opened')
        const failed = out.results.filter((r) => r.state === 'error')
        const remapped = opened.filter((r) => r.local_port !== r.requested_local_port)
        if (opened.length) toast.success(t('Opened {name}: {n} of {total} ports', { name: preset.name, n: opened.length, total: out.results.length }))
        else if (!failed.length) toast(t('Every port of {name} was already open', { name: preset.name }))
        for (const r of remapped) {
          toast.warning(
            t('Port {local} was busy: :{port} uses localhost:{used} instead', { local: r.requested_local_port, port: r.remote_port, used: r.local_port ?? '' }),
          )
        }
        for (const r of failed) toast.error(t(':{port} could not be opened: {message}', { port: r.remote_port, message: r.message || '' }))
      } catch (error) {
        toast.error(errorText(error))
      }
      await loadState()
    },
    [loadState, t],
  )

  const close = useCallback(
    async (preset: Preset) => {
      try {
        const out = await portsApi<{ closed: number[] }>('POST', presetPath(preset.name) + '/close', {})
        toast.success(
          out.closed.length
            ? t('Closed {name}: {n} ports', { name: preset.name, n: out.closed.length })
            : t('No port of {name} was open', { name: preset.name }),
        )
      } catch (error) {
        toast.error(errorText(error))
      }
      await loadState()
    },
    [loadState, t],
  )

  const toggle = useCallback(
    (preset: Preset) => (presetStatus(preset, forwards).state === 'open' ? close(preset) : open(preset)),
    [forwards, open, close],
  )

  const save = useCallback(
    async (input: PresetInput, original?: Preset) => {
      try {
        if (original) await portsApi('PUT', presetPath(original.name), input)
        else await portsApi('POST', '/presets', input)
        toast.success(t('Preset {name} saved', { name: input.name }))
        await load()
        return true
      } catch (error) {
        toast.error(errorText(error))
        return false
      }
    },
    [load, t],
  )

  const remove = useCallback(
    async (preset: Preset) => {
      try {
        await portsApi('DELETE', presetPath(preset.name), {})
        toast.success(t('Preset {name} deleted', { name: preset.name }))
        await load()
        return true
      } catch (error) {
        toast.error(errorText(error))
        return false
      }
    },
    [load, t],
  )

  const value = useMemo<Presets>(
    () => ({ presets, statusOf, open, close, toggle, save, remove }),
    [presets, statusOf, open, close, toggle, save, remove],
  )

  return <PresetsContext.Provider value={value}>{children}</PresetsContext.Provider>
}
