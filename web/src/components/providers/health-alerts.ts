import { useEffect, useRef } from 'react'
import { toast } from 'sonner'
import { fmtDuration } from '@/lib/format'
import type { Translate } from '@/lib/i18n'
import { serviceName } from '@/lib/service'
import type { CompanionStatus, DetectedPort, Forward, PanelSettings } from '@/lib/types'

type Seen = { state: string; since: string }

// healthName names a port in an alert: "web (:3025)" or ":3025".
export function healthName(f: Forward, info: DetectedPort | undefined): string {
  const name = f.label || serviceName(info)
  return name ? `${name} (:${f.remote_port})` : `:${f.remote_port}`
}

// useHealthAlerts tells the visitor when the Companion's monitor sees a
// service go down or come back: a toast while the panel is open, and a
// browser notification where the Companion cannot show a system one. The
// states found on the first load are not announced, and muted ports never are.
export function useHealthAlerts(
  forwards: Forward[],
  status: CompanionStatus | null,
  settings: PanelSettings,
  portInfo: Map<number, DetectedPort>,
  t: Translate,
) {
  const seen = useRef<Map<number, Seen> | null>(null)
  const context = useRef({ status, settings, portInfo })
  context.current = { status, settings, portInfo }

  useEffect(() => {
    const before = seen.current
    const next = new Map<number, Seen>()
    for (const f of forwards) {
      if (f.health) next.set(f.remote_port, { state: f.health.state, since: f.health.since })
    }
    seen.current = next
    if (!before) return
    const { status, settings, portInfo } = context.current
    for (const f of forwards) {
      const was = before.get(f.remote_port)
      const now = f.health
      if (!was || !now || was.state === now.state || f.muted) continue
      const name = healthName(f, portInfo.get(f.remote_port))
      let text = ''
      if (was.state === 'up' && now.state === 'down') {
        text = t('{name} is down', { name })
        toast.error(text, { description: now.last_error })
      } else if (was.state === 'down' && now.state === 'up') {
        const seconds = (Date.parse(now.since) - Date.parse(was.since)) / 1000
        text = t('{name} is back up after {time}', { name, time: fmtDuration(t, seconds) })
        toast.success(text)
      }
      if (text && settings.notify && status?.desktop_notifications === false) browserNotify(text)
    }
  }, [forwards, t])
}

// browserNotify is the fallback where the Companion has no system notifier.
function browserNotify(text: string) {
  if (typeof Notification !== 'function') return
  const show = () => {
    try {
      new Notification('agentport', { body: text })
    } catch {
      // Some browsers only notify from a service worker; the toast stays.
    }
  }
  if (Notification.permission === 'granted') show()
  else if (Notification.permission === 'default') {
    void Notification.requestPermission().then((permission) => permission === 'granted' && show())
  }
}
