import { vi } from 'vitest'
import type { SocketFactory, SocketLike } from '@/protocol/client'
import { Methods } from '@/protocol/types'
import type { Frame, Item, SessionMeta, Snapshot } from '@/protocol/types'
import type { Tab } from '@/stores/sessions'

/** A scripted WebSocket: tests answer requests and push events. */
export class FakeSocket implements SocketLike {
  readyState = 0
  sent: Frame[] = []
  onopen: ((ev: unknown) => void) | null = null
  onmessage: ((ev: { data: unknown }) => void) | null = null
  onclose: ((ev: unknown) => void) | null = null
  onerror: ((ev: unknown) => void) | null = null
  closed = false
  constructor(
    readonly url: string,
    readonly secret?: string,
  ) {}
  send(data: string) {
    if (this.readyState !== 1) throw new Error('not open')
    this.sent.push(JSON.parse(data))
  }
  close() {
    this.closed = true
    this.readyState = 3
  }
  // ---- test side ----
  open() {
    this.readyState = 1
    this.onopen?.({})
  }
  drop(code?: number) {
    this.readyState = 3
    this.onclose?.(code === undefined ? {} : { code })
  }
  push(frame: Frame) {
    this.onmessage?.({ data: JSON.stringify(frame) })
  }
  reply(id: number, result: unknown) {
    this.push({ id, result })
  }
  fail(id: number, code: string, message = code) {
    this.push({ id, error: { code, message } })
  }
  event(event: string, data: unknown) {
    this.push({ event, data })
  }
  /** The last request with this method that has not been answered by the test. */
  request(method: string): Frame | undefined {
    for (let i = this.sent.length - 1; i >= 0; i--) if (this.sent[i].method === method) return this.sent[i]
    return undefined
  }
  methods(): string[] {
    return this.sent.map((f) => f.method ?? '')
  }
}

/** Call after vi.resetModules(); the stores are page singletons. */
export async function loadPageStores() {
  const connection = await import('@/stores/connection')
  const daemonStore = await import('@/stores/daemon')
  const workspace = await import('@/stores/workspace')
  const sessions = await import('@/stores/sessions')
  return { connection, daemonStore, workspace, sessions }
}

export function scriptedSockets(setFactory: (factory: SocketFactory) => void) {
  const sockets: FakeSocket[] = []
  setFactory((url, secret) => {
    const socket = new FakeSocket(url, secret)
    sockets.push(socket)
    return socket
  })
  return { sockets, sock: () => sockets[sockets.length - 1] }
}

export function startTestDaemon(connection: typeof import('@/stores/connection'), sock: () => FakeSocket, over?: Record<string, unknown>, url = 'ws://127.0.0.1:8765/ws') {
  const ready = connection.connect({ url, credential: 'mogu_dev_testcredential00000000', remember: false })
  const s = sock()
  s.open()
  s.reply(s.request(Methods.DaemonInfo)!.id!, info(over))
  return ready
}

export async function connectTestDaemon(connection: typeof import('@/stores/connection'), sock: () => FakeSocket, over?: Record<string, unknown>) {
  const ready = startTestDaemon(connection, sock, over)
  await flush()
  const enable = sock().request(Methods.ClientEnableFeatures)
  if (enable) sock().reply(enable.id!, enable.params)
  await ready
  await flush()
}

/** Fresh, installed page stores (daemon, workspace, sessions) on scripted sockets, not yet connected. */
export async function installTestPage(keepStorage = false) {
  vi.resetModules()
  if (!keepStorage) {
    localStorage.clear()
    sessionStorage.clear()
  }
  const stores = await loadPageStores()
  stores.daemonStore.installDaemonStore()
  stores.workspace.installWorkspaceStore()
  stores.sessions.installSessionStore()
  return { ...stores, ...scriptedSockets(stores.connection.setSocketFactory) }
}

/**
 * installTestPage connected to a scripted daemon, with the bootstrap
 * sessions.live and projects.list answered. live: null leaves sessions.live pending.
 */
export async function bootTestPage(
  over: Record<string, unknown> = {},
  { live = [], projects = [], keepStorage = false }: { live?: unknown[] | null; projects?: unknown[]; keepStorage?: boolean } = {},
) {
  const page = await installTestPage(keepStorage)
  const { sock } = page
  await connectTestDaemon(page.connection, sock, over)
  const requests = trackRequests(sock)
  if (live) await requests.reply(Methods.SessionsLive, { sessions: live })
  await requests.reply(Methods.ProjectsList, { projects })
  return { ...page, ...requests }
}

/** Match the oldest unanswered request, independently on each socket. */
export function trackRequests(sock: () => FakeSocket) {
  const answered = new WeakSet<Frame>()
  const pending = (method: string) => sock().sent.find((f) => f.method === method && !answered.has(f))
  function take(method: string) {
    const s = sock()
    const f = pending(method)
    if (!f) throw new Error('no pending ' + method + ' in ' + s.methods().join(','))
    answered.add(f)
    return { s, f }
  }
  return {
    pending,
    async reply(method: string, result: unknown) {
      const { s, f } = take(method)
      s.reply(f.id!, result)
      await flush(10)
      return f
    },
    async fail(method: string, code: string, reason?: string, message = code) {
      const { s, f } = take(method)
      s.push({ id: f.id!, error: { code, reason, message } })
      await flush(10)
      return f
    },
  }
}

/** For daemon switch tests whose ready hooks may or may not issue these calls. */
export function answerDaemonBootstrap(s: FakeSocket, live: unknown[]) {
  for (const [method, result] of [
    [Methods.SessionsLive, { sessions: live }],
    [Methods.ProjectsList, { projects: [] }],
  ] as const) {
    const f = s.sent.find((x) => x.method === method)
    if (f) s.reply(f.id!, result)
  }
}

export function info(over: Record<string, unknown> = {}) {
  return {
    version: '0.1.0',
    protocol: 1,
    pid: 100,
    hostname: 'host',
    home: '/home/u',
    agentDir: '/home/u/.pi/agent',
    defaultCwd: '/home/u/proj',
    startedAt: 1000,
    now: Date.now(),
    ...over,
  }
}

export function items(...ids: string[]): Item[] {
  return ids.map((id) => ({ id, role: 'assistant', text: id }))
}

export function meta(session: string, over: Partial<SessionMeta> = {}): SessionMeta {
  return {
    session,
    nativeId: 'n-' + session,
    file: '',
    name: '',
    title: '',
    cwd: '/home/u/proj',
    phase: 'live',
    status: 'idle',
    modified: 0,
    busy: false,
    compacting: false,
    model: { id: 'm1' },
    thinking: 'medium',
    stats: {
      userMessages: 0,
      assistantMessages: 0,
      toolResults: 0,
      toolCalls: 0,
      totalMessages: 0,
      input: 0,
      output: 0,
      cacheRead: 0,
      cacheWrite: 0,
      total: 0,
      cost: 0,
      hasCost: false,
      contextWindow: 200000,
    },
    working: { active: false, present: false, started: '', ended: '', turn: 0, input: 0, output: 0 },
    messageCount: 0,
    ...over,
  }
}

export function snapshot(session: string, revision: number, list: Item[], over: Partial<SessionMeta> = {}): Snapshot {
  return { revision, meta: meta(session, over), items: list }
}

/** A ready tab on session h1 whose snapshot meta has over. */
export function readyTab(over: Partial<SessionMeta> = {}): Tab {
  return {
    id: 't1',
    session: 'h1',
    file: '',
    cwd: '/p',
    phase: 'ready',
    snapshot: snapshot('h1', 1, [], over),
    draft: '',
    pending: '',
    sending: false,
    unread: false,
    staged: {},
  } as Tab
}

/** flush waits for pending promise callbacks. */
export async function flush(times = 5) {
  for (let i = 0; i < times; i++) await Promise.resolve()
}
