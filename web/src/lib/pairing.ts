import { AUTH_VERSION, CHECK_RE, PIN_RE, isAllowedDaemonURL, isDeviceCredential, pairingURL } from '@/protocol/auth'
import type { SocketFactory, SocketLike } from '@/protocol/client'

/**
 * Pairing a browser with a daemon (protocol/auth.ts).
 *
 * Links handed out by `mogud --pair`:
 *   - native:  wss://host/ws#pin=1234567 (also ?pin=…, which is never sent)
 *   - Web UI:  https://web.example/path/#daemon=<encoded ws(s) URL>&pin=1234567
 *              (or http://192.168.1.5:8080/#daemon=ws%3A%2F%2F192.168.1.5%3A8765%2Fws&pin=…)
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

/**
 * parsePairLink reads a pasted or scanned text: a native daemon link, a Web
 * UI pairing link, or a bare PIN. Anything else (another https page, other
 * schemes) is null.
 */
export function parsePairLink(text: string): PairTarget | null {
  const s = text.trim()
  if (!s) return null
  if (PIN_RE.test(s)) return { daemon: '', pin: s }
  let u: URL
  try {
    u = new URL(s)
  } catch {
    return null
  }
  if (u.protocol === 'ws:' || u.protocol === 'wss:') {
    const daemon = cleanDaemon(u)
    if (!daemon) return null
    const frag = new URLSearchParams(u.hash.replace(/^#/, ''))
    return { daemon, pin: pinOf(frag.get('pin')) || pinOf(u.searchParams.get('pin')) }
  }
  if (u.protocol === 'https:' || u.protocol === 'http:') {
    const frag = new URLSearchParams(u.hash.replace(/^#/, ''))
    const raw = frag.get('daemon')
    if (!raw) return null
    let d: URL
    try {
      d = new URL(raw)
    } catch {
      return null
    }
    const daemon = cleanDaemon(d)
    if (!daemon) return null
    return { daemon, pin: pinOf(frag.get('pin')) }
  }
  return null
}

/** Fragment keys that may hold a secret: always removed from the address bar. */
const SECRET_KEYS = ['pin', 'daemon', 'token', 'url']

/**
 * readPairLink takes a Web UI pairing link (#daemon=…&pin=…) from the page
 * address and removes the fragment at once, so the PIN is not kept in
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
  return parsePairLink('https://x/#' + hash) ?? { daemon: '', pin: '' }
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
  // eslint-disable-next-line no-control-regex
  return [...s.replace(/[\u0000-\u001f\u007f-\u009f\u200b-\u200f\u202a-\u202e\u2066-\u2069]/g, ' ').replace(/\s+/g, ' ').trim()].slice(0, MAX_LABEL).join('')
}

/**
 * pairDaemon runs one pairing exchange on its own short-lived socket: the
 * first frame carries the PIN and label; the daemon answers with the check
 * code (onPending); the same socket then receives the credential once the
 * host approves. Nothing is sent after the first frame. The socket is always
 * closed. Errors are PairError with a fixed reason.
 */
export function pairDaemon(opts: PairOptions): Promise<PairResult> {
  const target = pairingURL(opts.url)
  if (!target) return Promise.reject(new PairError('insecure'))
  const label = cleanLabel(opts.label) || defaultLabel()
  if (!PIN_RE.test(opts.pin)) return Promise.reject(new PairError('input'))
  if (opts.signal?.aborted) return Promise.reject(new PairError('cancelled'))
  const make: SocketFactory = opts.socket ?? testFactory ?? ((u) => new WebSocket(u) as unknown as SocketLike)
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
      const s = sock
      sock = null
      if (s) {
        s.onopen = s.onmessage = s.onclose = s.onerror = null
        try {
          s.close(1000, '')
        } catch {
          /* already closed */
        }
      }
      if (err) reject(err)
      else resolve(res!)
    }
    const onAbort = () => finish(new PairError('cancelled'))
    opts.signal?.addEventListener('abort', onAbort)
    timers.push(setTimeout(() => !pending && finish(new PairError('timeout')), opts.setupMs ?? 15_000))
    timers.push(setTimeout(() => finish(new PairError('timeout')), opts.totalMs ?? 180_000))
    try {
      sock = make(target)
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
    s.onclose = () => finish(new PairError(opened ? 'rejected' : 'unreachable'))
    s.onmessage = (ev) => {
      if (typeof ev.data !== 'string' || ev.data.length > MAX_FRAME) return finish(new PairError('protocol'))
      let m: Record<string, unknown>
      try {
        m = JSON.parse(ev.data)
      } catch {
        return finish(new PairError('protocol'))
      }
      if (!m || typeof m !== 'object') return finish(new PairError('protocol'))
      switch (m.state) {
        case 'pending': {
          if (pending || typeof m.check !== 'string' || !CHECK_RE.test(m.check)) return finish(new PairError('protocol'))
          pending = true
          const expires = typeof m.expiresAt === 'number' && Number.isFinite(m.expiresAt) ? m.expiresAt : Date.now() + 120_000
          try {
            opts.onPending(m.check, expires)
          } catch {
            /* the caller's display must not end the exchange */
          }
          return
        }
        case 'approved': {
          const id = typeof m.deviceId === 'string' ? m.deviceId : ''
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

/** isPairable: the address may receive a PIN (protocol/auth.ts isAllowedDaemonURL). */
export function isPairable(url: string): boolean {
  return isAllowedDaemonURL(url)
}
