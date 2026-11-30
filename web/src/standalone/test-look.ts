import { CircleCheck, CircleX, KeyRound, Lock, ShieldAlert, ShieldQuestion, Timer, Unplug } from 'lucide-react'
import type { BadgeProps } from '@/components/ui/badge'
import type { Translate } from '@/lib/i18n'
import type { TestResult } from './connect-api'

export interface Look {
  label: string
  hint: string
  variant: BadgeProps['variant']
  Icon: typeof Lock
}

// lookOf names a test's outcome in the panel's language, with what to do next.
export function lookOf(t: Translate, result: TestResult): Look {
  switch (result.outcome) {
    case 'installed':
      return {
        label: result.version ? t('agentport {version} installed', { version: result.version }) : t('agentport installed'),
        hint: t('The key works and agentport is already on the server. Set up registers it with the agents and starts the Companion.'),
        variant: 'success',
        Icon: CircleCheck,
      }
    case 'key_works':
      return {
        label: t('Key works'),
        hint: t('The key works. agentport is not installed on the server yet: Set up installs it.'),
        variant: 'success',
        Icon: KeyRound,
      }
    case 'password':
      return {
        label: t('Asks for a password'),
        hint: t('No key is accepted yet. Set up asks for the password once, here, and installs a dedicated key.'),
        variant: 'warning',
        Icon: Lock,
      }
    case 'key_rejected':
      return {
        label: t('Key not accepted'),
        hint: t('The server refused every key and offers no password login. Check the key in ~/.ssh/config.'),
        variant: 'warning',
        Icon: KeyRound,
      }
    case 'host_unknown':
      return {
        label: t('Unknown host key'),
        hint: t('This computer has not trusted the server\'s host key yet. Connect once with ssh in a terminal, check the fingerprint, then test again.'),
        variant: 'warning',
        Icon: ShieldQuestion,
      }
    case 'host_changed':
      return {
        label: t('Host key changed'),
        hint: t('The server\'s host key differs from the one you trusted. Check with whoever runs the server before you connect.'),
        variant: 'danger',
        Icon: ShieldAlert,
      }
    case 'unreachable':
      return { label: t('Unreachable'), hint: t('The name does not resolve or the port refuses the connection.'), variant: 'danger', Icon: Unplug }
    case 'timeout':
      return { label: t('No answer'), hint: t('The server did not answer in time.'), variant: 'danger', Icon: Timer }
    default:
      return { label: t('Test failed'), hint: t('ssh could not connect.'), variant: 'danger', Icon: CircleX }
  }
}

