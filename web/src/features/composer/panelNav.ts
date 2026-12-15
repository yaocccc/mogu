import { listStep } from '@/ui/keys'
import type { FastRow } from './models'

/**
 * Keyboard navigation shared by the model panels, after the TUI footer:
 * ↑/↓ walk the models and then the thinking and Fastmode rows, ←/→ change
 * the focused setting or switch groups on a model, Space applies the focused
 * model and stays, Enter applies it and closes, Esc only closes.
 */
export type SettingRow = 'thinking' | 'fast'

export function settingRows(levels: string[], fast: FastRow | null): SettingRow[] {
  return [...(levels.length ? ['thinking' as const] : []), ...(fast ? ['fast' as const] : [])]
}

/** cycle returns the value d steps from current in list, wrapping. */
export function cycle(list: string[], current: string, d: number): string {
  const index = list.indexOf(current)
  if (index < 0) return list[d < 0 ? list.length - 1 : 0]
  return list[(index + d + list.length) % list.length]
}

/**
 * focusedSetting is the setting row with keyboard focus: the remembered row
 * while it is still shown, otherwise none (focus is back on the models).
 */
export function focusedSetting(settings: SettingRow[], row: SettingRow | undefined): SettingRow | undefined {
  return row && settings.includes(row) ? row : undefined
}

export interface PanelNav {
  /** Selectable models. */
  count: number
  settings: SettingRow[]
  /** The focused model; kept while a setting row has focus. */
  cursor: number
  /** The focused setting row, if any (see focusedSetting). */
  setting: SettingRow | undefined
  /** move focuses model cursor, or the setting row when given. */
  move(cursor: number, setting?: SettingRow): void
  pick(index: number, close: boolean): void
  group?(d: number): void
  step(row: SettingRow, d: number): void
  close(): void
}

/** panelKey handles e and reports whether it did; self means the panel itself has focus (not a button in it). */
export function panelKey(e: KeyboardEvent, nav: PanelNav, self: boolean): boolean {
  const total = nav.count + nav.settings.length
  const step = listStep(e)
  const row = focusedSetting(nav.settings, nav.setting)
  if (e.key === 'Escape') {
    e.stopPropagation()
    nav.close()
  } else if (e.key === 'Tab' && nav.group) {
    nav.group(e.shiftKey ? -1 : 1)
  } else if (step && total) {
    const at = row ? nav.count + nav.settings.indexOf(row)
      : nav.count ? Math.min(Math.max(0, nav.cursor), nav.count - 1) : step > 0 ? -1 : 0
    const next = (at + step + total) % total
    if (next >= nav.count) nav.move(nav.cursor, nav.settings[next - nav.count])
    else nav.move(next)
  } else if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
    const d = e.key === 'ArrowLeft' ? -1 : 1
    if (row) nav.step(row, d)
    else nav.group?.(d)
  } else if ((e.key === 'Enter' || e.key === ' ') && !e.isComposing && (self || e.target instanceof HTMLInputElement)) {
    const close = e.key === 'Enter'
    if (!row && nav.cursor >= 0 && nav.cursor < nav.count) nav.pick(nav.cursor, close)
    else if (close) nav.close()
  } else return false
  e.preventDefault()
  return true
}
