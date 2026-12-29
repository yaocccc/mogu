import { reactive } from 'vue'
import { eventHub, hooks, MoguClient, type CallOptions, type ClientState, type SocketFactory } from '@/protocol/client'
import { LocalCodes, MoguError, errorMessage, localError } from '@/protocol/errors'
import { isDeviceCredential, isLiteralLoopback, pageDaemonURL } from '@/protocol/auth'
import type { DaemonInfo, MethodParams, MethodResults } from '@/protocol/types'

/**
 * The foreground workspace connection. Event listeners and ready hooks registered here
 * survive reconnects and a change of daemon, so stores and features register
 * once at start-up.
 *
 * Which daemons exist and where their device credentials are kept is the
 * daemons store (stores/daemons.ts); this module only holds the live connection. The credential
 * never appears in state, logs or messages.
 */

// Only the embedded page uses its own origin. Standalone Web keeps its prefill.
export const hostedURL = typeof document !== 'undefined' && document.querySelector('meta[name="mogu-hosted"]')
  ? (location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/ws'
  : ''
export const DEFAULT_URL = hostedURL || pageDaemonURL()

// Kept outside both storage and the reactive profile. The daemon replaces
// this credential on restart; fresh connections must ask the same origin.
let localCredential = ''
let firstGrant = false

export function localCredentialFor(url: string): string {
  return url === hostedURL ? localCredential : ''
}

export async function acquireLocalCredential(): Promise<string> {
  if (!hostedURL || !isLiteralLoopback(location.hostname)) return ''
  try {
    const r = await fetch('/web/local', { method: 'POST', mode: 'same-origin', redirect: 'error', signal: AbortSignal.timeout(5000) })
    const value = r.ok && await r.text()
    if (isDeviceCredential(value)) {
      localCredential = value
      firstGrant = true
      return value
    }
  } catch { /* unavailable: fall back to normal pairing */ }
  return ''
}

async function nextLocalCredential() {
  const credential = firstGrant ? localCredential : await acquireLocalCredential()
  firstGrant = false
  return credential
}

export interface ConnectionTarget {
  url: string
  /** This browser's device credential from pairing (protocol/auth.ts). */
  credential: string
}

export const connection = reactive({
  state: 'idle' as ClientState,
  /** Last error, safe to show (never contains the credential). */
  error: '',
  errorCode: '',
  /**
   * Counts open connections in this page; changes on every reconnect and
   * never repeats, even across daemons, so it identifies one connection.
   */
  generation: 0,
  /** URL of the current or last daemon (never with a credential). */
  url: '',
  retryAt: 0,
})

const events = eventHub('mogu: listener failed')
const readyHooks = hooks<[DaemonInfo, { generation: number; restarted: boolean; first: boolean }]>('mogu: ready hook failed')
const resetHooks = hooks<[]>()
const leaveHooks = hooks<[]>('mogu: leave hook failed')
let client: MoguClient | null = null
let lastInfo: DaemonInfo | null = null
let socketFactory: SocketFactory | undefined
/** Open connections so far in this page (connection.generation). */
let opened = 0

/** For tests: replaces the WebSocket factory used by connect(). */
export function setSocketFactory(f: SocketFactory | undefined): void {
  socketFactory = f
}

/**
 * newClient makes an isolated client (background feeds and probes).
 * Its events and hooks never reach the workspace stores.
 */
export function newClient(url: string, credential: string, opts: { callTimeout?: number } = {}): MoguClient {
  const local = credential && credential === localCredentialFor(url)
  return new MoguClient({ url, credential: local ? nextLocalCredential : credential, socket: socketFactory, callTimeout: opts.callTimeout })
}

export function isOpen(): boolean {
  return connection.state === 'open' && client !== null
}

/** call sends one request. It rejects with MoguError (code "not_connected" when offline). */
// Parameters are checked per method (MethodParams), so a field name that is
// not on the wire fails to compile. Methods without a result resolve to void.
export function call<M extends keyof MethodParams>(
  method: M,
  ...args: undefined extends MethodParams[M] ? [params?: MethodParams[M], opts?: CallOptions] : [params: MethodParams[M], opts?: CallOptions]
): Promise<M extends keyof MethodResults ? MethodResults[M] : void>
export function call(method: string, params?: unknown, opts?: CallOptions): Promise<unknown> {
  if (!client) return Promise.reject(localError(LocalCodes.NotConnected, 'not connected to the daemon'))
  return client.call(method, params, opts)
}

/** onEvent listens to a daemon event (or "*") on every connection. */
export const onEvent = events.on

/**
 * onReady runs whenever a connection opens. `restarted` is true when the
 * daemon is a different process than last time (handles are gone), `first`
 * on the first connection to this daemon URL in this page.
 */
export const onReady = readyHooks.on

/**
 * onLeave runs just before onReset, while the old daemon's state is still
 * there: save what must outlive the switch (tabs and drafts).
 */
export const onLeave = leaveHooks.on

/** onReset runs when the user disconnects or switches daemons: drop daemon state. */
export const onReset = resetHooks.on

/** Return an empty string while the address being edited is invalid. */
export function tryNormalizeURL(input: string) {
  try {
    return normalizeURL(input)
  } catch {
    return ''
  }
}

/** normalizeURL accepts host:port, http(s) and ws(s) forms and adds /ws. */
export function normalizeURL(input: string): string {
  let s = input.trim()
  if (!s) return DEFAULT_URL
  if (!/^[a-z]+:\/\//i.test(s)) s = 'ws://' + s
  const u = new URL(s)
  if (u.protocol === 'http:') u.protocol = 'ws:'
  if (u.protocol === 'https:') u.protocol = 'wss:'
  if (u.protocol !== 'ws:' && u.protocol !== 'wss:') throw new Error('unsupported scheme ' + u.protocol)
  if (u.pathname === '' || u.pathname === '/') u.pathname = '/ws'
  u.search = '' // never a credential or PIN in the address
  u.username = ''
  u.password = ''
  u.hash = ''
  return u.toString()
}

/**
 * connect opens a connection to the target and keeps it (reconnecting with
 * back-off after drops). It resolves once daemon.info is verified.
 */
export async function connect(target: ConnectionTarget): Promise<DaemonInfo> {
  const url = normalizeURL(target.url)
  const c = newClient(url, target.credential)
  attachClient(url, c)
  try {
    return await c.connect()
  } catch (e) {
    if (client === c) {
      connection.state = 'failed'
      connection.error = errorMessage(e)
      connection.errorCode = e instanceof MoguError ? e.code : ''
    }
    throw e
  }
}

// Active can authenticate the destination before leaving the old chat.
// Installing it synchronously avoids unmounting the shell and losing scroll.
export function attachClient(url: string, c: MoguClient, ready?: DaemonInfo) {
  disconnect(url === connection.url)
  connection.url = url
  connection.error = ''
  connection.errorCode = ''
  client = c
  c.on('*', (data, event) => {
    if (client === c) events.dispatch(event, data)
  })
  c.onState((s) => {
    if (client !== c) return
    connection.state = s
    connection.retryAt = c.retryAt
    if (c.error) {
      connection.error = errorMessage(c.error)
      connection.errorCode = c.error.code
    }
  })
  const openedClient = (info: DaemonInfo) => {
    if (client !== c) return
    const generation = ++opened
    const restarted = !!lastInfo && (lastInfo.pid !== info.pid || lastInfo.startedAt !== info.startedAt)
    const first = !lastInfo
    lastInfo = info
    connection.generation = generation
    connection.error = ''
    connection.errorCode = ''
    readyHooks.forEach(fn => fn(info, { generation, restarted, first }))
  }
  c.onReady(openedClient)
  if (ready) {
    connection.state = 'open'
    openedClient(ready)
  }
}

/** disconnect closes the connection; daemon state is reset unless `keepState`. */
export function disconnect(keepState = false): void {
  const c = client
  client = null
  if (c) c.close()
  connection.state = 'idle'
  connection.retryAt = 0
  if (!keepState) {
    lastInfo = null
    leaveHooks.forEach(fn => fn())
    resetHooks.forEach(fn => fn())
  }
}

/** retryNow skips the remaining reconnect delay. */
export function retryNow(): void {
  client?.retryNow()
}
