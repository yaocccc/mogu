import { ref, watch, type Ref } from 'vue'
import { readJSON, storageKey, writeJSON } from '@/lib/storage'
import { registerTestReset } from '@/lib/testReset'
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
  const read = (): T => {
    const initial = loadPref<T>(key, fallback)
    return validate && !validate(initial) ? structuredClone(fallback) : initial
  }
  const r = ref(read()) as Ref<T>
  let silent = false
  watch(r, (v) => { if (!silent) savePref(key, v) }, { deep: true, flush: 'sync' })
  registerTestReset(() => {
    silent = true
    try { r.value = read() } finally { silent = false }
  })
  return r
}
