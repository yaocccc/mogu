import { parseJSON } from '@/lib/values'
import { MoguError, LocalCodes, localError } from './errors'
import { Codes, Events, FeaturePluginBlocks, FeatureToolViews, FeatureUsageSettings, Methods, PROTOCOL_VERSION } from './types'
import { isAllowedDaemonURL, isDeviceCredential } from './auth'
import { secureSocket } from './secure.mjs'
import type { DaemonInfo, EventPayloads, Frame, MethodResults, PluginCommands, PluginPlan, PluginSidebar } from './types'

/** The subset of the browser WebSocket the client uses (tests pass fakes). */
export interface SocketLike {
  readonly readyState: number
  send(data: string): void
  close(code?: number, reason?: string): void
  onopen: ((ev: unknown) => void) | null
  onmessage: ((ev: { data: unknown }) => void) | null
  onclose: ((ev: unknown) => void) | null
  onerror: ((ev: unknown) => void) | null
}
/**
 * Opens an authenticated, encrypted daemon socket (secure.mjs): `secret` is
 * the device credential, or the PIN on the pairing socket. The returned
 * socket carries plain JSON text and opens only after the handshake.
 */
export type SocketFactory = (url: string, secret: string) => SocketLike

export function closeSocket(socket: SocketLike | null, reason: string) {
  if (!socket) return
  socket.onopen = socket.onmessage = socket.onclose = socket.onerror = null
  try {
    socket.close(1000, reason)
  } catch { /* already closed */ }
}

export type ClientState =
  | 'idle' // not started
  | 'connecting' // first attempt in progress
  | 'open' // daemon.info verified; calls are sent
  | 'reconnecting' // lost after being open; retrying with back-off
  | 'failed' // gave up (first attempt failed, or wrong protocol)
  | 'closed' // closed by the user

export interface ClientOptions {
  /** WebSocket URL, e.g. wss://mogu.example/ws (never with a credential). */
  url: string
  /** This browser's device credential from pairing (auth.ts). */
  credential: string
  socket?: SocketFactory
  /** First and last reconnect delay; doubles in between (TUI: 250 ms → 8 s). */
  minDelay?: number
  maxDelay?: number
  /** Calls without a reply after this end as "outcome unknown". */
  callTimeout?: number
}

export interface CallOptions {
  timeout?: number
}

type Listener = (data: unknown, event: string) => void

// Both the socket and the connection store dispatch a snapshot. An event
// listener may remove itself or throw without affecting the other listeners.
export function eventHub(error: string) {
  const listeners = new Map<string, Set<Listener>>()
  function on<E extends keyof EventPayloads>(event: E, fn: (data: EventPayloads[E], event: E) => void): () => void
  function on(event: string, fn: Listener): () => void
  function on(event: string, fn: Listener): () => void {
    const set = listeners.get(event) ?? new Set<Listener>()
    listeners.set(event, set)
    set.add(fn)
    return () => set.delete(fn)
  }
  function dispatch(event: string, data: unknown) {
    for (const key of [event, '*']) {
      for (const fn of [...listeners.get(key) ?? []]) {
        try {
          fn(data, event)
        } catch (e) {
          console.error(error, event, e)
        }
      }
    }
  }
  return { on, dispatch }
}

/** Snapshot callbacks on dispatch. Exceptions propagate unless a reporter is set. */
export function hooks<T extends unknown[]>(report?: string) {
  const all = new Set<(...args: T) => void>()
  function on(fn: (...args: T) => void): () => void {
    all.add(fn)
    return () => all.delete(fn)
  }
  function forEach(invoke: (fn: (...args: T) => void) => void) {
    for (const fn of [...all]) {
      try {
        invoke(fn)
      } catch (e) {
        if (!report) throw e
        console.error(report, e)
      }
    }
  }
  return { on, forEach }
}

interface Pending {
  method: string
  resolve: (v: unknown) => void
  reject: (e: MoguError) => void
  timer: ReturnType<typeof setTimeout> | undefined
}

/** Close code of a refused device credential (unauthenticated hint). */
const UNAUTHORIZED_CLOSE = 4401

/**
 * reachable reports whether anything answers HTTP at a daemon's /healthz
 * (healthURL). Browsers hide why a WebSocket failed, so after a failed
 * connection this only tells us if HTTP is reachable, not whether a device
 * was refused. The request carries no credential, cookie or referrer, and
 * no-cors means its answer is never read: only that one arrived.
 */
export async function reachable(healthz: string, timeoutMs = 2000, fetcher: typeof fetch | undefined = globalThis.fetch): Promise<boolean> {
  if (!healthz || !fetcher) return false
  const ctl = typeof AbortController !== 'undefined' ? new AbortController() : null
  const timer = setTimeout(() => ctl?.abort(), timeoutMs)
  try {
    await fetcher(healthz, { mode: 'no-cors', cache: 'no-store', credentials: 'omit', referrerPolicy: 'no-referrer', signal: ctl?.signal })
    return true
  } catch {
    return false
  } finally {
    clearTimeout(timer)
  }
}

/**
 * MoguClient is one logical connection to a daemon. It verifies
 * daemon.info on every (re)connect, matches replies by id, and reconnects
 * with back-off after a connection that was open is lost.
 *
 * A request that was sent but has no reply when the connection drops ends
 * with code "unknown" and is never sent again: the daemon may already have
 * acted on it. Calls made while not open fail at once with "not_connected"
 * (nothing was sent).
 */
export class MoguClient {
  readonly url: string
  private readonly credential: string
  private readonly makeSocket: SocketFactory
  private readonly minDelay: number
  private readonly maxDelay: number
  private readonly callTimeout: number
  private readonly compactTimeout: number

  state: ClientState = 'idle'
  /** Increments each time a connection becomes open. */
  generation = 0
  info: DaemonInfo | null = null
  // A plugin update can arrive between daemon.info and the
  // client.enableFeatures acknowledgement, before stores see onReady.
  private openingInfo?: DaemonInfo
  /** Last failure, without secrets. */
  error: MoguError | null = null
  /** When the next reconnect attempt starts (ms since epoch), or 0. */
  retryAt = 0

  private socket: SocketLike | null = null
  private nextId = 1
  private pending = new Map<number, Pending>()
  private events = eventHub('mogu: event listener failed')
  private stateListeners = hooks<[ClientState]>()
  private readyListeners = hooks<[DaemonInfo, number]>()
  private delay: number
  private retryTimer: ReturnType<typeof setTimeout> | undefined
  private everOpen = false
  private firstAttempt: { resolve: (i: DaemonInfo) => void; reject: (e: MoguError) => void } | null = null

  constructor(opts: ClientOptions) {
    this.url = opts.url
    this.credential = opts.credential
    this.makeSocket = opts.socket ?? ((u, credential) => secureSocket(u, credential))
    this.minDelay = opts.minDelay ?? 250
    this.maxDelay = opts.maxDelay ?? 8000
    this.callTimeout = opts.callTimeout ?? 45_000
    // Compaction waits for the native turn to finish, not just the start ACK.
    this.compactTimeout = opts.callTimeout ?? 6 * 60_000
    this.delay = this.minDelay
  }

  /** connect opens the first connection. It rejects (state "failed") if that fails. */
  connect(): Promise<DaemonInfo> {
    if (this.state !== 'idle') return Promise.reject(localError(LocalCodes.NotConnected, 'already started'))
    // Only a paired device credential, and only over an allowed transport
    // (protocol/auth.ts): never a master token, and from an https:// page
    // never plain ws:// to another computer.
    const refused = !isAllowedDaemonURL(this.url)
      ? localError(LocalCodes.Insecure, 'an https:// page needs wss:// (or open Mogu Web over http://)')
      : !isDeviceCredential(this.credential)
        ? localError(LocalCodes.NotPaired, 'this browser is not paired with the daemon')
        : null
    if (refused) {
      this.error = refused
      this.setState('failed')
      return Promise.reject(refused)
    }
    return new Promise((resolve, reject) => {
      this.firstAttempt = { resolve, reject }
      this.setState('connecting')
      this.attempt()
    })
  }

  /** close stops the connection and every retry. Pending calls end as unknown. */
  close(): void {
    clearTimeout(this.retryTimer)
    this.retryAt = 0
    const s = this.socket
    this.socket = null
    this.failPending()
    closeSocket(s, 'bye')
    this.rejectFirst(localError(LocalCodes.ConnectFailed, 'closed'))
    this.setState('closed')
  }

  /**
   * retryNow skips the remaining back-off delay. While an attempt is in
   * flight (socket set, handshake not answered) it does nothing: that attempt
   * ends by reply, close or its own timeout.
   */
  retryNow(): void {
    if (this.state !== 'reconnecting' || this.socket) return
    clearTimeout(this.retryTimer)
    this.retryAt = 0
    this.attempt()
  }

  call<M extends keyof MethodResults>(method: M, params?: unknown, opts?: CallOptions): Promise<MethodResults[M]>
  call<T = unknown>(method: string, params?: unknown, opts?: CallOptions): Promise<T>
  call(method: string, params?: unknown, opts?: CallOptions): Promise<unknown> {
    if (this.state !== 'open' || !this.socket) {
      return Promise.reject(localError(LocalCodes.NotConnected, 'not connected to the daemon'))
    }
    const timeout = method === Methods.SessionCompact ? this.compactTimeout : this.callTimeout
    return this.send(this.socket, method, params, opts?.timeout ?? timeout)
  }

  /** on listens to one event name, or "*" for all. Returns the remover. */
  on<E extends keyof EventPayloads>(event: E, fn: (data: EventPayloads[E], event: E) => void): () => void
  on(event: string, fn: Listener): () => void
  on(event: string, fn: Listener) {
    return this.events.on(event, fn)
  }
  onState(fn: (s: ClientState) => void) {
    return this.stateListeners.on(fn)
  }
  /** onReady runs on every open connection: the first and each reconnect. */
  onReady(fn: (info: DaemonInfo, generation: number) => void) {
    return this.readyListeners.on(fn)
  }

  // ---- internals ----

  // After sleep a dead socket can still look open, even delivering buffered
  // patches. Require a fresh round trip before trusting that connection.
  private visibilityEpoch = 0
  private onVisibility = () => {
    const epoch = ++this.visibilityEpoch
    if (document.hidden) return
    if (this.state === 'reconnecting') return this.retryNow()
    const socket = this.socket
    if (!socket || this.state !== 'open') return
    void this.call(Methods.DaemonInfo, {}, { timeout: 10_000 }).catch(() => {
      if (epoch === this.visibilityEpoch) this.abandon(socket, 'no reply after returning to the foreground')
    })
  }

  private setState(s: ClientState) {
    if (this.state === s) return
    if (s === 'open') globalThis.document?.addEventListener?.('visibilitychange', this.onVisibility)
    if (s === 'failed' || s === 'closed') globalThis.document?.removeEventListener?.('visibilitychange', this.onVisibility)
    this.state = s
    this.stateListeners.forEach(fn => fn(s))
  }

  private attempt() {
    let socket: SocketLike
    try {
      socket = this.makeSocket(this.url, this.credential)
    } catch {
      this.lost(null, localError(LocalCodes.ConnectFailed, 'cannot open a WebSocket to ' + this.url))
      return
    }
    this.openingInfo = undefined
    this.socket = socket
    socket.onopen = () => {
      if (this.socket !== socket) return
      this.send(socket, Methods.DaemonInfo, {}, this.callTimeout, true).then(
        async (v) => {
          const info = v as DaemonInfo
          const features = ['logicalSessionsV1', 'modelRoutesV1'].filter(f => info?.features?.includes(f))
          if (info?.protocol !== PROTOCOL_VERSION || !features.length) return this.opened(socket, info)
          try {
            const ack = await this.send(socket, Methods.ClientEnableFeatures, { features }, this.callTimeout, true) as { features: string[] }
            if (!features.every(f => ack.features?.includes(f))) throw new Error('incomplete feature negotiation')
            // These capabilities are advertised without additional negotiation.
            for (const f of ['nativeHandoff', 'filePreviewV1', 'pluginsV1', 'pluginSettingsV1', 'pluginActionsV1', FeaturePluginBlocks, 'pluginReloadV1', 'pluginPanelsV1', 'toolDisplayV1', FeatureToolViews, FeatureUsageSettings]) if (info.features?.includes(f)) features.push(f)
            this.opened(socket, { ...info, features })
          } catch {
            this.abandon(socket, 'feature negotiation failed')
          }
        },
        // No reply (timeout) or an error reply: this socket never opens. A
        // close that already arrived (e.g. 4401) was handled by onclose and
        // left this.socket changed, so abandon does nothing then.
        () => this.abandon(socket, 'no valid reply to daemon.info'),
      )
    }
    socket.onmessage = (ev) => {
      if (this.socket === socket) this.receive(ev.data)
    }
    socket.onerror = () => {
      /* followed by close */
    }
    socket.onclose = (ev) => {
      if (this.socket !== socket) return
      // Only the close code is used, never the peer's reason text.
      const refused = (ev as { code?: unknown } | null)?.code === UNAUTHORIZED_CLOSE
      this.lost(socket, refused ? localError(LocalCodes.Unauthorized, 'the daemon did not accept this device credential') : null)
    }
  }

  private opened(socket: SocketLike, info: DaemonInfo) {
    if (this.socket !== socket) return
    if (!info || info.protocol !== PROTOCOL_VERSION) {
      const err = localError(
        LocalCodes.Incompatible,
        `unsupported daemon protocol ${info?.protocol} (expected ${PROTOCOL_VERSION})`,
      )
      this.error = err
      this.socket = null
      closeSocket(socket, 'incompatible')
      this.failPending()
      this.rejectFirst(err)
      this.setState('failed')
      return
    }
    this.openingInfo = undefined
    this.info = info
    this.error = null
    this.everOpen = true
    this.delay = this.minDelay
    this.retryAt = 0
    this.generation++
    this.setState('open')
    const first = this.firstAttempt
    this.firstAttempt = null
    first?.resolve(info)
    const generation = this.generation
    this.readyListeners.forEach(fn => fn(info, generation))
  }

  /** abandon drops the current socket once, through lost. */
  private abandon(socket: SocketLike, why: string) {
    if (this.socket !== socket) return
    this.lost(socket, localError(LocalCodes.ConnectFailed, why))
    socket.close()
  }

  private lost(socket: SocketLike | null, err: MoguError | null) {
    if (socket) socket.onopen = socket.onmessage = socket.onclose = socket.onerror = null
    this.socket = null
    this.failPending()
    if (!this.everOpen) {
      const e = err ?? localError(LocalCodes.ConnectFailed, 'cannot connect to ' + this.url)
      this.error = e
      this.rejectFirst(e)
      this.setState('failed')
      return
    }
    this.error = err ?? localError(Codes.Unknown, 'connection lost')
    const delay = this.delay
    this.delay = Math.min(this.maxDelay, this.delay * 2)
    this.retryAt = Date.now() + delay
    // Another failed retry keeps the state but moves retryAt and the error.
    if (this.state === 'reconnecting') this.stateListeners.forEach(fn => fn('reconnecting'))
    else this.setState('reconnecting')
    clearTimeout(this.retryTimer)
    this.retryTimer = setTimeout(() => {
      this.retryAt = 0
      if (this.state === 'reconnecting') this.attempt()
    }, delay)
  }

  private rejectFirst(e: MoguError) {
    const first = this.firstAttempt
    this.firstAttempt = null
    first?.reject(e)
  }

  private failPending() {
    const pending = [...this.pending.values()]
    this.pending.clear()
    for (const p of pending) {
      clearTimeout(p.timer)
      p.reject(localError(Codes.Unknown, `connection lost before the reply to ${p.method}; outcome unknown`))
    }
  }

  private send(socket: SocketLike, method: string, params: unknown, timeout: number, internal = false): Promise<unknown> {
    const id = this.nextId++
    return new Promise((resolve, reject) => {
      const entry: Pending = { method, resolve, reject, timer: undefined }
      if (timeout > 0 && Number.isFinite(timeout)) {
        entry.timer = setTimeout(() => {
          if (this.pending.delete(id)) {
            reject(localError(Codes.Unknown, `no reply to ${method}; outcome unknown`))
          }
        }, timeout)
      }
      this.pending.set(id, entry)
      try {
        socket.send(JSON.stringify({ id, method, params: params ?? {} }))
      } catch {
        this.pending.delete(id)
        clearTimeout(entry.timer)
        reject(localError(internal ? LocalCodes.ConnectFailed : LocalCodes.NotConnected, 'not connected to the daemon'))
      }
    })
  }

  private receive(raw: unknown) {
    if (typeof raw !== 'string') return
    const f = parseJSON(raw) as Frame
    if (!f || typeof f !== 'object') return
    if (typeof f.event === 'string' && f.event) {
      if (this.openingInfo?.features?.includes('pluginsV1')) {
        if (f.event === Events.PluginCommandsChanged) {
          const change = f.data as PluginCommands
          this.openingInfo.pluginCommands = change?.commands ?? []
          this.openingInfo.pluginBindings = change?.bindings
        }
        if (f.event === Events.PluginsChanged) {
          const widgets = (f.data as EventPayloads['plugins.changed'])?.widgets
          if (Array.isArray(widgets)) this.openingInfo.pluginWidgets = widgets
        }
        if (f.event === Events.PluginSidebarChanged) {
          this.openingInfo.pluginSidebar = (f.data as PluginSidebar)?.items ?? []
          this.openingInfo.pluginFooter = (f.data as PluginSidebar)?.footer
        }
        if (f.event === Events.PluginPlanChanged) this.openingInfo.planPlacement = (f.data as PluginPlan)?.placement ?? ''
      }
      this.events.dispatch(f.event, f.data)
      return
    }
    if (typeof f.id !== 'number') return
    const p = this.pending.get(f.id)
    if (!p) return // late reply after a timeout: ignore
    this.pending.delete(f.id)
    clearTimeout(p.timer)
    if (p.method === Methods.DaemonInfo && this.state !== 'open') this.openingInfo = f.result as DaemonInfo | undefined
    if (f.error) p.reject(MoguError.fromWire(f.error))
    else p.resolve(f.result ?? {})
  }
}
