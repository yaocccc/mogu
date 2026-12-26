// @vitest-environment node
import { describe, expect, it } from 'vitest'
import { isAllowedDaemonURL, isPlainRemoteURL, pageDaemonURL, pairingURL } from '@/protocol/auth'
import { isBlockedByPage } from '@/lib/daemonurl'

/** The transport rule depends only on the page's own protocol (protocol/auth.ts). */
describe('daemon transport by page protocol', () => {
  it('from an https:// page: wss:// anywhere, ws:// only to a literal loopback', () => {
    for (const ok of ['wss://mogu.example/ws', 'wss://192.168.31.141:8765/ws', 'ws://127.0.0.1:8765/ws', 'ws://localhost:8765/ws', 'ws://[::1]:8765/ws']) {
      expect(isAllowedDaemonURL(ok, 'https:'), ok).toBe(true)
      expect(isBlockedByPage(ok, 'https:'), ok).toBe(false)
    }
    for (const bad of ['ws://192.168.31.141:8765/ws', 'ws://10.147.83.2:8765/ws', 'ws://nas.lan:8765/ws', 'ws://8.8.8.8/ws', 'ws://[2001:db8::1]:8765/ws', 'ws://evil.localhost/ws']) {
      expect(isAllowedDaemonURL(bad, 'https:'), bad).toBe(false)
      expect(pairingURL(bad, 'https:'), bad).toBe('')
      expect(isBlockedByPage(bad, 'https:'), bad).toBe(true)
    }
  })

  it('from an http:// page (or no page): ws:// and wss:// to any host', () => {
    for (const page of ['http:', '']) {
      for (const ok of [
        'ws://192.168.31.141:8765/ws',
        'ws://10.147.83.2:9000/ws',
        'ws://172.32.0.1:8765/ws',
        'ws://100.64.0.1:8765/ws',
        'ws://nas.lan:8765/ws',
        'ws://8.8.8.8/ws',
        'ws://[2001:db8::1]:8765/ws',
        'wss://mogu.example/ws',
        'ws://127.0.0.1:8765/ws',
      ]) {
        expect(isAllowedDaemonURL(ok, page), ok).toBe(true)
        expect(isBlockedByPage(ok, page || 'http:'), ok).toBe(false)
      }
    }
    expect(pairingURL('ws://192.168.31.141:8765/ws', 'http:')).toBe('ws://192.168.31.141:8765/pair')
    expect(pairingURL('ws://nas.lan:8765/p/ws', 'http:')).toBe('ws://nas.lan:8765/p/pair')
  })

  it('refuses user info, query, fragment and other schemes on any page', () => {
    for (const page of ['http:', 'https:', '']) {
      for (const bad of [
        'ws://user:pw@192.168.31.141:8765/ws',
        'wss://user@mogu.example/ws',
        'ws://192.168.31.141:8765/ws?token=x',
        'wss://mogu.example/ws?pin=1',
        'ws://192.168.31.141:8765/ws#pin=1234567',
        'http://192.168.31.141:8765/ws',
        'https://mogu.example/ws',
        'not a url',
        '',
      ]) {
        expect(isAllowedDaemonURL(bad, page), `${page} ${bad}`).toBe(false)
        expect(pairingURL(bad, page), `${page} ${bad}`).toBe('')
      }
    }
  })

  it('marks plain ws:// to another computer (Mogu-encrypted, trusted networks only)', () => {
    expect(isPlainRemoteURL('ws://192.168.31.141:8765/ws')).toBe(true)
    expect(isPlainRemoteURL('ws://nas.lan:8765/ws')).toBe(true)
    expect(isPlainRemoteURL('wss://192.168.31.141/ws')).toBe(false)
    expect(isPlainRemoteURL('ws://127.0.0.1:8765/ws')).toBe(false)
    expect(isPlainRemoteURL('ws://[::1]:8765/ws')).toBe(false)
  })

  it('suggests the daemon port on the page host for an http:// page from another computer', () => {
    expect(pageDaemonURL('http://192.168.31.141:8080/')).toBe('ws://192.168.31.141:8765/ws')
    expect(pageDaemonURL('http://10.147.83.2')).toBe('ws://10.147.83.2:8765/ws')
    expect(pageDaemonURL('http://nas.lan:8080/app/')).toBe('ws://nas.lan:8765/ws')
    expect(pageDaemonURL('http://[2001:db8::1]:8080/')).toBe('ws://[2001:db8::1]:8765/ws')
    for (const local of ['https://192.168.31.141/', 'http://127.0.0.1:5174/', 'http://localhost:5174/', 'http://[::1]:5174/', 'http://app.localhost/', '', 'file:///x']) {
      expect(pageDaemonURL(local), local).toBe('ws://127.0.0.1:8765/ws')
    }
  })
})
