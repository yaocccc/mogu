import type { SocketLike } from '@/protocol/client'
import type { Frame, Item, SessionMeta, Snapshot } from '@/protocol/types'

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

/** flush waits for pending promise callbacks. */
export async function flush(times = 5) {
  for (let i = 0; i < times; i++) await Promise.resolve()
}
