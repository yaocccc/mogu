import { ref } from 'vue'
import { registerTestReset } from './testReset'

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

/** t picks the text of the current language. It is reactive inside templates and computeds. */
export function t(en: string, zh: string): string {
  return language.value === 'zh' ? zh : en
}

registerTestReset(() => {
  language.value = detectLanguage()
})
