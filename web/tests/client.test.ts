import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MoguClient, withToken } from '@/protocol/client'
import { Codes, Methods } from '@/protocol/types'
import { MoguError } from '@/protocol/errors'
import { FakeSocket, flush, info } from './helpers'

let sockets: FakeSocket[]
function client(opts: Partial<ConstructorParameters<typeof MoguClient>[0]> = {}) {
  return new MoguClient({
    url: 'ws://127.0.0.1:8765/ws',
    token: 'secret-token',
    socket: (url) => {
      const s = new FakeSocket(url)
      sockets.push(s)
      return s
    },
    ...opts,
  })
}
async function opened(_c: MoguClient, s: FakeSocket, over = {}) {
  s.open()
  const req = s.request(Methods.DaemonInfo)!
  s.reply(req.id!, info(over))
  await flush()
}

beforeEach(() => {
  sockets = []
  vi.useFakeTimers()
})
afterEach(() => vi.useRealTimers())

describe('MoguClient', () => {
  it('adds the token as a query parameter', () => {
    expect(withToken('ws://h:1/ws', 'a b')).toBe('ws://h:1/ws?token=a%20b')
  })

  it('checks daemon.info and correlates replies by id, in any order', async () => {
    const c = client()
    const ready = c.connect()
    const s = sockets[0]
    expect(s.url).toContain('token=secret-token')
    await opened(c, s)
    await expect(ready).resolves.toMatchObject({ protocol: 1 })
    expect(c.state).toBe('open')
    expect(c.generation).toBe(1)

    const a = c.call(Methods.SessionsLive)
    const b = c.call(Methods.ProjectsList)
    const [ra, rb] = s.sent.slice(-2)
    expect(ra.id).not.toBe(rb.id)
    s.reply(rb.id!, { projects: [{ name: 'p', cwd: '/p' }] })
    s.reply(ra.id!, { sessions: [] })
    await expect(b).resolves.toEqual({ projects: [{ name: 'p', cwd: '/p' }] })
    await expect(a).resolves.toEqual({ sessions: [] })
  })

  it('turns daemon errors into MoguError with code and reason', async () => {
    const c = client()
    void c.connect()
    await opened(c, sockets[0])
    const p = c.call(Methods.SessionFork, { session: 's', entry: 'e' })
    const req = sockets[0].request(Methods.SessionFork)!
    sockets[0].push({ id: req.id, error: { code: 'unavailable', message: 'busy turn', reason: 'fork_busy_turn' } })
    await expect(p).rejects.toMatchObject({ code: 'unavailable', reason: 'fork_busy_turn' })
  })

  it('rejects another protocol version', async () => {
    const c = client()
    const ready = c.connect()
    await opened(c, sockets[0], { protocol: 2 })
    await expect(ready).rejects.toMatchObject({ code: 'incompatible' })
    expect(c.state).toBe('failed')
  })

  it('ends pending calls as unknown on a drop, never resends, and reconnects with back-off', async () => {
    const c = client({ minDelay: 250, maxDelay: 8000 })
    const ready: number[] = []
    c.onReady((_, gen) => ready.push(gen))
    void c.connect()
    await opened(c, sockets[0])
    const p = c.call(Methods.SessionPrompt, { session: 's', text: 'hi' })
    sockets[0].drop()
    await expect(p).rejects.toMatchObject({ code: Codes.Unknown })
    expect(c.state).toBe('reconnecting')
    vi.advanceTimersByTime(249)
    expect(sockets.length).toBe(1)
    vi.advanceTimersByTime(1)
    expect(sockets.length).toBe(2)
    sockets[1].drop() // a failed attempt doubles the delay
    vi.advanceTimersByTime(499)
    expect(sockets.length).toBe(2)
    vi.advanceTimersByTime(1)
    expect(sockets.length).toBe(3)
    await opened(c, sockets[2])
    expect(c.generation).toBe(2)
    expect(ready).toEqual([1, 2])
    expect(sockets[2].methods()).toEqual([Methods.DaemonInfo]) // nothing resent
  })

  it('caps the delay at 8 s', async () => {
    const c = client()
    void c.connect()
    await opened(c, sockets[0])
    for (let i = 0; i < 8; i++) {
      sockets[sockets.length - 1].drop()
      vi.advanceTimersByTime(8000)
    }
    const before = sockets.length
    sockets[sockets.length - 1].drop()
    vi.advanceTimersByTime(7999)
    expect(sockets.length).toBe(before)
    vi.advanceTimersByTime(1)
    expect(sockets.length).toBe(before + 1)
  })

  it('reports a first failure without retrying', async () => {
    const c = client()
    const ready = c.connect()
    sockets[0].drop()
    await expect(ready).rejects.toBeInstanceOf(MoguError)
    expect(c.state).toBe('failed')
    vi.advanceTimersByTime(10000)
    expect(sockets.length).toBe(1)
  })

  it('never puts the token in error messages', async () => {
    const c = client()
    const ready = c.connect()
    sockets[0].drop()
    const e = await ready.catch((x) => x)
    expect(String(e.message)).not.toContain('secret-token')
  })

  it('dispatches events to listeners', async () => {
    const c = client()
    void c.connect()
    await opened(c, sockets[0])
    const got: unknown[] = []
    c.on('sessions.live', (d) => got.push(d))
    sockets[0].event('sessions.live', { sessions: [] })
    sockets[0].event('unknown.event', { x: 1 })
    expect(got).toEqual([{ sessions: [] }])
  })
})
