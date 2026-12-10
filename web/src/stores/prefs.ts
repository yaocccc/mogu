import { ref, watch, type Ref } from 'vue'
import { readJSON, storageKey, writeJSON } from '@/lib/storage'
import { connection } from './connection'

/**
 * Persistent client preferences in localStorage. "global" preferences
 * (language, theme, layout) apply to every daemon; "daemon" ones (selected
 * project, viewed session, drafts) are keyed by the daemon URL.
 */
export type PrefScope = 'global' | 'daemon'

export function prefKey(key: string, scope: PrefScope = 'global', url = connection.url): string {
  return scope === 'global' ? storageKey('pref', key) : storageKey('daemon', url || '-', key)
}

export function loadPref<T>(key: string, fallback: T, scope: PrefScope = 'global'): T {
  return readJSON<T>(prefKey(key, scope), fallback)
}

export function savePref(key: string, value: unknown, scope: PrefScope = 'global'): void {
  writeJSON(prefKey(key, scope), value)
}

/**
 * usePref is a ref persisted under a global key. Assigning it saves at once;
 * `validate` rejects stored values of the wrong shape.
 */
export function usePref<T>(key: string, fallback: T, validate?: (v: unknown) => boolean): Ref<T> {
  let initial = loadPref<T>(key, fallback)
  if (validate && !validate(initial)) initial = fallback
  const r = ref(initial) as Ref<T>
  watch(r, (v) => savePref(key, v), { deep: true })
  return r
}
