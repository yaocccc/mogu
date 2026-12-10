import type { Language } from '@/lib/i18n'
import type { ThemeName } from '@/stores/ui'
import { findTheme } from '@/styles/themes'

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
