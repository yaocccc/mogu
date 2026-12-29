import { AUTH_VERSION, CHECK_RE, PIN_RE, isDeviceCredential, pairingURL, parseURL } from '@/protocol/auth'
import { oneLine } from './format'
import { finite, obj, parseJSON, str } from './values'
import { closeSocket, reachable, type SocketFactory, type SocketLike } from '@/protocol/client'
import { secureSocket } from '@/protocol/secure.mjs'
import { healthURL } from './daemonurl'

/**
 * Pairing a browser with a daemon (protocol/auth.ts).
 *
 * Links handed out by `mogud --pair`:
 *   - native:  wss://host/ws#pin=<43-char PIN> (also ?pin=…, which is never sent)
 *   - built-in Web: http://192.168.1.5:8765/#pin=<43-char PIN>
 *   - Web UI:  https://web.example/path/#daemon=<encoded ws(s) URL>&pin=<43-char PIN>
 *              (or http://192.168.1.5:8080/#daemon=ws%3A%2F%2F192.168.1.5%3A8765%2Fws&pin=…)
 * Only the bundled UI may submit its own same-origin short link directly.
 * The PIN is never stored, logged or sent in an HTTP request.
 */

export interface PairTarget {
  /** Daemon WebSocket address without query or fragment ('' when none). */
  daemon: string
  /** 43-character pairing PIN (32-byte canonical base64url), or ''. */
  pin: string
  /** The Web root itself identifies the daemon, not an explicit target. */
  short?: boolean
}

// An invalid invitation must still replace an older form. A null result
// means there was no invitation (for instance, an ordinary page anchor).
export type PairLink = PairTarget | 'invalid'

// Reject malformed input before the URL constructor can remove whitespace,
// repair extra slashes or silently drop an empty port.
function linkURL(text: string): URL | null {
  const host = /^(?:https?|wss?):\/\/([^/?#]+)/i.exec(text)?.[1]
  if (!host || host.includes('@') || host.endsWith(':') || /[\\\s]/.test(text)) return null
  const u = parseURL(text)
  return u?.port === '0' ? null : u
}

/** cleanDaemon drops query and fragment from a ws(s) address. */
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
  return v !== null && PIN_RE.test(v) ? v : ''
}

/**
 * parsePairLink reads a pasted or scanned text: a native daemon link, a Web
 * UI pairing link, or a bare PIN. Anything else (another https page, other
 * schemes) is null.
 */
export function parsePairLink(text: string): PairTarget | null {
  const s = text.trim()
  if (!s) return null
  if (PIN_RE.test(s)) return { daemon: '', pin: s }
  const u = linkURL(s)
  if (!u) return null
  const fragment = new URLSearchParams(u.hash.slice(1))
  if (u.protocol === 'https:' || u.protocol === 'http:') {
    const base = s.split('#', 1)[0]
    if (base.includes('?') || [...fragment.keys()].some(k => k !== 'daemon' && k !== 'pin')) return null
    const pin = fragment.get('pin') ?? ''
    const explicit = fragment.get('daemon')
    if (explicit === null) {
      // Only the built-in Web root with exactly #pin=… implies a daemon.
      if (!PIN_RE.test(pin) || s !== base + '#pin=' + pin || !/^https?:\/\/[^/]+\/?$/i.test(base)) return null
      return { daemon: (u.protocol === 'https:' ? 'wss://' : 'ws://') + u.host + '/ws', pin, short: true }
    }
    if (fragment.getAll('daemon').length !== 1 || fragment.getAll('pin').length > 1) return null
    if (/[?#@]/.test(explicit)) return null
    const target = linkURL(explicit)
    const daemon = target && cleanDaemon(target)
    return daemon ? { daemon, pin: pinOf(pin) } : null
  }
  // Native links identify the daemon directly; never ignore a second target.
  if ([...u.searchParams.keys(), ...fragment.keys()].some(k => k !== 'pin')) return null
  const daemon = cleanDaemon(u)
  const pins = [...u.searchParams.getAll('pin'), ...fragment.getAll('pin')]
  return daemon ? { daemon, pin: pins.length === 1 ? pinOf(pins[0]) : '' } : null
}

/** Fragment keys that may hold a secret: always removed from the address bar. */
const SECRET_KEYS = ['pin', 'daemon', 'token', 'url']

/**
 * readPairLink takes a Web UI pairing link (#pin=… or #daemon=…&pin=…) from the page
 * address and removes the fragment at once, so the PIN is not kept in history.
 */
export function readPairLink(loc: Location = window.location, history: History = window.history): PairLink | null {
  const hash = loc.hash.replace(/^#/, '')
  if (!hash) return null
  const p = new URLSearchParams(hash)
  if (!SECRET_KEYS.some((k) => p.has(k))) return null
  const link = loc.href || loc.origin + loc.pathname + loc.search + loc.hash
  try {
    history.replaceState(history.state, '', loc.pathname + loc.search)
  } catch {
    /* ignore */
  }
  if (!p.has('pin') && !p.has('daemon')) return null
  return parsePairLink(link) ?? 'invalid'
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
 * socket (secure.mjs: Noise NNpsk0 using the decoded 32-byte PIN directly as
 * the PSK). The first encrypted message carries the PIN and label; the daemon
 * answers with the check code (onPending); the same socket then receives the
 * credential once the host approves. Nothing is sent after the first message.
 * The socket is always closed. Errors are PairError with a fixed reason.
 *
 * A wrong PIN fails the Noise handshake, so the socket closes before it opens,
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
