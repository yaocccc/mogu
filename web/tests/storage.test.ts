import { beforeEach, describe, expect, it, vi } from 'vitest'

describe('storage namespace', () => {
  beforeEach(() => {
    localStorage.clear()
    sessionStorage.clear()
    vi.resetModules()
  })

  it('adopts keys saved under the old web2 namespace, once', async () => {
    localStorage.setItem('mogu.web2.v1:daemons', '{"v":1}')
    localStorage.setItem('mogu.web2.v1:pref:language', '"zh"')
    localStorage.setItem('mogu.web.v1:pref:language', '"en"') // already set under the new name: kept
    localStorage.setItem('unrelated', 'x')
    sessionStorage.setItem('mogu.web2.v1:daemon-token:a', '"secret"')

    const { storageKey, readJSON } = await import('@/lib/storage')

    expect(storageKey('daemons')).toBe('mogu.web.v1:daemons')
    expect(readJSON(storageKey('daemons'), null)).toEqual({ v: 1 })
    expect(readJSON(storageKey('pref', 'language'), '')).toBe('en')
    expect(readJSON(storageKey('daemon-token', 'a'), '', 'session')).toBe('secret')
    expect(localStorage.getItem('unrelated')).toBe('x')
    const left = [...Array(localStorage.length).keys()].map((i) => localStorage.key(i)).filter((k) => k?.startsWith('mogu.web2.'))
    expect(left).toEqual([])
    expect(sessionStorage.getItem('mogu.web2.v1:daemon-token:a')).toBeNull()
  })
})
