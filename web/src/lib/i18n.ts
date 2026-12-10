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

/** t picks the text of the current language. It is reactive inside templates and computeds. */
export function t(en: string, zh: string): string {
  return language.value === 'zh' ? zh : en
}
