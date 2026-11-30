import { useCallback } from 'react'
import { useDialogs } from '@/lib/dialogs'
import { useI18n } from '@/lib/i18n'
import { usePresets } from '@/lib/presets'
import type { Preset } from '@/lib/types'

// useConfirmDeletePreset asks before a preset is deleted. Its open ports stay open.
export function useConfirmDeletePreset() {
  const { t } = useI18n()
  const dialogs = useDialogs()
  const presets = usePresets()
  return useCallback(
    (preset: Preset, after?: () => void) =>
      dialogs.confirm({
        title: t('Delete the preset {name}?', { name: preset.name }),
        description: t('The ports it opened stay open. This cannot be undone.'),
        actionLabel: t('Delete'),
        onConfirm: async () => {
          if (await presets.remove(preset)) after?.()
        },
      }),
    [dialogs, presets, t],
  )
}
