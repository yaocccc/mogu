import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MoguClient } from '@/protocol/client'
import { Codes, Methods } from '@/protocol/types'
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
  it('preserves advertised plugins and the latest command list during negotiation, but not after reconnect', async () => {
    const c = client()
    const ready = c.connect()
    const s = sockets[0]
    await opened(c, s, { features: ['logicalSessionsV1', 'pluginsV1', 'pluginSettingsV1', 'pluginActionsV1'], pluginCommands: ['demo.old'] })
    const req = s.request(Methods.ClientEnableFeatures)!
    expect(req.params).toEqual({ features: ['logicalSessionsV1'] })
    s.event('plugins.commandsChanged', { commands: ['demo.new'] })
    const widgets = [{ kind: 'card', id: 'demo.first', title: 'First' }]
    s.event('plugins.changed', { widgets })
    s.event('plugins.changed', {})
    s.event('plugins.planChanged', { placement: 'floating' })
    s.event('plugins.sidebarChanged', { items: [{ id: 'demo.side', title: 'T', text: 'new' }] })
    s.reply(req.id!, { features: ['logicalSessionsV1'] })
    await expect(ready).resolves.toMatchObject({
      features: ['logicalSessionsV1', 'pluginsV1', 'pluginSettingsV1', 'pluginActionsV1'], pluginCommands: ['demo.new'],
      pluginSidebar: [{ id: 'demo.side', title: 'T', text: 'new' }],
      pluginWidgets: widgets,
      planPlacement: 'floating',
    })
    s.drop()
    await vi.advanceTimersByTimeAsync(500)
    await opened(c, sockets[1])
    expect(c.info?.pluginCommands).toBeUndefined()
    expect(c.info?.pluginWidgets).toBeUndefined()
    expect(c.info?.pluginSidebar).toBeUndefined()
    expect(c.info?.planPlacement).toBeUndefined()
    expect(c.info?.features).toBeUndefined()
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
      expect(opened).toEqual([{ url: 'ws://127.0.0.1:8765/ws', protocols: ['mogu.noise.v1'] }])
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
