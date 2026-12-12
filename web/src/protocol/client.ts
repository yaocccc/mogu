import { MoguError, LocalCodes } from './errors'
import { Codes, Methods, PROTOCOL_VERSION } from './types'
import { authProtocols, isAllowedDaemonURL, isDeviceCredential } from './auth'
import type { DaemonInfo, EventPayloads, Frame, MethodResults } from './types'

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
/** Opens a WebSocket; `protocols` is the offered subprotocol list (auth.ts). */
export type SocketFactory = (url: string, protocols?: string[]) => SocketLike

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

interface Pending {
  method: string
  resolve: (v: unknown) => void
  reject: (e: MoguError) => void
  timer: ReturnType<typeof setTimeout> | undefined
}

/**
 * reachable reports whether anything answers HTTP at a daemon's /healthz
 * (healthURL). Browsers hide why a WebSocket failed, so after a failed
 * connection this tells "refused" (not paired, or not a Mogu daemon) from
 * "cannot reach". The request carries no credential, cookie or referrer, and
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

  state: ClientState = 'idle'
  /** Increments each time a connection becomes open. */
  generation = 0
  info: DaemonInfo | null = null
  /** Last failure, without secrets. */
  error: MoguError | null = null
  /** When the next reconnect attempt starts (ms since epoch), or 0. */
  retryAt = 0

  private socket: SocketLike | null = null
  private nextId = 1
  private pending = new Map<number, Pending>()
  private listeners = new Map<string, Set<Listener>>()
  private stateListeners = new Set<(s: ClientState) => void>()
  private readyListeners = new Set<(info: DaemonInfo, generation: number) => void>()
  private delay: number
  private retryTimer: ReturnType<typeof setTimeout> | undefined
  private everOpen = false
  private firstAttempt: { resolve: (i: DaemonInfo) => void; reject: (e: MoguError) => void } | null = null

  constructor(opts: ClientOptions) {
    this.url = opts.url
    this.credential = opts.credential
    this.makeSocket = opts.socket ?? ((u, protocols) => new WebSocket(u, protocols) as unknown as SocketLike)
    this.minDelay = opts.minDelay ?? 250
    this.maxDelay = opts.maxDelay ?? 8000
    this.callTimeout = opts.callTimeout ?? 45_000
    this.delay = this.minDelay
  }

  /** connect opens the first connection. It rejects (state "failed") if that fails. */
  connect(): Promise<DaemonInfo> {
    if (this.state !== 'idle') return Promise.reject(new MoguError(LocalCodes.NotConnected, 'already started', { local: true }))
    // Only a paired device credential, and only over an allowed transport
    // (protocol/auth.ts): never a master token, and from an https:// page
    // never plain ws:// to another computer.
    const refused = !isAllowedDaemonURL(this.url)
      ? new MoguError(LocalCodes.Insecure, 'an https:// page needs wss:// (or open Mogu Web over http://)', { local: true })
      : !isDeviceCredential(this.credential)
        ? new MoguError(LocalCodes.NotPaired, 'this browser is not paired with the daemon', { local: true })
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
    if (s) {
      s.onopen = s.onmessage = s.onclose = s.onerror = null
      try {
        s.close(1000, 'bye')
      } catch {
        /* already closed */
      }
    }
    this.rejectFirst(new MoguError(LocalCodes.ConnectFailed, 'closed', { local: true }))
    this.setState('closed')
  }

  /** retryNow skips the remaining back-off delay. */
  retryNow(): void {
    if (this.state !== 'reconnecting') return
    clearTimeout(this.retryTimer)
    this.retryAt = 0
    this.attempt()
  }

  call<M extends keyof MethodResults>(method: M, params?: unknown, opts?: CallOptions): Promise<MethodResults[M]>
  call<T = unknown>(method: string, params?: unknown, opts?: CallOptions): Promise<T>
  call(method: string, params?: unknown, opts?: CallOptions): Promise<unknown> {
    if (this.state !== 'open' || !this.socket) {
      return Promise.reject(new MoguError(LocalCodes.NotConnected, 'not connected to the daemon', { local: true }))
    }
    return this.send(this.socket, method, params, opts?.timeout ?? this.callTimeout)
  }

  /** on listens to one event name, or "*" for all. Returns the remover. */
  on<E extends keyof EventPayloads>(event: E, fn: (data: EventPayloads[E], event: E) => void): () => void
  on(event: string, fn: Listener): () => void
  on(event: string, fn: Listener): () => void {
    let set = this.listeners.get(event)
    if (!set) this.listeners.set(event, (set = new Set()))
    set.add(fn)
    return () => set!.delete(fn)
  }

  onState(fn: (s: ClientState) => void): () => void {
    this.stateListeners.add(fn)
    return () => this.stateListeners.delete(fn)
  }

  /** onReady runs on every open connection: the first and each reconnect. */
  onReady(fn: (info: DaemonInfo, generation: number) => void): () => void {
    this.readyListeners.add(fn)
    return () => this.readyListeners.delete(fn)
  }

  // ---- internals ----

  private setState(s: ClientState) {
    if (this.state === s) return
    this.state = s
    for (const fn of [...this.stateListeners]) fn(s)
  }

  private attempt() {
    let socket: SocketLike
    try {
      socket = this.makeSocket(this.url, authProtocols(this.credential))
    } catch {
      this.lost(null, new MoguError(LocalCodes.ConnectFailed, 'cannot open a WebSocket to ' + this.url, { local: true }))
      return
    }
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
            // Native handoff is advertised, without an additional negotiation.
            if (info.features?.includes('nativeHandoff')) features.push('nativeHandoff')
            this.opened(socket, { ...info, features })
          } catch {
            if (this.socket === socket) {
              this.lost(socket, new MoguError(LocalCodes.ConnectFailed, 'feature negotiation failed', { local: true }))
              socket.close()
            }
          }
        },
        () => {
          /* the close handler reports it */
        },
      )
    }
    socket.onmessage = (ev) => {
      if (this.socket === socket) this.receive(ev.data)
    }
    socket.onerror = () => {
      /* followed by close */
    }
    socket.onclose = () => {
      if (this.socket !== socket) return
      this.lost(socket, null)
    }
  }

  private opened(socket: SocketLike, info: DaemonInfo) {
    if (this.socket !== socket) return
    if (!info || info.protocol !== PROTOCOL_VERSION) {
      const err = new MoguError(
        LocalCodes.Incompatible,
        `unsupported daemon protocol ${info?.protocol} (expected ${PROTOCOL_VERSION})`,
        { local: true },
      )
      this.error = err
      this.socket = null
      socket.onopen = socket.onmessage = socket.onclose = socket.onerror = null
      try {
        socket.close(1000, 'incompatible')
      } catch {
        /* ignore */
      }
      this.failPending()
      this.rejectFirst(err)
      this.setState('failed')
      return
    }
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
    const gen = this.generation
    for (const fn of [...this.readyListeners]) fn(info, gen)
  }

  private lost(socket: SocketLike | null, err: MoguError | null) {
    if (socket) socket.onopen = socket.onmessage = socket.onclose = socket.onerror = null
    this.socket = null
    this.failPending()
    if (!this.everOpen) {
      const e = err ?? new MoguError(LocalCodes.ConnectFailed, 'cannot connect to ' + this.url, { local: true })
      this.error = e
      this.rejectFirst(e)
      this.setState('failed')
      return
    }
    this.error = err ?? new MoguError(Codes.Unknown, 'connection lost', { local: true })
    const delay = this.delay
    this.delay = Math.min(this.maxDelay, this.delay * 2)
    this.retryAt = Date.now() + delay
    this.setState('reconnecting')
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
      p.reject(new MoguError(Codes.Unknown, `connection lost before the reply to ${p.method}; outcome unknown`, { local: true }))
    }
  }

  private send(socket: SocketLike, method: string, params: unknown, timeout: number, internal = false): Promise<unknown> {
    const id = this.nextId++
    return new Promise((resolve, reject) => {
      const entry: Pending = { method, resolve, reject, timer: undefined }
      if (timeout > 0 && Number.isFinite(timeout)) {
        entry.timer = setTimeout(() => {
          if (this.pending.delete(id)) {
            reject(new MoguError(Codes.Unknown, `no reply to ${method}; outcome unknown`, { local: true }))
          }
        }, timeout)
      }
      this.pending.set(id, entry)
      try {
        socket.send(JSON.stringify({ id, method, params: params ?? {} }))
      } catch {
        this.pending.delete(id)
        clearTimeout(entry.timer)
        reject(new MoguError(internal ? LocalCodes.ConnectFailed : LocalCodes.NotConnected, 'not connected to the daemon', { local: true }))
      }
    })
  }

  private receive(raw: unknown) {
    if (typeof raw !== 'string') return
    let f: Frame
    try {
      f = JSON.parse(raw) as Frame
    } catch {
      return // not a frame; ignore
    }
    if (!f || typeof f !== 'object') return
    if (typeof f.event === 'string' && f.event) {
      this.dispatch(f.event, f.data)
      return
    }
    if (typeof f.id !== 'number') return
    const p = this.pending.get(f.id)
    if (!p) return // late reply after a timeout: ignore
    this.pending.delete(f.id)
    clearTimeout(p.timer)
    if (f.error) p.reject(MoguError.fromWire(f.error))
    else p.resolve(f.result ?? {})
  }

  private dispatch(event: string, data: unknown) {
    for (const key of [event, '*']) {
      const set = this.listeners.get(key)
      if (!set) continue
      for (const fn of [...set]) {
        try {
          fn(data, event)
        } catch (e) {
          // A broken listener must not stop the others or the connection.
          console.error('mogu: event listener failed', event, e)
        }
      }
    }
  }
}
