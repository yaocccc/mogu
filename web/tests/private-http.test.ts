import { afterEach, describe, expect, it, vi } from 'vitest'
import { isPrivateIPv4, isSecureDaemonURL, pairingURL, privateHTTPOrigin, privatePageDaemonURL, privateWSOrigins } from '@/protocol/auth'

const ORIGIN = 'http://10.147.83.2:8443'

describe('build-time private HTTP origin', () => {
  afterEach(() => {
    vi.unstubAllEnvs()
    vi.resetModules()
  })

  it('accepts only an http origin on a literal RFC 1918 IPv4 address', () => {
    expect(privateHTTPOrigin(ORIGIN)).toBe(ORIGIN)
    expect(privateHTTPOrigin(ORIGIN + '/')).toBe(ORIGIN)
    expect(privateHTTPOrigin('http://192.168.1.2')).toBe('http://192.168.1.2')
    expect(privateHTTPOrigin('http://172.31.0.1:80')).toBe('') // not canonical (default port)
    for (const bad of [
      undefined,
      '',
      'https://10.0.0.1',
      'http://8.8.8.8',
      'http://172.32.0.1',
      'http://example.com',
      'http://10.1',
      'http://user@10.0.0.1',
      'http://10.0.0.1/app',
      'http://10.0.0.1/?x=1',
      'http://10.0.0.1/#x',
    ]) {
      expect(privateHTTPOrigin(bad)).toBe('')
    }
    expect(isPrivateIPv4('172.16.0.1')).toBe(true)
    expect(isPrivateIPv4('100.64.0.1')).toBe(false)
    expect(isPrivateIPv4('10.0.0.256')).toBe(false)
  })

  it('allows ws:// only to the same host and port while the page is that origin', () => {
    expect(isSecureDaemonURL('ws://10.147.83.2:8443/ws', ORIGIN, ORIGIN)).toBe(true)
    expect(pairingURL('ws://10.147.83.2:8443/ws', ORIGIN, ORIGIN)).toBe('ws://10.147.83.2:8443/pair')
    // another port or host, another page, or no opt-in
    expect(isSecureDaemonURL('ws://10.147.83.2:8765/ws', ORIGIN, ORIGIN)).toBe(false)
    expect(isSecureDaemonURL('ws://10.147.83.3:8443/ws', ORIGIN, ORIGIN)).toBe(false)
    expect(isSecureDaemonURL('ws://10.147.83.2:8443/ws', 'http://10.147.83.2:9000', ORIGIN)).toBe(false)
    expect(isSecureDaemonURL('ws://10.147.83.2:8443/ws', ORIGIN, '')).toBe(false)
    // other limits are kept
    expect(isSecureDaemonURL('ws://10.147.83.2:8443/ws?pin=1', ORIGIN, ORIGIN)).toBe(false)
    expect(isSecureDaemonURL('ws://u@10.147.83.2:8443/ws', ORIGIN, ORIGIN)).toBe(false)
    expect(isSecureDaemonURL('wss://h.example/ws', ORIGIN, ORIGIN)).toBe(true)
    expect(isSecureDaemonURL('ws://127.0.0.1:8765/ws', ORIGIN, ORIGIN)).toBe(true)
  })

  it('derives the same-origin daemon address only on the configured page', () => {
    expect(privatePageDaemonURL(ORIGIN, ORIGIN)).toBe('ws://10.147.83.2:8443/ws')
    expect(privatePageDaemonURL('http://10.147.83.2:9000', ORIGIN)).toBe('')
    expect(privatePageDaemonURL(ORIGIN, '')).toBe('')
  })

  it('reads the setting at build time and leaves the default without it', async () => {
    let auth = await import('@/protocol/auth')
    let conn = await import('@/stores/connection')
    expect(auth.isSecureDaemonURL('ws://10.147.83.2:8443/ws', ORIGIN)).toBe(false)
    expect(conn.DEFAULT_URL).toBe('ws://127.0.0.1:8765/ws')

    vi.resetModules()
    vi.stubEnv('VITE_MOGU_PRIVATE_HTTP_ORIGIN', ORIGIN)
    vi.stubGlobal('location', new URL(ORIGIN + '/'))
    try {
      auth = await import('@/protocol/auth')
      conn = await import('@/stores/connection')
      expect(auth.isSecureDaemonURL('ws://10.147.83.2:8443/ws')).toBe(true)
      expect(auth.isSecureDaemonURL('ws://10.147.83.2:8765/ws')).toBe(false)
      expect(conn.DEFAULT_URL).toBe('ws://10.147.83.2:8443/ws')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('accepts only canonical private ws://IP:PORT origins in the list', () => {
    expect(privateWSOrigins('ws://192.168.31.141:8888')).toEqual(['ws://192.168.31.141:8888'])
    expect(privateWSOrigins(' ws://192.168.31.141:8888 , ws://10.0.0.2:9000,ws://192.168.31.141:8888')).toEqual([
      'ws://192.168.31.141:8888',
      'ws://10.0.0.2:9000',
    ])
    for (const bad of [
      'ws://192.168.31.141', // no explicit port
      'ws://192.168.31.141:80', // default port is not canonical
      'wss://192.168.31.141:8888',
      'http://192.168.31.141:8888',
      'ws://8.8.8.8:8888',
      'ws://172.32.0.1:8888',
      'ws://host.lan:8888',
      'ws://u@192.168.31.141:8888',
      'ws://192.168.31.141:8888/ws',
      'ws://192.168.31.141:8888/?x=1',
      'ws://192.168.31.141:8888/#x',
      'ws://0192.168.31.141:8888',
    ]) {
      expect(privateWSOrigins(bad)).toEqual([])
    }
    expect(privateWSOrigins(undefined)).toEqual([])
  })

  it('reaches a listed private daemon only from the configured page', () => {
    const PAGE = 'http://192.168.31.77:8888'
    const others = ['ws://192.168.31.141:8888']
    expect(isSecureDaemonURL('ws://192.168.31.141:8888/ws', PAGE, PAGE, others)).toBe(true)
    expect(pairingURL('ws://192.168.31.141:8888/ws', PAGE, PAGE, others)).toBe('ws://192.168.31.141:8888/pair')
    // another port, another host, another page, no page opt-in, no list
    expect(isSecureDaemonURL('ws://192.168.31.141:8765/ws', PAGE, PAGE, others)).toBe(false)
    expect(isSecureDaemonURL('ws://192.168.31.142:8888/ws', PAGE, PAGE, others)).toBe(false)
    expect(isSecureDaemonURL('ws://192.168.31.141:8888/ws', 'http://192.168.31.77:9000', PAGE, others)).toBe(false)
    expect(isSecureDaemonURL('ws://192.168.31.141:8888/ws', PAGE, '', others)).toBe(false)
    expect(isSecureDaemonURL('ws://192.168.31.141:8888/ws', PAGE, PAGE, [])).toBe(false)
    // other limits are kept
    expect(isSecureDaemonURL('ws://192.168.31.141:8888/ws?pin=1', PAGE, PAGE, others)).toBe(false)
    expect(isSecureDaemonURL('ws://u@192.168.31.141:8888/ws', PAGE, PAGE, others)).toBe(false)
    expect(isSecureDaemonURL('ws://192.168.31.141:8888/ws#pin=1', PAGE, PAGE, others)).toBe(false)
    // the page's own daemon still works
    expect(isSecureDaemonURL('ws://192.168.31.77:8888/ws', PAGE, PAGE, others)).toBe(true)
  })

  it('reads the list at build time; without the page origin it does nothing', async () => {
    const PAGE = 'http://192.168.31.77:8888'
    vi.stubEnv('VITE_MOGU_PRIVATE_WS_ORIGINS', 'ws://192.168.31.141:8888')
    vi.stubGlobal('location', new URL(PAGE + '/'))
    try {
      let auth = await import('@/protocol/auth')
      expect(auth.isSecureDaemonURL('ws://192.168.31.141:8888/ws')).toBe(false)

      vi.resetModules()
      vi.stubEnv('VITE_MOGU_PRIVATE_HTTP_ORIGIN', PAGE)
      auth = await import('@/protocol/auth')
      const conn = await import('@/stores/connection')
      expect(auth.isSecureDaemonURL('ws://192.168.31.141:8888/ws')).toBe(true)
      expect(auth.isSecureDaemonURL('ws://192.168.31.141:8889/ws')).toBe(false)
      expect(conn.DEFAULT_URL).toBe('ws://192.168.31.77:8888/ws')
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('cannot be enabled by stored settings', async () => {
    localStorage.setItem('VITE_MOGU_PRIVATE_HTTP_ORIGIN', ORIGIN)
    localStorage.setItem('VITE_MOGU_PRIVATE_WS_ORIGINS', 'ws://10.147.83.3:8443')
    vi.stubGlobal('location', new URL(ORIGIN + '/'))
    try {
      const auth = await import('@/protocol/auth')
      expect(auth.isSecureDaemonURL('ws://10.147.83.2:8443/ws')).toBe(false)
      expect(auth.isSecureDaemonURL('ws://10.147.83.3:8443/ws')).toBe(false)
    } finally {
      vi.unstubAllGlobals()
      localStorage.removeItem('VITE_MOGU_PRIVATE_HTTP_ORIGIN')
      localStorage.removeItem('VITE_MOGU_PRIVATE_WS_ORIGINS')
    }
  })
})
