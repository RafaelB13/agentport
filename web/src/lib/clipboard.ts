import { toast } from 'sonner'
import type { Translate } from './i18n'

// copyText copies text and says whether it worked.
export async function copyText(t: Translate, text: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text)
    toast.success(t('Copied'))
  } catch {
    toast.error(t('Could not copy'))
  }
}
