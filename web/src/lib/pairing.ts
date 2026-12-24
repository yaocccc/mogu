import { AUTH_VERSION, CHECK_RE, PIN_RE, isDeviceCredential, pairingURL, parseURL } from '@/protocol/auth'
import { oneLine } from './format'
import { finite, obj, parseJSON, str } from './values'
import { closeSocket, reachable, type SocketFactory, type SocketLike } from '@/protocol/client'
import { secureSocket } from '@/protocol/secure.mjs'
import { healthURL } from './daemonurl'

/**
 * Pairing a browser with a daemon (protocol/auth.ts).
 *
 * Links handed out by `mogud pair`:
 *   - same-port Web UI:  https://mogu.example/#pin=1234567
 *   - separate Web UI:   https://web.example/path/#daemon=<encoded ws(s) URL>&pin=1234567
 *   - native daemon:     wss://host/ws#pin=1234567 (also ?pin=…, which is never sent)
 * A link only fills in the form; nothing connects before the user confirms
 * the target. The PIN is never stored, logged or put in a URL that is opened.
 */

export interface PairTarget {
  /** Daemon WebSocket address without query or fragment ('' when none). */
  daemon: string
  /** Seven-digit PIN, or ''. */
  pin: string
}

/** cleanDaemon drops query, fragment and credentials of a ws(s) address. */
function cleanDaemon(u: URL): string {
  if (u.protocol !== 'ws:' && u.protocol !== 'wss:') return ''
  if (u.username || u.password) return ''
  const c = new URL(u.toString())
  c.search = ''
  c.hash = ''
  if (c.pathname === '' || c.pathname === '/') c.pathname = '/ws'
  return c.toString()
}

function pinOf(v: string | null): string {
  const s = (v ?? '').trim()
  return PIN_RE.test(s) ? s : ''
}

/** sameOriginDaemon maps an http(s) WebUI URL to its same-origin ws(s) daemon URL. */
function sameOriginDaemon(u: URL): string {
  if ((u.protocol !== 'http:' && u.protocol !== 'https:') || !u.hostname || u.username || u.password) return ''
  const c = new URL(u.toString())
  c.protocol = u.protocol === 'https:' ? 'wss:' : 'ws:'
  c.search = ''
  c.hash = ''
  const base = c.pathname.replace(/\/+$/, '').replace(/\/index\.html$/, '')
  c.pathname = base + '/ws'
  return c.toString()
}

/**
 * parsePairLink reads a pasted or scanned text: a native daemon link, a Web
 * UI pairing link (#pin=… or #daemon=…&pin=…), or a bare PIN. Anything else
 * (another https page, other schemes) is null.
 */
export function parsePairLink(text: string): PairTarget | null {
  const s = text.trim()
  if (!s) return null
  if (PIN_RE.test(s)) return { daemon: '', pin: s }
  const u = parseURL(s)
  if (!u) return null
  const fragment = new URLSearchParams(u.hash.replace(/^#/, ''))
  const web = u.protocol === 'https:' || u.protocol === 'http:'
  const pin = pinOf(fragment.get('pin')) || (web ? '' : pinOf(u.searchParams.get('pin')))
  let daemon = ''
  if (web) {
    if (fragment.has('daemon')) {
      const target = parseURL(fragment.get('daemon'))
      daemon = target ? cleanDaemon(target) : ''
    } else if (pin) {
      daemon = sameOriginDaemon(u)
    }
  } else {
    daemon = cleanDaemon(u)
  }
  if (!daemon) return null
  return { daemon, pin }
}

/** Fragment keys that may hold a secret: always removed from the address bar. */
const SECRET_KEYS = ['pin', 'daemon', 'token', 'url']

/**
 * readPairLink takes a Web UI pairing link (#pin=… or #daemon=…&pin=…) from
 * the page address and removes the fragment at once, so the PIN is not kept in
 * history. Old "#url=…&token=…" links are removed too and reported as
 * `legacy`: their master token is never used.
 */
export function readPairLink(loc: Location = window.location, history: History = window.history): (PairTarget & { legacy?: boolean }) | null {
  const hash = loc.hash.replace(/^#/, '')
  if (!hash) return null
  const p = new URLSearchParams(hash)
  if (!SECRET_KEYS.some((k) => p.has(k))) return null
  try {
    history.replaceState(history.state, '', loc.pathname + loc.search)
  } catch {
    /* ignore */
  }
  if (p.has('token') || (p.has('url') && !p.has('daemon'))) return { daemon: '', pin: '', legacy: true }
  if (p.has('daemon')) return parsePairLink('https://x/#' + hash) ?? { daemon: '', pin: '' }
  if (loc.href) return parsePairLink(loc.href.split('#')[0] + '#' + hash) ?? { daemon: '', pin: '' }
  return { daemon: '', pin: pinOf(p.get('pin')) }
}

// ---- the pairing exchange ----

export type PairFailure =
  | 'insecure' // not ws(s):// this page may use (protocol/auth.ts)
  | 'input' // bad PIN or label
  | 'unreachable' // no pairing socket
  | 'rejected' // wrong or expired PIN, host cancelled, or the connection ended
  | 'protocol' // out-of-order or invalid reply
  | 'timeout'
  | 'cancelled'

export class PairError extends Error {
  constructor(readonly reason: PairFailure) {
    // Fixed text: never the address, PIN, label or anything the peer sent.
    super('pairing failed: ' + reason)
    this.name = 'PairError'
  }
}

export interface PairResult {
  credential: string
  deviceId: string
}

export interface PairOptions {
  url: string
  pin: string
  label: string
  /** Both sides show this code; the host approves it. */
  onPending: (check: string, expiresAt: number) => void
  signal?: AbortSignal
  socket?: SocketFactory
  /** Time to get the check code, and for the whole exchange (approval included). */
  setupMs?: number
  totalMs?: number
}

let testFactory: SocketFactory | undefined
/** For tests: the socket factory pairDaemon uses when none is passed. */
export function setPairSocketFactory(f: SocketFactory | undefined): void {
  testFactory = f
}

const MAX_LABEL = 64
const MAX_FRAME = 4096

/** defaultLabel names this browser for the host (shown with the check code). */
export function defaultLabel(): string {
  const nav = typeof navigator === 'undefined' ? undefined : navigator
  const ua = nav?.userAgent ?? ''
  const os = /Android/i.test(ua) ? 'Android' : /iPhone|iPad|iPod/i.test(ua) ? 'iOS' : /Mac/i.test(ua) ? 'macOS' : /Windows/i.test(ua) ? 'Windows' : /Linux/i.test(ua) ? 'Linux' : ''
  return os ? 'Mogu Web · ' + os : 'Mogu Web'
}

function cleanLabel(s: string): string {
  return [...oneLine(s.replace(/[\u200b-\u200d]/g, ' '))].slice(0, MAX_LABEL).join('')
}

/**
 * pairDaemon runs one pairing exchange on its own short-lived encrypted
 * socket (secure.mjs: CPace over the PIN, then Noise; the PIN itself is never
 * sent). The first message carries the PIN and label; the daemon answers with
 * the check code (onPending); the same socket then receives the credential
 * once the host approves. Nothing is sent after the first message. The socket
 * is always closed. Errors are PairError with a fixed reason.
 *
 * A wrong PIN fails the key exchange, so the socket closes before it opens,
 * just like an unreachable daemon; the unauthenticated /healthz tells them
 * apart.
 */
export function pairDaemon(opts: PairOptions): Promise<PairResult> {
  const target = pairingURL(opts.url)
  if (!target) return Promise.reject(new PairError('insecure'))
  const label = cleanLabel(opts.label) || defaultLabel()
  if (!PIN_RE.test(opts.pin)) return Promise.reject(new PairError('input'))
  if (opts.signal?.aborted) return Promise.reject(new PairError('cancelled'))
  const make: SocketFactory = opts.socket ?? testFactory ?? ((u, pin) => secureSocket(u, pin, true))
  return new Promise<PairResult>((resolve, reject) => {
    let sock: SocketLike | null = null
    let pending = false
    let done = false
    const timers: ReturnType<typeof setTimeout>[] = []
    const finish = (err: PairError | null, res?: PairResult) => {
      if (done) return
      done = true
      for (const t of timers) clearTimeout(t)
      opts.signal?.removeEventListener('abort', onAbort)
      closeSocket(sock, '')
      sock = null
      if (err) reject(err)
      else resolve(res!)
    }
    const onAbort = () => finish(new PairError('cancelled'))
    opts.signal?.addEventListener('abort', onAbort)
    timers.push(setTimeout(() => !pending && finish(new PairError('timeout')), opts.setupMs ?? 15_000))
    timers.push(setTimeout(() => finish(new PairError('timeout')), opts.totalMs ?? 180_000))
    try {
      sock = make(target, opts.pin)
    } catch {
      finish(new PairError('unreachable'))
      return
    }
    const s = sock
    let opened = false
    s.onopen = () => {
      opened = true
      try {
        s.send(JSON.stringify({ version: AUTH_VERSION, invite: opts.pin, label }))
      } catch {
        finish(new PairError('unreachable'))
      }
    }
    s.onerror = () => {
      /* followed by close */
    }
    s.onclose = () => {
      if (opened) return finish(new PairError('rejected'))
      // Handlers are dropped now: nothing more is read while /healthz is probed.
      closeSocket(sock, '')
      sock = null
      void reachable(healthURL(opts.url)).then((up) => finish(new PairError(up ? 'rejected' : 'unreachable')))
    }
    s.onmessage = (ev) => {
      if (typeof ev.data !== 'string' || ev.data.length > MAX_FRAME) return finish(new PairError('protocol'))
      const m = obj(parseJSON(ev.data))
      if (!m) return finish(new PairError('protocol'))
      switch (m.state) {
        case 'pending': {
          if (pending || typeof m.check !== 'string' || !CHECK_RE.test(m.check)) return finish(new PairError('protocol'))
          pending = true
          const expires = finite(m.expiresAt) ?? Date.now() + 120_000
          try {
            opts.onPending(m.check, expires)
          } catch {
            /* the caller's display must not end the exchange */
          }
          return
        }
        case 'approved': {
          const id = str(m.deviceId)
          if (!pending || !isDeviceCredential(m.credential) || !id || id.length > 128 || !/^[\x21-\x7e]+$/.test(id)) {
            return finish(new PairError('protocol'))
          }
          return finish(null, { credential: m.credential, deviceId: id })
        }
        case 'failed':
          return finish(new PairError('rejected'))
        default:
          return finish(new PairError('protocol'))
      }
    }
  })
}
