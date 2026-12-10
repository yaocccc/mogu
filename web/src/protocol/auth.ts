/**
 * Transport authentication and pairing (internal/proto/pairing.go).
 *
 * The browser never holds the daemon's master token. It pairs once: the
 * daemon host opens a short pairing window with a seven-digit PIN, the page
 * presents the PIN on the separate pairing socket (".../pair"), both sides
 * show the same six-digit check code and the host approves it. Only then the
 * page receives its own device credential ("mogu_dev_…"), which it offers as
 * the WebSocket subprotocol "mogu.auth.<credential>" next to "mogu.v1" — never
 * in a URL, query or log.
 *
 * Remote daemons are reached only over wss:// (TLS at a trusted proxy, or an
 * SSH tunnel to this computer's loopback, which may use ws://).
 */

export const AUTH_VERSION = 1
export const WS_SUBPROTOCOL = 'mogu.v1'
export const WS_AUTH_PREFIX = 'mogu.auth.'
export const DEVICE_CREDENTIAL_PREFIX = 'mogu_dev_'
export const PAIR_SEGMENT = 'pair'

/** A device credential issued by pairing (URL-safe, usable as a subprotocol token). */
const CREDENTIAL_RE = /^mogu_dev_[A-Za-z0-9_-]{16,240}$/
/** The host's short-lived pairing PIN. */
export const PIN_RE = /^\d{7}$/
/** The check code both sides compare. */
export const CHECK_RE = /^\d{6}$/

export function isDeviceCredential(v: unknown): v is string {
  return typeof v === 'string' && CREDENTIAL_RE.test(v)
}

/** authProtocols is the subprotocol list offered on the main WebSocket. */
export function authProtocols(credential: string): string[] {
  return [WS_SUBPROTOCOL, WS_AUTH_PREFIX + credential]
}

function parse(url: string): URL | null {
  try {
    return url ? new URL(url) : null
  } catch {
    return null
  }
}

/**
 * isLiteralLoopback: "localhost" or a literal loopback IP (127.0.0.0/8, ::1).
 * Names that merely resolve to loopback (e.g. *.localhost) do not count.
 */
export function isLiteralLoopback(hostname: string): boolean {
  const h = hostname.toLowerCase().replace(/^\[|\]$/g, '')
  if (h === 'localhost' || h === '::1') return true
  const m = /^127\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(h)
  return !!m && m.slice(1).every((x) => Number(x) <= 255)
}

/**
 * isSecureDaemonURL: wss:// anywhere, or ws:// to this computer's literal
 * loopback; without user info, query or fragment.
 */
export function isSecureDaemonURL(url: string): boolean {
  const u = parse(url)
  if (!u || u.username || u.password || u.search || u.hash) return false
  if (u.protocol === 'wss:') return !!u.hostname
  return u.protocol === 'ws:' && isLiteralLoopback(u.hostname)
}

/**
 * pairingURL is the pairing socket next to a daemon address: the last path
 * segment becomes "pair" ("/ws" → "/pair", "/p/ws" → "/p/pair", "/" → "/pair").
 * It returns '' for an address that may not carry a PIN (see isSecureDaemonURL).
 */
export function pairingURL(url: string): string {
  if (!isSecureDaemonURL(url)) return ''
  const u = new URL(url)
  const path = u.pathname.replace(/\/+$/, '')
  const i = path.lastIndexOf('/')
  u.pathname = (i >= 0 ? path.slice(0, i + 1) : '/') + PAIR_SEGMENT
  return u.toString()
}
