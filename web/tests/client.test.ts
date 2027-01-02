// @vitest-environment node
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MoguClient } from '@/protocol/client'
import { Codes, Methods, PROTOCOL_VERSION } from '@/protocol/types'
import { MoguError } from '@/protocol/errors'
import { FakeSocket, flush, info } from './helpers'

const CRED = 'mogu_dev_' + 'z'.repeat(32)
let sockets: FakeSocket[]
function client(opts: Partial<ConstructorParameters<typeof MoguClient>[0]> = {}) {
  return new MoguClient({
    url: 'ws://127.0.0.1:8765/ws',
    credential: CRED,
    socket: (url, secret) => {
      const s = new FakeSocket(url, secret)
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
  it('preserves plugin and quota footer updates during daemon.info, but not after reconnect', async () => {
    const c = client()
    const ready = c.connect()
    const s = sockets[0]
    s.open()
    s.reply(s.request(Methods.DaemonInfo)!.id!, info({ pluginCommands: ['demo.old'] }))
    expect(s.request(Methods.ClientEnableFeatures)).toBeUndefined()
    s.event('plugins.commandsChanged', { commands: ['demo.new'] })
    const summaries = [{ id: 'demo.first', title: 'First' }]
    const footer = { title: 'QUOTA', meters: [{ label: 'Plan', percent: 50 }] }
    s.event('plugins.changed', { summaries })
    s.event('plugins.changed', {})
    s.event('usage.footerChanged', { footer })
    await expect(ready).resolves.toMatchObject({
      features: [], pluginCommands: ['demo.new'],
      quotaFooter: footer,
      pluginSummaries: summaries,
    })
    s.drop()
    await vi.advanceTimersByTimeAsync(500)
    await opened(c, sockets[1])
    expect(c.info?.pluginCommands).toBeUndefined()
    expect(c.info?.pluginSummaries).toBeUndefined()
    expect(c.info?.quotaFooter).toBeUndefined()
    expect(c.info?.features).toEqual([])
    c.close()
  })

  it('hands the device credential to the secure transport, never in the URL', () => {
    const c = client()
    void c.connect()
    expect(sockets[0].url).toBe('ws://127.0.0.1:8765/ws')
    expect(sockets[0].secret).toBe(CRED)
  })

  it('by default opens only the encrypted transport: no credential in the URL or subprotocols', () => {
    const opened: { url: string; protocols: unknown }[] = []
    vi.stubGlobal('WebSocket', class {
      binaryType = ''
      readyState = 0
      constructor(url: string, protocols: unknown) { opened.push({ url, protocols }) }
      close() {}
    })
    try {
      void new MoguClient({ url: 'ws://127.0.0.1:8765/ws', credential: CRED }).connect()
      expect(opened).toEqual([{ url: 'ws://127.0.0.1:8765/ws', protocols: ['mogu.noise.v1', 'mogu.rpc.v17'] }])
      expect(JSON.stringify(opened)).not.toContain(CRED)
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('refuses a master token, and plain ws:// to another computer from an https:// page, without opening a socket', async () => {
    await expect(client({ credential: 'secret' }).connect()).rejects.toMatchObject({ code: 'not_paired' })
    vi.stubGlobal('location', new URL('https://web.example/'))
    await expect(client({ url: 'ws://12.12.123.32:8765/ws' }).connect()).rejects.toMatchObject({ code: 'insecure' })
    vi.unstubAllGlobals()
    await expect(client({ url: 'ws://127.0.0.1:8765/ws?x=1' }).connect()).rejects.toMatchObject({ code: 'insecure' })
    expect(sockets).toHaveLength(0)
    const c = client({ url: 'wss://mogu.example/ws' })
    void c.connect()
    expect(sockets).toHaveLength(1)
  })

  it('checks daemon.info and correlates replies by id, in any order', async () => {
    const c = client()
    const ready = c.connect()
    const s = sockets[0]
    expect(s.url).not.toContain('mogu_dev_')
    await opened(c, s)
    await expect(ready).resolves.toMatchObject({ protocol: 17 })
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

  it('preserves only full Git object IDs in branch conflicts', async () => {
    const c = client()
    void c.connect()
    await opened(c, sockets[0])
    for (const branchHead of ['a'.repeat(40), 'b'.repeat(64), undefined, '', '\x1b[31m', 'abc123']) {
      const p = c.call(Methods.WorktreesCreate, { cwd: '/repo', name: 'topic' })
      const req = sockets[0].request(Methods.WorktreesCreate)!
      sockets[0].push({ id: req.id, error: { code: Codes.Conflict, message: 'exists', branchHead } })
      await expect(p).rejects.toMatchObject({ code: Codes.Conflict, branchHead: branchHead && branchHead.length >= 40 ? branchHead : undefined })
    }
  })

  it.each([1, PROTOCOL_VERSION - 1, PROTOCOL_VERSION + 1, undefined])('rejects protocol version %s', async protocol => {
    const c = client()
    const ready = c.connect()
    await opened(c, sockets[0], { protocol })
    await expect(ready).rejects.toMatchObject({ code: 'incompatible' })
    expect(c.state).toBe('failed')
  })

  it('ends pending calls as unknown on a drop, never resends, and reconnects with back-off', async () => {
    const c = client({ minDelay: 250, maxDelay: 8000 })
    const ready: number[] = []
    c.onReady((_, gen) => ready.push(gen))
    void c.connect()
    await opened(c, sockets[0])
    const p = c.call(Methods.SessionSubmit, { session: 's', text: 'hi', operationId: 'op', routeId: 'r' })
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

  it('reports close 4401 as an unaccepted credential, and other closes as connect failures', async () => {
    const c = client()
    const ready = c.connect()
    sockets[0].drop(4401)
    await expect(ready).rejects.toMatchObject({ code: 'unauthorized' })
    const other = client()
    const failed = other.connect()
    sockets[1].drop(1006)
    await expect(failed).rejects.toMatchObject({ code: 'connect_failed' })
  })

  it('keeps reconnecting after a 4401 once open: the credential is kept', async () => {
    const c = client({ minDelay: 250 })
    void c.connect()
    await opened(c, sockets[0])
    sockets[0].drop(4401)
    expect(c.state).toBe('reconnecting')
    expect(c.error).toMatchObject({ code: 'unauthorized' })
    vi.advanceTimersByTime(250)
    expect(sockets.length).toBe(2)
    expect(sockets[1].secret).toBe(sockets[0].secret)
  })

  it('allows the daemon a full minute to create a worktree without retrying', async () => {
    const c = client()
    const ready = c.connect()
    const s = sockets[0]
    await opened(c, s)
    await ready
    const tree = { cwd: '/repo/new' }
    const result = c.call(Methods.WorktreesCreate, { cwd: '/repo', name: 'new' }).catch(e => e)
    await vi.advanceTimersByTimeAsync(60_000)
    s.reply(s.request(Methods.WorktreesCreate)!.id!, tree)
    await expect(result).resolves.toEqual(tree)
    expect(s.methods()).toEqual([Methods.DaemonInfo, Methods.WorktreesCreate])
    c.close()
  })

  it('honors client and per-call deadlines even for slow methods', async () => {
    const c = client({ callTimeout: 1000 })
    const ready = c.connect()
    const s = sockets[0]
    await opened(c, s)
    await ready
    const checkout = c.call(Methods.WorktreesCreate, {}).catch(e => e)
    const compact = c.call(Methods.SessionCompact, {}, { timeout: 2000 })
    await vi.advanceTimersByTimeAsync(1000)
    await expect(checkout).resolves.toMatchObject({ code: Codes.Unknown })
    s.reply(s.request(Methods.SessionCompact)!.id!, {})
    await expect(compact).resolves.toEqual({})
    c.close()
  })

  it('fails the first connection once when daemon.info gets no reply on an open socket', async () => {
    const c = client({ callTimeout: 1000 })
    const states: string[] = []
    c.onState((s) => states.push(s))
    const ready = c.connect().catch((e) => e)
    const s = sockets[0]
    s.open()
    const req = s.request(Methods.DaemonInfo)!
    await vi.advanceTimersByTimeAsync(1000)
    await expect(ready).resolves.toMatchObject({ code: 'connect_failed' })
    expect(c.state).toBe('failed')
    expect(s.closed).toBe(true)
    expect(states.filter((x) => x === 'failed')).toHaveLength(1)
    s.reply(req.id!, info()) // a late reply changes nothing
    await flush()
    expect(c.state).toBe('failed')
    await vi.advanceTimersByTimeAsync(60_000)
    expect(sockets.length).toBe(1)
  })

  it('checks a half-open socket on returning to the foreground and reconnects without a close event', async () => {
    const page = Object.assign(new EventTarget(), { hidden: false })
    vi.stubGlobal('document', page)
    const visible = (show: boolean) => {
      page.hidden = !show
      page.dispatchEvent(new Event('visibilitychange'))
    }
    const c = client()
    try {
      void c.connect()
      const s = sockets[0]
      await opened(c, s)
      visible(false)
      await vi.advanceTimersByTimeAsync(60_000)
      expect(s.methods()).toEqual([Methods.DaemonInfo])
      visible(true)
      // A patch buffered while hidden does not prove a round trip still works.
      s.event('session.patch', { session: 'h', revision: 8 })
      await vi.advanceTimersByTimeAsync(10_000)
      expect(c.state).toBe('reconnecting')
      expect(s.closed).toBe(true)
      await vi.advanceTimersByTimeAsync(250)
      await opened(c, sockets[1])
      expect(c.generation).toBe(2)

      visible(false)
      visible(true)
      await vi.advanceTimersByTimeAsync(5000)
      visible(false)
      visible(true)
      const live = sockets[1]
      expect(live.methods()).toEqual(Array(3).fill(Methods.DaemonInfo))
      live.reply(live.request(Methods.DaemonInfo)!.id!, info())
      await vi.advanceTimersByTimeAsync(10_000)
      expect(c.state).toBe('open')
      expect(live.closed).toBe(false)
    } finally {
      c.close()
      vi.unstubAllGlobals()
    }
  })

  it('retries a reconnect whose daemon.info gets no reply, keeping the credential', async () => {
    const c = client({ minDelay: 250, callTimeout: 1000 })
    void c.connect()
    await opened(c, sockets[0])
    sockets[0].drop()
    await vi.advanceTimersByTimeAsync(250)
    const stuck = sockets[1]
    stuck.open()
    const req = stuck.request(Methods.DaemonInfo)!
    await vi.advanceTimersByTimeAsync(1000)
    expect(c.state).toBe('reconnecting')
    expect(stuck.closed).toBe(true)
    stuck.reply(req.id!, info())
    await flush()
    expect(c.state).toBe('reconnecting')
    await vi.advanceTimersByTimeAsync(500)
    expect(sockets.length).toBe(3)
    expect(sockets[2].secret).toBe(CRED)
    await opened(c, sockets[2])
    expect(c.state).toBe('open')
    expect(c.generation).toBe(2)
  })

  it('retryNow skips only the back-off, never an attempt whose daemon.info is in flight', async () => {
    const c = client({ minDelay: 250, callTimeout: 1000 })
    void c.connect()
    await opened(c, sockets[0])
    sockets[0].drop()
    c.retryNow() // skips the back-off
    expect(sockets.length).toBe(2)
    const s = sockets[1]
    s.open()
    const req = s.request(Methods.DaemonInfo)!
    c.retryNow()
    c.retryNow()
    expect(c.state).toBe('reconnecting')
    expect(sockets.length).toBe(2) // the in-flight socket is kept
    expect(s.closed).toBe(false)
    s.reply(req.id!, info())
    await flush()
    expect(c.state).toBe('open')
    expect(c.generation).toBe(2)
    // A stuck handshake still ends by its own timeout, then retryNow works again.
    s.drop()
    await vi.advanceTimersByTimeAsync(250)
    const stuck = sockets[2]
    stuck.open()
    c.retryNow()
    expect(sockets.length).toBe(3)
    await vi.advanceTimersByTimeAsync(1000)
    expect(stuck.closed).toBe(true)
    expect(c.state).toBe('reconnecting')
    c.retryNow()
    expect(sockets.length).toBe(4)
    await opened(c, sockets[3])
    expect(c.state).toBe('open')
    await vi.advanceTimersByTimeAsync(60_000)
    expect(sockets.length).toBe(4) // no stray retry timer
    c.close()
  })

  it('retries a reconnect whose daemon.info is answered with an error', async () => {
    const c = client({ minDelay: 250 })
    void c.connect()
    await opened(c, sockets[0])
    sockets[0].drop()
    await vi.advanceTimersByTimeAsync(250)
    sockets[1].open()
    sockets[1].fail(sockets[1].request(Methods.DaemonInfo)!.id!, 'internal')
    await flush()
    expect(c.state).toBe('reconnecting')
    expect(sockets[1].closed).toBe(true)
    await vi.advanceTimersByTimeAsync(500)
    expect(sockets.length).toBe(3)
  })

  it('keeps the 4401 error when the socket closes while daemon.info is pending', async () => {
    const c = client()
    const states: string[] = []
    c.onState((s) => states.push(s))
    const ready = c.connect()
    sockets[0].open()
    sockets[0].drop(4401)
    await expect(ready).rejects.toMatchObject({ code: 'unauthorized' })
    await flush()
    expect(c.error).toMatchObject({ code: 'unauthorized' })
    expect(states.filter((x) => x === 'failed')).toHaveLength(1)
  })

  it('never puts the token in error messages', async () => {
    const c = client()
    const ready = c.connect()
    sockets[0].drop()
    const e = await ready.catch((x) => x)
    expect(String(e.message)).not.toContain('secret-token')
  })

  it('refreshes the retry time and error the page shows after each failed reconnect', async () => {
    const { attachClient, connection, disconnect } = await import('@/stores/connection')
    const c = client({ minDelay: 250 })
    attachClient('ws://127.0.0.1:8765/ws', c)
    void c.connect()
    await opened(c, sockets[0])
    sockets[0].drop()
    expect(connection.state).toBe('reconnecting')
    const first = connection.retryAt
    expect(first).toBe(Date.now() + 250)
    await vi.advanceTimersByTimeAsync(250)
    sockets[1].drop(4401)
    expect(connection.retryAt).toBe(c.retryAt)
    expect(connection.retryAt).toBe(Date.now() + 500)
    expect(connection.retryAt).toBeGreaterThan(first)
    expect(connection.errorCode).toBe('unauthorized')
    disconnect()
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

  it('reports oversized payload errors as bad_request while connected', async () => {
    const c = client()
    void c.connect()
    await opened(c, sockets[0])
    sockets[0].send = () => { throw new RangeError('Message exceeds maximum size') }
    await expect(c.call('session.submit', { text: 'big' })).rejects.toMatchObject({
      code: 'bad_request',
      local: true,
    })
  })
})
