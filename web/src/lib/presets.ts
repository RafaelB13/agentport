import { createContext, useContext } from 'react'
import type { Duration, Forward, Preset, PresetEntry, PresetState } from './types'

export const PRESET_NAME_MAX = 40
export const PRESET_ENTRIES_MAX = 50

// validPresetName mirrors ports.ValidPresetName: 1 to 40 letters, digits,
// spaces, '-', '_' or '.', starting and ending with a letter or digit.
export function validPresetName(name: string): boolean {
  const chars = [...name]
  if (!chars.length || chars.length > PRESET_NAME_MAX) return false
  return /^[\p{L}\p{N}](?:[\p{L}\p{N} ._-]*[\p{L}\p{N}])?$/u.test(name)
}

// suggestPresetName turns a group name into a valid preset name, or ''.
export function suggestPresetName(group: string): string {
  const cleaned = [...group.replace(/[^\p{L}\p{N} ._-]+/gu, '-')].slice(0, PRESET_NAME_MAX).join('')
  return cleaned.replace(/^[^\p{L}\p{N}]+|[^\p{L}\p{N}]+$/gu, '')
}

export function sameName(a: string, b: string): boolean {
  return a.localeCompare(b, undefined, { sensitivity: 'accent' }) === 0
}

// entryOf turns an open forward into a preset entry: the local port is kept
// only when it differs from the server's.
export function entryOf(f: Forward): PresetEntry {
  const entry: PresetEntry = { remote_port: f.remote_port }
  if (f.local_port && f.local_port !== f.remote_port) entry.local_port = f.local_port
  if (f.label) entry.label = f.label
  if (f.path) entry.path = f.path
  return entry
}

// presetStatus tells which ports of a preset are open in its group now.
export function presetStatus(preset: Preset, forwards: Forward[]): { open: number[]; state: PresetState } {
  const byPort = new Map(forwards.map((f) => [f.remote_port, f]))
  const open = preset.entries
    .filter((e) => {
      const f = byPort.get(e.remote_port)
      return f !== undefined && sameName(f.group || '', preset.name)
    })
    .map((e) => e.remote_port)
  const state: PresetState = !open.length ? 'closed' : open.length === preset.entries.length ? 'open' : 'partial'
  return { open, state }
}

export interface PresetInput {
  name: string
  entries: PresetEntry[]
  duration: Duration | ''
}

// PresetEditOptions opens the preset dialog: a new preset (optionally filled
// from a group or a selection) or an existing one.
export interface PresetEditOptions {
  preset?: Preset
  name?: string
  entries?: PresetEntry[]
}

export interface Presets {
  presets: Preset[]
  statusOf: (preset: Preset) => { open: number[]; state: PresetState }
  open: (preset: Preset) => Promise<void>
  close: (preset: Preset) => Promise<void>
  // toggle closes a preset whose ports are all open, and opens it otherwise.
  toggle: (preset: Preset) => Promise<void>
  save: (input: PresetInput, original?: Preset) => Promise<boolean>
  // remove deletes a preset at once; callers confirm first.
  remove: (preset: Preset) => Promise<boolean>
}

export const PresetsContext = createContext<Presets | null>(null)

export function usePresets(): Presets {
  const value = useContext(PresetsContext)
  if (!value) throw new Error('usePresets outside PresetsProvider')
  return value
}
