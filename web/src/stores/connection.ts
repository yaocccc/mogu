import { reactive } from 'vue'
import { MoguClient } from '@/protocol/client'
import type { CallOptions, ClientState, SocketFactory } from '@/protocol/client'
import { LocalCodes, MoguError, errorMessage } from '@/protocol/errors'
import type { DaemonInfo, EventPayloads, MethodParams, MethodResults } from '@/protocol/types'

/**
 * The one daemon connection. Event listeners and ready hooks registered here
 * survive reconnects and a change of daemon, so stores and features register
 * once at start-up.
 *
 * Which daemons exist and where their tokens are kept is the daemons store
 * (stores/daemons.ts); this module only holds the live connection. The token
 * never appears in state, logs or messages.
 */

export const DEFAULT_URL = 'ws://127.0.0.1:8765/ws'

export interface ConnectionTarget {
  url: string
  token: string
  /** Unused here; kept so older callers compile (the daemons store saves tokens). */
  remember?: boolean
}

export const connection = reactive({
  state: 'idle' as ClientState,
  /** Last error, safe to show (never contains the token). */
  error: '',
  errorCode: '',
  /**
   * Counts open connections in this page; changes on every reconnect and
   * never repeats, even across daemons, so it identifies one connection.
   */
  generation: 0,
  /** URL of the current or last daemon (without token). */
  url: '',
  retryAt: 0,
})

type Listener = (data: unknown, event: string) => void
type ReadyHook = (info: DaemonInfo, ctx: { generation: number; restarted: boolean; first: boolean }) => void

const listeners = new Map<string, Set<Listener>>()
const readyHooks = new Set<ReadyHook>()
const resetHooks = new Set<() => void>()
const leaveHooks = new Set<() => void>()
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
 * newClient makes a separate, short-lived client (probes and connection
 * tests of other daemons). It shares nothing with the live connection.
 */
export function newClient(url: string, token: string, opts: { callTimeout?: number } = {}): MoguClient {
  return new MoguClient({ url, token, socket: socketFactory, callTimeout: opts.callTimeout })
}

export function getClient(): MoguClient | null {
  return client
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
  if (!client) return Promise.reject(new MoguError(LocalCodes.NotConnected, 'not connected to the daemon', { local: true }))
  return client.call(method, params, opts)
}

/** onEvent listens to a daemon event (or "*") on every connection. */
export function onEvent<E extends keyof EventPayloads>(event: E, fn: (data: EventPayloads[E], event: E) => void): () => void
export function onEvent(event: string, fn: Listener): () => void
export function onEvent(event: string, fn: Listener): () => void {
  let set = listeners.get(event)
  if (!set) listeners.set(event, (set = new Set()))
  set.add(fn)
  return () => set!.delete(fn)
}

/**
 * onReady runs whenever a connection opens. `restarted` is true when the
 * daemon is a different process than last time (handles are gone), `first`
 * on the first connection to this daemon URL in this page.
 */
export function onReady(fn: ReadyHook): () => void {
  readyHooks.add(fn)
  return () => readyHooks.delete(fn)
}

/**
 * onLeave runs just before onReset, while the old daemon's state is still
 * there: save what must outlive the switch (tabs and drafts).
 */
export function onLeave(fn: () => void): () => void {
  leaveHooks.add(fn)
  return () => leaveHooks.delete(fn)
}

/** onReset runs when the user disconnects or switches daemons: drop daemon state. */
export function onReset(fn: () => void): () => void {
  resetHooks.add(fn)
  return () => resetHooks.delete(fn)
}

function dispatch(event: string, data: unknown) {
  for (const key of [event, '*']) {
    for (const fn of [...(listeners.get(key) ?? [])]) {
      try {
        fn(data, event)
      } catch (e) {
        console.error('mogu: listener failed', event, e)
      }
    }
  }
}

/**
 * readHashTarget takes #url=…&token=… from the address, then removes the
 * fragment at once so the token is not kept in history or shown.
 */
export function readHashTarget(loc: Location = window.location, history: History = window.history): Partial<ConnectionTarget> | null {
  const hash = loc.hash.replace(/^#/, '')
  if (!hash) return null
  const p = new URLSearchParams(hash)
  const url = p.get('url') ?? ''
  const token = p.get('token') ?? ''
  if (!url && !token) return null
  try {
    history.replaceState(history.state, '', loc.pathname + loc.search)
  } catch {
    /* ignore */
  }
  return { url, token }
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
  u.searchParams.delete('token')
  u.hash = ''
  return u.toString()
}

/**
 * connect opens a connection to the target and keeps it (reconnecting with
 * back-off after drops). It resolves once daemon.info is verified.
 */
export async function connect(target: ConnectionTarget): Promise<DaemonInfo> {
  const url = normalizeURL(target.url)
  const sameDaemon = url === connection.url
  disconnect(sameDaemon)
  connection.url = url
  connection.error = ''
  connection.errorCode = ''
  const c = new MoguClient({ url, token: target.token, socket: socketFactory })
  client = c
  c.on('*', (data, event) => {
    if (client === c) dispatch(event, data)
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
  c.onReady((info) => {
    if (client !== c) return
    const generation = ++opened
    const restarted = !!lastInfo && (lastInfo.pid !== info.pid || lastInfo.startedAt !== info.startedAt)
    const first = !lastInfo
    lastInfo = info
    connection.generation = generation
    connection.error = ''
    connection.errorCode = ''
    for (const fn of [...readyHooks]) {
      try {
        fn(info, { generation, restarted, first })
      } catch (e) {
        console.error('mogu: ready hook failed', e)
      }
    }
  })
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

/** disconnect closes the connection; daemon state is reset unless `keepState`. */
export function disconnect(keepState = false): void {
  const c = client
  client = null
  if (c) c.close()
  connection.state = 'idle'
  connection.retryAt = 0
  if (!keepState) {
    lastInfo = null
    for (const fn of [...leaveHooks]) {
      try {
        fn()
      } catch (e) {
        console.error('mogu: leave hook failed', e)
      }
    }
    for (const fn of [...resetHooks]) fn()
  }
}

/** retryNow skips the remaining reconnect delay. */
export function retryNow(): void {
  client?.retryNow()
}
