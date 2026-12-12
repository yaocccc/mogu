import { ref } from 'vue'

/**
 * Interface language. Mogu's own UI text is bilingual and written inline as
 * t(english, chinese); user input, model replies, tool output, paths,
 * commands, key names and protocol values are never translated.
 */
export type Language = 'en' | 'zh'

export const language = ref<Language>(detectLanguage())

export function detectLanguage(list: readonly string[] = typeof navigator === 'undefined' ? [] : navigator.languages ?? [navigator.language]): Language {
  for (const tag of list) {
    if (!tag) continue
    return tag.toLowerCase().split(/[-_.@]/)[0] === 'zh' ? 'zh' : 'en'
  }
  return 'en'
}

export function isLanguage(v: unknown): v is Language {
  return v === 'en' || v === 'zh'
}

/** Resolve known protocol keys when displaying a message, so switching the
 * interface language also updates existing rows. */
export function messages(entries: Record<string, [en: string, zh: string]>) {
  return (key?: string) => typeof key === 'string' && Object.hasOwn(entries, key) ? t(...entries[key]) : undefined
}

/** Plans and tool activity share these statuses. Only callers that support
 * additional states translate them. Preserve the original text otherwise. */
export function statusLabels(extra: Record<string, string> = {}) {
  const zh: Record<string, string> = {
    completed: '完成', in_progress: '进行中', pending: '待处理', running: '运行中',
    waiting: '等待中', returned: '已返回', failed: '失败', ...extra,
  }
  return (status: string) => t(status, zh[status] ?? status)
}

/** t picks the text of the current language. It is reactive inside templates and computeds. */
export function t(en: string, zh: string): string {
  return language.value === 'zh' ? zh : en
}
