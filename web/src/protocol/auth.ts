/**
 * Transport authentication and pairing (internal/proto/pairing.go).
 *
 * The browser never holds the daemon's master token. It pairs once: the
 * daemon host opens a short pairing window with a 43-character pairing PIN
 * (32 random bytes, unpadded canonical base64url), the page presents the PIN
 * on the separate pairing socket (".../pair"), both sides show the same
 * six-digit check code and the host approves it. Only then the page receives
 * its own device credential ("mogu_dev_…"). It is never put in a URL, query,
 * header, subprotocol or log.
 *
 * Every daemon WebSocket is encrypted end to end (secure.mjs, subprotocol
 * "mogu.noise.v1"): the pairing socket runs Noise NNpsk0 using the decoded
 * 32-byte PIN directly as the PSK, and sends the PIN only in the encrypted
 * pair request; the main socket runs Noise keyed by the device credential,
 * which is then proven inside the encrypted channel. There is no plaintext
 * fallback.
 *
 * Transport depends only on the page itself. An https:// page must use
 * wss:// (browsers block ws:// from it as mixed content), except ws:// to this
 * computer's literal loopback, which never leaves the machine. An http:// page
 * (or no page, in tests) may use ws:// or wss:// to any host. The WebSocket
 * content is encrypted either way, but a page loaded over plain http:// can
 * itself be altered by anyone on the networks in between, so serve the page
 * over https:// (or locally) beyond a trusted network.
 */

import { androidApp } from '@/lib/android'

export const AUTH_VERSION = 3
export const PAIR_SEGMENT = 'pair'

/** A device credential issued by pairing (URL-safe). */
const CREDENTIAL_RE = /^mogu_dev_[A-Za-z0-9_-]{16,240}$/
/** The host's short-lived pairing PIN (32 random bytes, unpadded canonical base64url). */
export { PIN_RE } from '@/protocol/secure.mjs'
/** The check code both sides compare. */
export const CHECK_RE = /^\d{6}$/

export function isDeviceCredential(v: unknown): v is string {
  return typeof v === 'string' && CREDENTIAL_RE.test(v)
}

export function parseURL(url: string | null): URL | null {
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

/** The daemon's default port (proto.DefaultListen). */
export const DEFAULT_DAEMON_PORT = 8765

function pageProtocol(): string {
  return typeof location === 'undefined' ? '' : location.protocol
}

function pageHref(): string {
  return typeof location === 'undefined' ? '' : location.href
}

/** isPlainRemoteURL: a ws:// address that leaves this computer (no TLS; content is still encrypted by secure.mjs). */
export function isPlainRemoteURL(url: string): boolean {
  const u = parseURL(url)
  return !!u && u.protocol === 'ws:' && !!u.hostname && !isLiteralLoopback(u.hostname)
}

/**
 * pageDaemonURL is the suggested daemon address for the address field:
 * ws://<page host>:8765/ws when the page is served over http:// from another
 * computer (the daemon most likely runs there, on its own port), else
 * ws://127.0.0.1:8765/ws. Only a prefill: links, saved daemons and the
 * user's input take precedence.
 */
export function pageDaemonURL(page: string = pageHref()): string {
  const local = `ws://127.0.0.1:${DEFAULT_DAEMON_PORT}/ws`
  const u = parseURL(page)
  if (!u || u.protocol !== 'http:' || !u.hostname) return local
  const h = u.hostname.toLowerCase()
  if (isLiteralLoopback(h) || h.endsWith('.localhost') || h === '0.0.0.0' || h === '[::]') return local
  return `ws://${u.hostname}:${DEFAULT_DAEMON_PORT}/ws`
}

/**
 * isAllowedDaemonURL: an address this page may send a PIN or a credential
 * to — ws:// or wss:// without user info, query or fragment; from an
 * https:// page only wss://, or ws:// to a literal loopback.
 */
export function isAllowedDaemonURL(url: string, page: string = pageProtocol()): boolean {
  const u = parseURL(url)
  if (!u || !u.hostname || u.username || u.password || u.search || u.hash) return false
  if (u.protocol === 'wss:') return true
  if (u.protocol !== 'ws:') return false
  if (isLiteralLoopback(u.hostname)) return true
  if (page === 'https:') return false
  // The APK serves bundled assets over virtual HTTP. Only allow remote ws:
  // to RFC 1918 IPv4 literals; URL has already validated and normalized them.
  return !androidApp || /^(?:10\.\d+|172\.(?:1[6-9]|2\d|3[01])|192\.168)\.\d+\.\d+$/.test(u.hostname)
}

/**
 * pairingURL is the pairing socket next to a daemon address: the last path
 * segment becomes "pair" ("/ws" → "/pair", "/p/ws" → "/p/pair", "/" → "/pair").
 * It returns '' for an address that may not carry a PIN (see isAllowedDaemonURL).
 */
export function pairingURL(url: string, page: string = pageProtocol()): string {
  if (!isAllowedDaemonURL(url, page)) return ''
  const u = new URL(url)
  const path = u.pathname.replace(/\/+$/, '')
  const i = path.lastIndexOf('/')
  u.pathname = (i >= 0 ? path.slice(0, i + 1) : '/') + PAIR_SEGMENT
  return u.toString()
}
