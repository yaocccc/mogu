/**
 * Helpers for daemon addresses (WebSocket URLs without a token). Nothing here
 * ever returns a URL's query, fragment or credentials: a token may travel in
 * the query of the URL actually opened.
 */

import { isPlainRemoteURL, parseURL } from '@/protocol/auth'
export { parseURL } from '@/protocol/auth'

/** hostPort is the URL's host and port only, e.g. "127.0.0.1:8765". */
export function hostPort(url: string): string {
  const u = parseURL(url)
  if (!u) return ''
  const port = u.port || (u.protocol === 'wss:' || u.protocol === 'https:' ? '443' : '80')
  return u.hostname.includes(':') && !u.hostname.startsWith('[') ? `[${u.hostname}]:${port}` : `${u.hostname}:${port}`
}

/**
 * isBlockedByPage: an https page may not open ws:// to another computer
 * (mixed content); ws:// to a literal loopback stays allowed. The one rule
 * for which addresses are used is protocol/auth.ts (isAllowedDaemonURL).
 */
export function isBlockedByPage(url: string, pageProtocol: string = typeof location === 'undefined' ? 'http:' : location.protocol): boolean {
  return pageProtocol === 'https:' && isPlainRemoteURL(url)
}

/**
 * healthURL is the daemon's unauthenticated /healthz next to its WebSocket
 * path (ws://h:p/ws → http://h:p/healthz; a proxy prefix is kept).
 */
export function healthURL(url: string): string {
  const u = parseURL(url)
  if (!u || (u.protocol !== 'ws:' && u.protocol !== 'wss:')) return ''
  const h = new URL('healthz', u.protocol === 'wss:' ? 'https://' + u.host + u.pathname : 'http://' + u.host + u.pathname)
  return h.origin + h.pathname
}
