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
 *
 * One opt-in exception, fixed at build time: VITE_MOGU_PRIVATE_HTTP_ORIGIN
 * (e.g. "http://10.147.83.2:8443", a literal RFC 1918 IPv4 origin). When the
 * page itself is served from exactly that origin, it may use ws:// to the same
 * host and port — meant for a private, already-encrypted overlay network such
 * as EasyTier. No link or stored setting can enable it.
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

/** isPrivateIPv4: a literal dotted IPv4 address in 10/8, 172.16/12 or 192.168/16. */
export function isPrivateIPv4(hostname: string): boolean {
  const m = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(hostname)
  if (!m) return false
  const b = m.slice(1).map(Number)
  if (b.some((x) => x > 255)) return false
  return b[0] === 10 || (b[0] === 172 && b[1] >= 16 && b[1] <= 31) || (b[0] === 192 && b[1] === 168)
}

/**
 * privateHTTPOrigin validates the build-time opt-in: an http:// origin on a
 * literal RFC 1918 IPv4 address, without user info, path, query or fragment.
 * Returns the canonical origin, or '' when unset or invalid.
 */
export function privateHTTPOrigin(raw: unknown): string {
  if (typeof raw !== 'string') return ''
  const s = raw.trim().replace(/\/$/, '')
  const u = parse(s)
  if (!u || u.protocol !== 'http:' || u.username || u.password || u.search || u.hash || u.pathname !== '/') return ''
  if (!isPrivateIPv4(u.hostname) || u.origin !== s) return ''
  return u.origin
}

const CONFIGURED_PRIVATE_ORIGIN = privateHTTPOrigin(import.meta.env.VITE_MOGU_PRIVATE_HTTP_ORIGIN)

/**
 * privateWSOrigins validates the build-time list of other daemons on the
 * private network (VITE_MOGU_PRIVATE_WS_ORIGINS, comma separated): each item
 * must be a canonical ws://IP:PORT origin on a literal RFC 1918 IPv4 address
 * with an explicit port and nothing else. Invalid items are dropped.
 */
export function privateWSOrigins(raw: unknown): string[] {
  if (typeof raw !== 'string') return []
  const out: string[] = []
  for (const item of raw.split(',')) {
    const s = item.trim()
    const u = parse(s)
    if (!u || u.protocol !== 'ws:' || u.username || u.password || u.search || u.hash || u.pathname !== '/') continue
    if (!isPrivateIPv4(u.hostname) || !u.port || u.origin !== s) continue
    if (!out.includes(u.origin)) out.push(u.origin)
  }
  return out
}

const CONFIGURED_PRIVATE_WS = privateWSOrigins(import.meta.env.VITE_MOGU_PRIVATE_WS_ORIGINS)

function pageOrigin(): string {
  return typeof location === 'undefined' ? '' : location.origin
}

/**
 * privatePageDaemonURL is the same-origin daemon address (ws://host:port/ws)
 * when the page is served from the configured private HTTP origin, else ''.
 */
export function privatePageDaemonURL(page: string = pageOrigin(), configured: string = CONFIGURED_PRIVATE_ORIGIN): string {
  if (!configured || page !== configured) return ''
  return 'ws://' + new URL(configured).host + '/ws'
}

/**
 * isSecureDaemonURL: wss:// anywhere, or ws:// to this computer's literal
 * loopback; without user info, query or fragment. With the build-time private
 * HTTP origin, also ws:// to the page's own host and port while the page is
 * served from exactly that origin, and to the listed private ws origins
 * (VITE_MOGU_PRIVATE_WS_ORIGINS) from that same page only.
 */
export function isSecureDaemonURL(
  url: string,
  page: string = pageOrigin(),
  configured: string = CONFIGURED_PRIVATE_ORIGIN,
  others: readonly string[] = CONFIGURED_PRIVATE_WS,
): boolean {
  const u = parse(url)
  if (!u || u.username || u.password || u.search || u.hash) return false
  if (u.protocol === 'wss:') return !!u.hostname
  if (u.protocol !== 'ws:') return false
  if (isLiteralLoopback(u.hostname)) return true
  if (!configured || page !== configured) return false
  return u.host === new URL(configured).host || others.includes(u.origin)
}

/**
 * pairingURL is the pairing socket next to a daemon address: the last path
 * segment becomes "pair" ("/ws" → "/pair", "/p/ws" → "/p/pair", "/" → "/pair").
 * It returns '' for an address that may not carry a PIN (see isSecureDaemonURL).
 */
export function pairingURL(
  url: string,
  page: string = pageOrigin(),
  configured: string = CONFIGURED_PRIVATE_ORIGIN,
  others: readonly string[] = CONFIGURED_PRIVATE_WS,
): string {
  if (!isSecureDaemonURL(url, page, configured, others)) return ''
  const u = new URL(url)
  const path = u.pathname.replace(/\/+$/, '')
  const i = path.lastIndexOf('/')
  u.pathname = (i >= 0 ? path.slice(0, i + 1) : '/') + PAIR_SEGMENT
  return u.toString()
}
