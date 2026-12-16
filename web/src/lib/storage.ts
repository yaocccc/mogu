/**
 * Small, failure-tolerant wrappers around Web Storage (private modes and
 * full quotas throw). Keys are namespaced; values are JSON.
 */
const NS = 'mogu.web.v1'

/**
 * Keys written while this client lived in web2/ used the "mogu.web2.v1"
 * namespace. Move them once, so saved daemons, tokens, tabs and preferences
 * survive the rename. A key that already exists under the new name wins.
 */
function keysWithPrefix(storage: Storage, prefix: string) {
  return Array.from({ length: storage.length }, (_, i) => storage.key(i))
    .filter((key): key is string => !!key && key.startsWith(prefix))
}

function adoptOldNamespace(s: Storage | null): void {
  if (!s) return
  const old = 'mogu.web2.v1:'
  try {
    for (const k of keysWithPrefix(s, old)) {
      const to = NS + ':' + k.slice(old.length)
      const v = s.getItem(k)
      if (v != null && s.getItem(to) == null) s.setItem(to, v)
      s.removeItem(k)
    }
  } catch { /* private mode or a full quota: start clean */ }
}

export type StorageArea = 'local' | 'session'

function area(which: StorageArea): Storage | null {
  try {
    return which === 'local' ? window.localStorage : window.sessionStorage
  } catch {
    return null
  }
}

if (typeof window !== 'undefined') {
  adoptOldNamespace(area('local'))
  adoptOldNamespace(area('session'))
}

export function storageKey(...parts: string[]): string {
  return [NS, ...parts].join(':')
}

export function readJSON<T>(key: string, fallback: T, which: StorageArea = 'local'): T {
  const s = area(which)
  if (!s) return fallback
  try {
    const raw = s.getItem(key)
    return raw == null ? fallback : (JSON.parse(raw) as T)
  } catch {
    return fallback
  }
}

export function writeJSON(key: string, value: unknown, which: StorageArea = 'local'): void {
  tryWriteJSON(key, value, which)
}

export function tryWriteJSON(key: string, value: unknown, which: StorageArea = 'local'): boolean {
  const s = area(which)
  if (!s) return false
  try {
    if (value === undefined) s.removeItem(key)
    else s.setItem(key, JSON.stringify(value))
    return true
  } catch {
    return false // quota or private mode
  }
}

export const removeKey = (key: string, which: StorageArea = 'local') => writeJSON(key, undefined, which)

/**
 * renamePrefix moves every localStorage key starting with `from` to the
 * same key under `to`; an empty `to` deletes them.
 */
export function renamePrefix(from: string, to: string): void {
  const s = area('local')
  if (!s || !from || from === to) return
  try {
    for (const k of keysWithPrefix(s, from)) {
      const v = s.getItem(k)
      s.removeItem(k)
      if (to && v !== null) s.setItem(to + k.slice(from.length), v)
    }
  } catch {
    /* best effort */
  }
}
