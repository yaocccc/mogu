import { language, type Language } from '@/lib/i18n'
import { setLanguage, setShowThinking, setSidebarSide, setSystemThemes, setTheme, ui, type ThemeName } from '@/stores/ui'
import { findTheme } from '@/styles/themes'

/**
 * A settings preview: every change applies (and is saved) at once, so the
 * app shows it behind the dialog. Cancel restores the values from when the
 * dialog opened, including those of sections registered by other features
 * (they add their own restore step with useSettingsPreview().onCancel from
 * src/ext). Done keeps everything.
 */
export interface SettingsPreview {
  /** Sections register how to restore their own preferences. */
  onCancel(fn: () => void): void
  cancel(): void
  commit(): void
  readonly settled: boolean
}

export function startPreview(): SettingsPreview {
  const before: { language: Language; theme: ThemeName; systemLight: string; systemDark: string; side: 'left' | 'right'; thinking: boolean } = {
    language: language.value,
    theme: ui.theme,
    systemLight: ui.systemLight,
    systemDark: ui.systemDark,
    side: ui.sidebarSide,
    thinking: ui.showThinking,
  }
  const restores: (() => void)[] = []
  let settled = false
  return {
    onCancel(fn) {
      if (!settled) restores.push(fn)
    },
    cancel() {
      if (settled) return
      settled = true
      for (const fn of restores.reverse()) {
        try {
          fn()
        } catch (e) {
          console.error('mogu: restoring a setting failed', e)
        }
      }
      if (language.value !== before.language) setLanguage(before.language)
      if (ui.systemLight !== before.systemLight || ui.systemDark !== before.systemDark) setSystemThemes(before.systemLight, before.systemDark)
      if (ui.theme !== before.theme) setTheme(before.theme)
      if (ui.sidebarSide !== before.side) setSidebarSide(before.side)
      if (ui.showThinking !== before.thinking) setShowThinking(before.thinking)
    },
    commit() {
      settled = true
    },
    get settled() {
      return settled
    },
  }
}

/**
 * parseTheme accepts the arguments of /theme: "system" (also auto, 跟随系统)
 * or any theme by id or name ("nord", "Tokyo Night", "rose_pine", 深色).
 */
export function parseTheme(arg: string): ThemeName | null {
  const a = arg.trim().toLowerCase()
  if (a === 'system' || a === 'auto' || a === '跟随系统') return 'system'
  return findTheme(a)?.id ?? null
}

/** parseLanguage accepts the arguments of /language. */
export function parseLanguage(arg: string): Language | null {
  const a = arg.trim().toLowerCase()
  if (a === 'en' || a === 'english' || a === '英文') return 'en'
  if (a === 'zh' || a === 'zh-cn' || a === 'chinese' || a === '中文' || a === '简体中文') return 'zh'
  return null
}
