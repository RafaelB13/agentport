import { lazy, StrictMode, Suspense } from 'react'
import { createRoot } from 'react-dom/client'
import App from './App'
import { DialogsProvider } from './components/dialogs/dialogs-provider'
import { I18nProvider } from './components/providers/i18n-provider'
import { PanelProvider } from './components/providers/panel-provider'
import { PresetsProvider } from './components/presets/presets-provider'
import { ThemeProvider } from './components/providers/theme-provider'
import { Toaster } from './components/ui/sonner'
import { TooltipProvider } from './components/ui/tooltip'
import { BASE } from './lib/api'
// The UI fonts, bundled with the panel: the CSP allows no other origin.
import '@fontsource-variable/inter'
import '@fontsource-variable/jetbrains-mono'
import './index.css'

// `agentport open` with no profile serves the same page under /connect/<token>:
// the connect screen, with no Companion behind it.
// It loads on its own, so the panel's script does not carry it.
const standalone = BASE.startsWith('/connect/')
const StandaloneApp = lazy(() => import('./standalone/standalone-app').then((module) => ({ default: module.StandaloneApp })))

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <ThemeProvider>
      <I18nProvider>
        <TooltipProvider delayDuration={250} skipDelayDuration={100}>
          {standalone ? (
            <Suspense fallback={null}>
              <StandaloneApp />
            </Suspense>
          ) : (
            <PanelProvider>
              <PresetsProvider>
                <DialogsProvider>
                  <App />
                </DialogsProvider>
              </PresetsProvider>
            </PanelProvider>
          )}
          <Toaster />
        </TooltipProvider>
      </I18nProvider>
    </ThemeProvider>
  </StrictMode>,
)
