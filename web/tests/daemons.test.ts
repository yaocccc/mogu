import { afterEach, describe, expect, it, vi } from 'vitest'
import { Methods } from '@/protocol/types'
import { FakeSocket, flush, info } from './helpers'

const NS = 'mogu.web.v1'
const A = 'ws://127.0.0.1:8765/ws'
const B = 'ws://127.0.0.1:9000/ws'

/** Fresh stores per test (page singletons), with scripted sockets. */
async function setup() {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
  const connection = await import('@/stores/connection')
  const daemonStore = await import('@/stores/daemon')
  const workspace = await import('@/stores/workspace')
  const sessions = await import('@/stores/sessions')
  const ui = await import('@/stores/ui')
  const store = await import('@/stores/daemons')
  daemonStore.installDaemonStore()
  workspace.installWorkspaceStore()
  sessions.installSessionStore()
  const sockets: FakeSocket[] = []
  connection.setSocketFactory((url) => {
    const s = new FakeSocket(url)
    sockets.push(s)
    return s
  })
  const sock = () => sockets[sockets.length - 1]
  /** open answers daemon.info on the newest socket and the bootstrap calls. */
  async function open(over: Record<string, unknown> = {}, live: unknown[] = []) {
    const s = sock()
    s.open()
    s.reply(s.request(Methods.DaemonInfo)!.id!, info(over))
    await flush(10)
    for (const [m, r] of [
      [Methods.SessionsLive, { sessions: live }],
      [Methods.ProjectsList, { projects: [] }],
    ] as const) {
      const f = s.sent.find((x) => x.method === m)
      if (f) s.reply(f.id!, r)
    }
    await flush(10)
    return s
  }
  return { connection, daemonStore, sessions, ui, store, sockets, sock, open }
}

const tokenIn = (area: Storage, token: string) => JSON.stringify({ ...area }).includes(token)

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('saved daemons', () => {
  it('migrates the single target of earlier versions, token where it was', async () => {
    const { store } = await setup()
    localStorage.setItem(`${NS}:target`, JSON.stringify('127.0.0.1:8765'))
    localStorage.setItem(`${NS}:token`, JSON.stringify('local-secret'))
    sessionStorage.setItem(`${NS}:token`, JSON.stringify('tab-secret'))
    store.loadDaemons()
    expect(store.daemons.profiles).toHaveLength(1)
    const p = store.daemons.profiles[0]
    expect(p.url).toBe(A)
    expect(p.remember).toBe(true)
    expect(store.daemons.current).toBe(p.id)
    expect(store.tokenOf(p.id)).toBe('tab-secret')
    // Old token keys are gone; the list itself never holds a token.
    expect(localStorage.getItem(`${NS}:token`)).toBeNull()
    expect(sessionStorage.getItem(`${NS}:token`)).toBeNull()
    expect(localStorage.getItem(`${NS}:daemons`)).not.toMatch(/secret/)
    // Loading again changes nothing.
    store.loadDaemons()
    expect(store.daemons.profiles.map((q) => q.id)).toEqual([p.id])
  })

  it('keeps a token that was not remembered out of localStorage', async () => {
    const { store } = await setup()
    localStorage.setItem(`${NS}:target`, JSON.stringify(A))
    sessionStorage.setItem(`${NS}:token`, JSON.stringify('tab-only'))
    store.loadDaemons()
    const p = store.daemons.profiles[0]
    expect(p.remember).toBe(false)
    expect(store.tokenOf(p.id)).toBe('tab-only')
    expect(tokenIn(localStorage, 'tab-only')).toBe(false)
    expect(tokenIn(sessionStorage, 'tab-only')).toBe(true)
  })

  it('adds, edits and removes; addresses are unique; tabs follow a new address', async () => {
    const { store } = await setup()
    store.loadDaemons()
    const a = store.addProfile({ url: '127.0.0.1:8765', token: 'ta', remember: true })
    expect(() => store.addProfile({ url: A })).toThrow('duplicate')
    const b = store.addProfile({ url: B, token: 'tb' })
    expect(store.tokenOf(a.id)).toBe('ta')
    expect(tokenIn(localStorage, 'ta')).toBe(true)
    expect(tokenIn(localStorage, 'tb')).toBe(false)
    // Same automatic name: the port tells them apart; a name of its own wins.
    expect(store.profileLabel(a)).toBe('localhost:8765')
    expect(store.profileLabel(b)).toBe('localhost:9000')
    store.updateProfile(b.id, { url: B, name: 'build box' })
    expect(store.profileLabel(b)).toBe('build box')
    expect(store.profileLabel(a)).toBe('localhost')
    expect(() => store.updateProfile(b.id, { url: A })).toThrow('duplicate')
    // A new address moves the tabs kept for the old one.
    localStorage.setItem(`${NS}:daemon:${B}:tabs`, JSON.stringify({ tabs: [] }))
    store.updateProfile(b.id, { url: 'ws://127.0.0.1:9001/ws' })
    expect(localStorage.getItem(`${NS}:daemon:${B}:tabs`)).toBeNull()
    expect(localStorage.getItem(`${NS}:daemon:ws://127.0.0.1:9001/ws:tabs`)).not.toBeNull()
    expect(store.tokenOf(b.id)).toBe('tb') // an empty token keeps the saved one
    // Removing forgets the token and the tabs, nothing else.
    store.removeProfile(b.id)
    expect(store.daemons.profiles.map((p) => p.id)).toEqual([a.id])
    expect(store.tokenOf(b.id)).toBe('')
    expect(localStorage.getItem(`${NS}:daemon:ws://127.0.0.1:9001/ws:tabs`)).toBeNull()
  })

  it('imports #url=…&token=… into the list', async () => {
    const { store } = await setup()
    store.loadDaemons()
    const a = store.addProfile({ url: A, token: 'old' })
    expect(store.importTarget({ url: A, token: 'new' })).toBe(a.id)
    expect(store.tokenOf(a.id)).toBe('new')
    const id = store.importTarget({ url: B, token: 'fresh' })
    expect(id).not.toBe(a.id)
    expect(store.daemons.current).toBe(id)
    expect(store.profileById(id)!.url).toBe(B)
    expect(tokenIn(localStorage, 'fresh')).toBe(false)
    // A token without an address goes to the current daemon.
    expect(store.importTarget({ token: 'again' })).toBe(id)
    expect(store.tokenOf(id)).toBe('again')
  })

  it('sorts the current one first, then by last use', async () => {
    const { store } = await setup()
    store.loadDaemons()
    const a = store.addProfile({ url: A })
    const b = store.addProfile({ url: B })
    const c = store.addProfile({ url: 'ws://10.0.0.5:8765/ws' })
    a.lastUsed = 1
    b.lastUsed = 3
    c.lastUsed = 2
    store.daemons.current = a.id
    expect(store.sortedProfiles().map((p) => p.id)).toEqual([a.id, b.id, c.id])
  })
})

describe('switching', () => {
  it('saves and resets one daemon, then brings back the other one’s view and drafts', async () => {
    const env = await setup()
    const { store, sessions, sock, open, daemonStore, ui } = env
    store.loadDaemons()
    const a = store.addProfile({ url: A, token: 'ta' })
    const b = store.addProfile({ url: B, token: 'tb' })
    let done = store.switchTo(a.id)
    await open({ hostname: 'alpha' }, [{ session: 'x', status: 'working', phase: 'live', cwd: '/p', file: '', nativeId: '', name: '', title: '', modified: 0 }])
    await done
    expect(store.profileById(a.id)!.hostname).toBe('alpha')
    expect(store.liveCounts()).toEqual({ working: 1, waiting: 0 })
    const tab = sessions.sessions.tabs[0]
    sessions.setDraft(tab.id, 'draft on A')
    ui.openInspector({ key: 'k', title: 'x', component: {} as never })
    // A call still waiting when we leave ends as "outcome unknown" and is never sent again.
    const sockA = sock()
    const pending = sessions.openSession({ session: 'h1' })
    expect(sockA.request(Methods.SessionSubscribe)).toBeDefined()

    done = store.switchTo(b.id)
    expect(sockA.closed).toBe(true)
    expect(daemonStore.daemon.live).toEqual([])
    expect(ui.ui.inspector).toHaveLength(0)
    expect(store.daemons.previous).toBe(a.id)
    const sockB = await open({ hostname: 'beta', pid: 200, startedAt: 2000 })
    await done
    expect(sockB.url).toContain(':9000/')
    expect(sockB.methods()).not.toContain(Methods.SessionSubscribe)
    expect(sessions.sessions.tabs.map((t) => t.draft)).toEqual([''])
    expect(sessions.activeTabs.value).toEqual([]) // the Active list belongs to A's visit
    sessions.setDraft(sessions.sessions.tabs[0].id, 'draft on B')
    void pending

    done = store.switchTo(a.id)
    await open({ hostname: 'alpha' })
    await done
    // A's New session keeps its text; B's draft waits under B's address.
    expect(sessions.newDraft().draft).toBe('draft on A')
    expect(sessions.sessions.tabs.map((t) => t.draft)).not.toContain('draft on B')
    expect(localStorage.getItem(`${NS}:daemon:${B}:views`)).toContain('draft on B')
  })

  it('records why a switch failed and keeps the previous daemon for "back"', async () => {
    const { store, sock } = await setup()
    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new TypeError('refused'))))
    store.loadDaemons()
    const a = store.addProfile({ url: A, token: 'ta' })
    const b = store.addProfile({ url: B, token: 'tb' })
    store.daemons.current = a.id
    const done = store.switchTo(b.id)
    sock().drop() // never opened
    await expect(done).rejects.toBeTruthy()
    await flush(10)
    expect(store.daemons.current).toBe(b.id)
    expect(store.daemons.previous).toBe(a.id)
    expect(store.daemons.failure).toMatchObject({ id: b.id, status: 'offline' })
  })

  it('asks for a token instead of connecting without one', async () => {
    const { store, sockets } = await setup()
    store.loadDaemons()
    const a = store.addProfile({ url: A })
    await store.switchTo(a.id)
    expect(sockets).toHaveLength(0)
    expect(store.daemons.tokenRequest.id).toBe(a.id)
  })
})

describe('checking a daemon', () => {
  it('counts running sessions over a separate connection and closes it', async () => {
    const { store, sock, connection } = await setup()
    const check = store.checkDaemon(A, 'tok', 3000)
    const s = sock()
    s.open()
    s.reply(s.request(Methods.DaemonInfo)!.id!, info())
    await flush(10)
    const live = [
      { session: '1', status: 'working', phase: 'live' },
      { session: '2', status: 'idle', phase: 'starting' },
      { session: '3', status: 'waiting', phase: 'live' },
      { session: '4', status: 'idle', phase: 'live' },
    ]
    s.reply(s.request(Methods.SessionsLive)!.id!, { sessions: live })
    const res = await check
    expect(res).toMatchObject({ status: 'online', working: 2, waiting: 1 })
    expect(s.closed).toBe(true)
    expect(connection.connection.state).toBe('idle') // the live connection is untouched
  })

  it('tells a refused connection from an unreachable one, and other failures', async () => {
    const { store, sock } = await setup()
    const fetcher = vi.fn(() => Promise.resolve(new Response(null)))
    vi.stubGlobal('fetch', fetcher)
    let check = store.checkDaemon(A, 'bad', 3000)
    sock().drop()
    expect((await check).status).toBe('rejected')
    expect(String((fetcher.mock.calls[0] as unknown[])[0])).toBe('http://127.0.0.1:8765/healthz')
    expect(JSON.stringify(fetcher.mock.calls)).not.toContain('bad')

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new TypeError('down'))))
    check = store.checkDaemon(A, 'tok', 3000)
    sock().drop()
    expect((await check).status).toBe('offline')

    check = store.checkDaemon(A, 'tok', 3000)
    sock().open()
    sock().reply(sock().request(Methods.DaemonInfo)!.id!, info({ protocol: 99 }))
    expect((await check).status).toBe('incompatible')

    expect((await store.checkDaemon(A, '', 3000)).status).toBe('needs-token')
  })

  it('gives up after the timeout', async () => {
    vi.useFakeTimers()
    const { store, sock } = await setup()
    const check = store.checkDaemon(A, 'tok', 3000)
    expect(sock()).toBeDefined()
    await vi.advanceTimersByTimeAsync(3100)
    expect((await check).status).toBe('offline')
    expect(sock().closed).toBe(true)
  })
})

describe('probes of the switcher', () => {
  it('probes the others, not the live one; drops late answers once closed', async () => {
    const env = await setup()
    const { store, open } = env
    const probe = await import('@/features/daemons/probe')
    store.loadDaemons()
    const a = store.addProfile({ url: A, token: 'ta' })
    const b = store.addProfile({ url: B, token: 'tb' })
    const c = store.addProfile({ url: 'ws://10.0.0.5:8765/ws' })
    const done = store.switchTo(a.id)
    await open()
    await done
    const calls: string[] = []
    let release: (v: { status: 'online'; working: number; waiting: number }) => void = () => {}
    probe.setChecker((url, token) => {
      calls.push(url + ' ' + (token ? 'token' : 'none'))
      if (url === B) return new Promise((r) => (release = r))
      return Promise.resolve({ status: token ? 'online' : 'needs-token', working: 0, waiting: 0 })
    })
    probe.startProbing()
    await flush(10)
    expect(calls.sort()).toEqual([B + ' token', 'ws://10.0.0.5:8765/ws none'].sort())
    expect(probe.probes[c.id].status).toBe('needs-token')
    expect(probe.probes[b.id].status).toBe('checking')
    expect(probe.probes[a.id]).toBeUndefined()
    probe.stopProbing()
    release({ status: 'online', working: 4, waiting: 0 })
    await flush(10)
    expect(probe.probes[b.id].status).toBe('checking') // the late answer was dropped
    expect(probe._probing().active).toBe(false)
    probe.setChecker(null)
  })

  it('repeats about every 10 seconds while open and never while the page is hidden', async () => {
    vi.useFakeTimers()
    const env = await setup()
    const probe = await import('@/features/daemons/probe')
    env.store.loadDaemons()
    env.store.addProfile({ url: B, token: 'tb' })
    let n = 0
    probe.setChecker(() => {
      n++
      return Promise.resolve({ status: 'offline', working: 0, waiting: 0 })
    })
    probe.startProbing()
    await vi.advanceTimersByTimeAsync(0)
    expect(n).toBe(1)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(n).toBe(2)
    const vis = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
    await vi.advanceTimersByTimeAsync(10_000)
    expect(n).toBe(2)
    vis.mockRestore()
    probe.stopProbing()
    await vi.advanceTimersByTimeAsync(30_000)
    expect(n).toBe(2)
    probe.setChecker(null)
  })
})

describe('the address helpers', () => {
  it('derive names, host:port, /healthz and the mixed-content rule', async () => {
    const d = await import('@/lib/daemonurl')
    expect(d.autoName(A, 'devbox')).toBe('localhost')
    expect(d.autoName('wss://mogu.example.com/ws', 'devbox')).toBe('devbox')
    expect(d.autoName('wss://mogu.example.com/ws', '')).toBe('mogu.example.com')
    expect(d.hostPort('wss://mogu.example.com/ws?token=secret')).toBe('mogu.example.com:443')
    expect(d.healthURL('wss://h.example/mogu/ws')).toBe('https://h.example/mogu/healthz')
    expect(d.healthURL(A)).toBe('http://127.0.0.1:8765/healthz')
    expect(d.isBlockedByPage('ws://10.0.0.5:8765/ws', 'https:')).toBe(true)
    expect(d.isBlockedByPage(A, 'https:')).toBe(false)
    expect(d.isBlockedByPage('ws://10.0.0.5:8765/ws', 'http:')).toBe(false)
  })
})
