// @vitest-environment node
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PairError, pairDaemon, parsePairLink, readPairLink } from '@/lib/pairing'
import { AUTH_VERSION, PIN_RE, isAllowedDaemonURL, pairingURL } from '@/protocol/auth'
import { FakeSocket, flush } from './helpers'

const PIN = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn-_0'
const BAD_LAST = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn-_1'
const CRED = 'mogu_dev_' + 'q'.repeat(32)

function run(over: Partial<Parameters<typeof pairDaemon>[0]> = {}) {
  const sockets: FakeSocket[] = []
  const pending: string[] = []
  const p = pairDaemon({
    url: 'wss://mogu.example/base/ws',
    pin: PIN,
    label: 'phone',
    onPending: (c) => pending.push(c),
    socket: (u, secret) => {
      const s = new FakeSocket(u, secret)
      sockets.push(s)
      return s
    },
    ...over,
  })
  return { p, sockets, pending, s: () => sockets[0] }
}

afterEach(() => vi.useRealTimers())

describe('pairing links', () => {
  it('validates AUTH_VERSION 3 and 43-character canonical base64url PINs', () => {
    expect(AUTH_VERSION).toBe(3)
    expect(PIN_RE.test(PIN)).toBe(true)
    const prefix = '-_ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklm0'
    for (const ch of 'AEIMQUYcgkosw048') expect(PIN_RE.test(prefix + ch)).toBe(true)
    for (const bad of [
      '', '0123456', '123', PIN.slice(0, 42), PIN + 'A', PIN + '=',
      BAD_LAST, prefix + 'B', prefix + '9', prefix + '-', prefix + '_',
      PIN.slice(0, 40) + '+/0', ' ' + PIN, PIN + ' ', PIN.slice(0, 20) + ' ' + PIN.slice(21),
    ]) expect(PIN_RE.test(bad)).toBe(false)
  })

  it('reads native, query and Web UI links; never keeps query or fragment in the address', () => {
    expect(parsePairLink('wss://h.example/ws#pin=' + PIN)).toEqual({ daemon: 'wss://h.example/ws', pin: PIN })
    expect(parsePairLink('ws://127.0.0.1:8765?pin=' + PIN)).toEqual({ daemon: 'ws://127.0.0.1:8765/ws', pin: PIN })
    expect(parsePairLink('https://web.example/app/#daemon=' + encodeURIComponent('wss://h.example/p/ws') + '&pin=' + PIN)).toEqual({ daemon: 'wss://h.example/p/ws', pin: PIN })
    expect(parsePairLink(PIN)).toEqual({ daemon: '', pin: PIN })
    expect(parsePairLink('  ' + PIN + '\n')).toEqual({ daemon: '', pin: PIN })
    // Rejects legacy 7-digit, short, non-canonical, padded, over-length or illegal-char PINs without stripping or truncating.
    for (const bad of ['0123456', '12', BAD_LAST, PIN + '=', PIN + 'A', PIN + '+', '+' + PIN, PIN.slice(0, 40) + '+/0']) {
      expect(parsePairLink(bad)).toBeNull()
      expect(parsePairLink('wss://h.example/ws#pin=' + bad)).toEqual({ daemon: 'wss://h.example/ws', pin: '' })
      expect(parsePairLink('https://web.example/app/#daemon=' + encodeURIComponent('wss://h.example/p/ws') + '&pin=' + bad)).toEqual({ daemon: 'wss://h.example/p/ws', pin: '' })
    }
    expect(parsePairLink('wss://h.example/ws?pin=' + PIN + '#pin=0123456')).toEqual({ daemon: 'wss://h.example/ws', pin: '' })
    expect(parsePairLink('wss://h.example/ws?pin=' + PIN + '#pin=' + PIN)).toEqual({ daemon: 'wss://h.example/ws', pin: '' })
    expect(parsePairLink('wss://h.example/ws#pin=' + PIN + '&pin=' + PIN)).toEqual({ daemon: 'wss://h.example/ws', pin: '' })
    // Strangers: another page, other schemes, credentials in the address.
    expect(parsePairLink('https://evil.example/login')).toBeNull()
    expect(parsePairLink('javascript:alert(1)')).toBeNull()
    expect(parsePairLink('wss://user:pw@h.example/ws#pin=' + PIN)).toBeNull()
    expect(parsePairLink('https://web.example/#daemon=' + encodeURIComponent('https://h.example/') + '&pin=' + PIN)).toBeNull()
  })

  it('rejects mixed native and Web targets, unknown parameters and malformed addresses before URL normalization', () => {
    const native = 'wss://box.example/ws'
    const explicit = '#daemon=' + encodeURIComponent(native) + '&pin=' + PIN
    for (const link of [
      'wss://other.example/ws' + explicit, native + '#daemon=bad&pin=' + PIN,
      native + '?other=1#pin=' + PIN, native + '#pin=' + PIN + '&other=1',
      'https://web.example/?pin=' + PIN + explicit, 'https://web.example/' + explicit + '&other=1',
      'https://web.example/#daemon=wss%3A%2F%2Fbox.example%3A%2Fws&pin=' + PIN,
      'wss:///box.example/ws#pin=' + PIN, native + '#pin=' + PIN.slice(0, 8) + '\n' + PIN.slice(8),
    ]) expect(parsePairLink(link)).toBeNull()
  })

  it('uses the built-in Web origin for pasted and opened PIN-only links', () => {
    const replaceState = vi.fn()
    const hist = { state: null, replaceState } as unknown as History
    for (const [origin, daemon] of [
      ['http://192.168.1.5:9876', 'ws://192.168.1.5:9876/ws'],
      ['https://[2001:db8::1]:8443', 'wss://[2001:db8::1]:8443/ws'],
    ]) {
      const link = origin + '/#pin=' + PIN
      expect(parsePairLink(link)).toEqual({ daemon, pin: PIN, short: true })
      expect(readPairLink(new URL(link) as unknown as Location, hist)).toEqual({ daemon, pin: PIN, short: true })
      expect(replaceState).toHaveBeenLastCalledWith(null, '', '/')
    }
  })

  it('rejects malformed short links and never falls back from an explicit daemon', () => {
    for (const link of [
      'https://web/app/#pin=' + PIN, 'https://web/?x=1#pin=' + PIN, 'https://user@web/#pin=' + PIN,
      'https://web/#pin=123', 'https://web/#pin=0123456', 'https://web/#pin=' + BAD_LAST,
      'https://web/#pin=' + PIN + '=', 'https://web/#pin=' + PIN + 'A', 'https://web/#pin=' + PIN + '+',
      'https://web/#pin=' + PIN + '&pin=' + PIN, 'https://web/#pin=' + PIN + '&x=1',
      'https://web/#daemon=&pin=' + PIN, 'https://web/#daemon=wss:///ws&pin=' + PIN,
      'https://web/#daemon=wss://one/ws&daemon=wss://two/ws&pin=' + PIN,
      'https://web/#daemon=wss://one/ws%3Fx%3D1&pin=' + PIN,
    ]) expect(parsePairLink(link)).toBeNull()
    const replaceState = vi.fn()
    const loc = new URL('https://web/#daemon=invalid&pin=' + PIN)
    // A rejected invite resets an open form; an unrelated anchor does not.
    expect(readPairLink(loc as unknown as Location, { replaceState } as unknown as History)).toBe('invalid')
    expect(replaceState).toHaveBeenCalledOnce()
  })

  it('removes the fragment from the address at once and ignores old token links', () => {
    const replace = vi.fn()
    const hist = { state: null, replaceState: replace } as unknown as History
    const loc = (hash: string) => ({ origin: 'https://web.example', hash, pathname: '/app/', search: '' }) as Location
    expect(readPairLink(loc('#daemon=' + encodeURIComponent('wss://h.example/ws') + '&pin=' + PIN), hist)).toEqual({ daemon: 'wss://h.example/ws', pin: PIN })
    expect(replace).toHaveBeenLastCalledWith(null, '', '/app/')
    expect(readPairLink(loc('#url=ws%3A%2F%2Fh%2Fws&token=secret'), hist)).toBeNull()
    expect(replace).toHaveBeenCalledTimes(2)
    expect(readPairLink(loc('#section'), hist)).toBeNull()
    expect(replace).toHaveBeenCalledTimes(2)
  })

  it('from an https:// page allows a PIN only over wss://, or ws:// to a literal loopback', () => {
    expect(isAllowedDaemonURL('wss://h.example/ws', 'https:')).toBe(true)
    expect(isAllowedDaemonURL('ws://127.0.0.1:8765/ws', 'https:')).toBe(true)
    expect(isAllowedDaemonURL('ws://[::1]:8765/ws', 'https:')).toBe(true)
    expect(isAllowedDaemonURL('ws://localhost:8765/ws', 'https:')).toBe(true)
    expect(isAllowedDaemonURL('ws://12.12.123.32:8765/ws', 'https:')).toBe(false)
    expect(isAllowedDaemonURL('ws://evil.localhost/ws', 'https:')).toBe(false)
    expect(isAllowedDaemonURL('wss://h.example/ws?pin=1', 'https:')).toBe(false)
    expect(pairingURL('wss://h.example/base/ws', 'https:')).toBe('wss://h.example/base/pair')
    expect(pairingURL('ws://127.0.0.1:8765/ws', 'https:')).toBe('ws://127.0.0.1:8765/pair')
    expect(pairingURL('ws://10.0.0.5:8765/ws', 'https:')).toBe('')
    expect(pairingURL('ws://10.0.0.5:8765/ws', 'http:')).toBe('ws://10.0.0.5:8765/pair')
    expect(pairingURL('ws://12.12.123.32:8765/ws', 'http:')).toBe('ws://12.12.123.32:8765/pair')
  })
})

describe('pairDaemon', () => {
  it('sends the PIN in the first frame only and returns the credential after the check code', async () => {
    const r = run()
    expect(r.s().url).toBe('wss://mogu.example/base/pair')
    expect(r.s().secret).toBe(PIN) // keys the encrypted pairing transport
    r.s().open()
    expect(r.s().sent).toEqual([{ version: 3, invite: PIN, label: 'phone' } as never])
    r.s().push({ state: 'pending', check: '654321', expiresAt: 1 } as never)
    expect(r.pending).toEqual(['654321'])
    r.s().push({ state: 'approved', credential: CRED, deviceId: 'dev1' } as never)
    await expect(r.p).resolves.toEqual({ credential: CRED, deviceId: 'dev1' })
    expect(r.s().sent).toHaveLength(1)
    expect(r.s().closed).toBe(true)
  })

  it('never accepts a credential before the check code, or a malformed one', async () => {
    let r = run()
    r.s().open()
    r.s().push({ state: 'approved', credential: CRED, deviceId: 'x' } as never)
    await expect(r.p).rejects.toMatchObject({ reason: 'protocol' })
    r = run()
    r.s().open()
    r.s().push({ state: 'pending', check: '12345' } as never)
    await expect(r.p).rejects.toMatchObject({ reason: 'protocol' })
    r = run()
    r.s().open()
    r.s().push({ state: 'pending', check: '123456' } as never)
    r.s().push({ state: 'approved', credential: 'master-token', deviceId: 'x' } as never)
    await expect(r.p).rejects.toMatchObject({ reason: 'protocol' })
  })

  it('reports refusal, a lost socket, cancellation and timeouts with fixed text', async () => {
    let r = run()
    r.s().open()
    r.s().push({ state: 'failed' } as never)
    const e = await r.p.catch((x) => x)
    expect(e).toBeInstanceOf(PairError)
    expect(e.reason).toBe('rejected')
    expect(String(e.message)).not.toContain(PIN)
    // Closed before opening: a failed key exchange (wrong PIN) if /healthz
    // answers, else an unreachable daemon.
    const health = vi.fn(() => Promise.reject(new TypeError('down')))
    vi.stubGlobal('fetch', health)
    r = run()
    r.s().drop()
    await expect(r.p).rejects.toMatchObject({ reason: 'unreachable' })
    expect(String((health.mock.calls[0] as unknown[])[0])).toBe('https://mogu.example/base/healthz')
    vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(new Response(null))))
    r = run()
    r.s().drop()
    await expect(r.p).rejects.toMatchObject({ reason: 'rejected' })
    vi.unstubAllGlobals()
    const ac = new AbortController()
    r = run({ signal: ac.signal })
    r.s().open()
    ac.abort()
    await expect(r.p).rejects.toMatchObject({ reason: 'cancelled' })
    expect(r.s().closed).toBe(true)
    vi.useFakeTimers()
    r = run({ setupMs: 100 })
    r.s().open()
    vi.advanceTimersByTime(150)
    await expect(r.p).rejects.toMatchObject({ reason: 'timeout' })
    await flush()
  })

  it('refuses insecure addresses and bad PINs without opening a socket', async () => {
    vi.stubGlobal('location', new URL('https://web.example/'))
    let r = run({ url: 'ws://12.12.123.32:8765/ws' })
    await expect(r.p).rejects.toMatchObject({ reason: 'insecure' })
    expect(r.sockets).toHaveLength(0)
    r = run({ url: 'ws://user:pw@12.12.123.32:8765/ws' })
    await expect(r.p).rejects.toMatchObject({ reason: 'insecure' })
    expect(r.sockets).toHaveLength(0)
    vi.unstubAllGlobals()
    for (const bad of ['12345', '0123456', BAD_LAST, PIN + '=', PIN + 'A', ' ' + PIN]) {
      r = run({ pin: bad })
      await expect(r.p).rejects.toMatchObject({ reason: 'input' })
      expect(r.sockets).toHaveLength(0)
    }
  })
})
