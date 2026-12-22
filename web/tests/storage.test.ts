import { beforeEach, describe, expect, it, vi } from 'vitest'
import { readJSON, removeKey, renamePrefix, storageKey, tryWriteJSON, writeJSON } from '@/lib/storage'

describe('storage', () => {
  beforeEach(() => {
    localStorage.clear()
    sessionStorage.clear()
  })

  it('namespaces keys and reads, writes, removes and falls back safely', () => {
    const key = storageKey('pref', 'language')
    expect(key).toBe('mogu.web.v1:pref:language')
    expect(readJSON(key, 'en')).toBe('en')

    expect(tryWriteJSON(key, 'zh')).toBe(true)
    expect(readJSON(key, 'en')).toBe('zh')

    writeJSON(key, 'ja', 'session')
    expect(readJSON(key, 'en', 'session')).toBe('ja')
    expect(readJSON(key, 'en', 'local')).toBe('zh')

    localStorage.setItem(key, '{bad json')
    expect(readJSON(key, 'fallback')).toBe('fallback')

    removeKey(key)
    expect(localStorage.getItem(key)).toBeNull()
    removeKey(key, 'session')
    expect(sessionStorage.getItem(key)).toBeNull()
  })

  it('preserves the source when writing a renamed key fails', () => {
    const key = storageKey('daemon', 'ws://old/ws', 'views')
    const old = JSON.stringify({ v: 2, fresh: { '/p': { draft: 'unsent' } } })
    localStorage.setItem(key, old)
    const full = vi.spyOn(localStorage, 'setItem').mockImplementation(() => {
      throw new DOMException('full', 'QuotaExceededError')
    })
    try {
      renamePrefix(storageKey('daemon', 'ws://old/ws') + ':', storageKey('daemon', 'ws://new/ws') + ':')
      expect(localStorage.getItem(key)).toBe(old)
    } finally { full.mockRestore() }
  })

  it('renames and deletes keys by prefix without touching unrelated entries', () => {
    const oldPrefix = storageKey('daemon', 'ws://old/ws') + ':'
    const newPrefix = storageKey('daemon', 'ws://new/ws') + ':'
    writeJSON(oldPrefix + 'views', { v: 2 })
    writeJSON(oldPrefix + 'project', { name: 'a' })
    localStorage.setItem('unrelated', 'keep')

    renamePrefix(oldPrefix, newPrefix)
    expect(readJSON(oldPrefix + 'views', null)).toBeNull()
    expect(readJSON(newPrefix + 'views', null)).toEqual({ v: 2 })
    expect(readJSON(newPrefix + 'project', null)).toEqual({ name: 'a' })
    expect(localStorage.getItem('unrelated')).toBe('keep')

    renamePrefix(newPrefix, '')
    expect(readJSON(newPrefix + 'views', null)).toBeNull()
    expect(readJSON(newPrefix + 'project', null)).toBeNull()
    expect(localStorage.getItem('unrelated')).toBe('keep')
  })
})
