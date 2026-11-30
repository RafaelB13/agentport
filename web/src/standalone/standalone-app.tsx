import { useEffect, useState } from 'react'
import { Languages, Moon, Sun, SunMoon } from 'lucide-react'
import { BrandMark } from '@/components/brand'
import { Tip } from '@/components/tip'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Separator } from '@/components/ui/separator'
import { LANG_NAMES, LANG_SHORT, useI18n } from '@/lib/i18n'
import { LANGS, type Lang } from '@/lib/language.js'
import { themeLabel, useTheme, type ThemeChoice } from '@/lib/theme'
import { connectApi } from './connect-api'
import { ConnectScreen } from './connect-screen'

const THEME_ICONS: Record<ThemeChoice, typeof Sun> = { system: SunMoon, light: Sun, dark: Moon }

// StandaloneApp is the panel of `agentport open` with no profile: the connect
// screen under a header with the language and the theme.
export function StandaloneApp() {
  const { t } = useI18n()
  const [version, setVersion] = useState('')

  // The status doubles as a heartbeat: the connect screen stops by itself when
  // no page has asked for a while.
  useEffect(() => {
    let stopped = false
    const ask = () =>
      connectApi
        .status()
        .then((status) => !stopped && setVersion(status.version))
        .catch(() => {})
    void ask()
    const timer = setInterval(ask, 30_000)
    return () => {
      stopped = true
      clearInterval(timer)
    }
  }, [])

  return (
    <div className="flex h-dvh flex-col overflow-hidden">
      <header className="shrink-0 border-b bg-background">
        <div className="mx-auto flex h-14 w-full max-w-screen-xl items-center gap-3 px-4 sm:px-6">
          <div className="flex shrink-0 items-center gap-2">
            <BrandMark />
            <span className="hidden text-base font-bold tracking-tight sm:inline">agentport</span>
          </div>
          <Separator orientation="vertical" className="h-5" />
          <span className="min-w-0 flex-1 truncate text-sm font-semibold text-muted-foreground">{t('No server connected')}</span>
          {version && <span className="hidden font-mono text-xs text-muted-foreground sm:inline">{version}</span>}
          <HeaderControls />
        </div>
      </header>
      <main className="flex min-h-0 flex-1 flex-col overflow-y-auto">
        <ConnectScreen />
      </main>
    </div>
  )
}

function HeaderControls() {
  const { t, lang, setLang } = useI18n()
  const theme = useTheme()
  const ThemeIcon = THEME_ICONS[theme.choice]
  return (
    <div className="flex shrink-0 items-center gap-0.5">
      <DropdownMenu>
        <Tip label={t('Language')}>
          <DropdownMenuTrigger asChild>
            <Button
              variant="ghost"
              className="h-8 gap-1.5 px-2 text-xs font-semibold text-muted-foreground data-[state=open]:bg-accent"
              aria-label={t('Language')}
            >
              <Languages className="size-4" />
              {LANG_SHORT[lang]}
            </Button>
          </DropdownMenuTrigger>
        </Tip>
        <DropdownMenuContent align="end" className="w-52">
          <DropdownMenuRadioGroup value={lang} onValueChange={(value) => setLang(value as Lang)}>
            {LANGS.map((code) => (
              <DropdownMenuRadioItem key={code} value={code}>
                {LANG_NAMES[code]}
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
        </DropdownMenuContent>
      </DropdownMenu>
      <Tip label={t('Theme: {theme}', { theme: themeLabel(t, theme.choice) })}>
        <Button variant="ghost" size="icon" className="size-8 text-muted-foreground" aria-label={t('Change theme')} onClick={theme.cycle}>
          <ThemeIcon />
        </Button>
      </Tip>
    </div>
  )
}
