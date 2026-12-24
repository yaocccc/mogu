import { afterEach, describe, expect, it, vi } from 'vitest'
import { Methods } from '@/protocol/types'
import { answerDaemonBootstrap, flush, info, installTestPage } from './helpers'

const NS = 'mogu.web.v1'
const A = 'ws://127.0.0.1:8765/ws'
const B = 'ws://127.0.0.1:9000/ws'

/** Fresh stores per test (page singletons), with scripted sockets. */
async function setup() {
  const { connection, daemonStore, sessions, sockets, sock } = await installTestPage()
  const ui = await import('@/stores/ui')
  const store = await import('@/stores/daemons')
  /** open answers daemon.info on the newest socket and the bootstrap calls. */
  async function open(over: Record<string, unknown> = {}, live: unknown[] = []) {
    const s = sock()
    s.open()
    s.reply(s.request(Methods.DaemonInfo)!.id!, info(over))
    await flush(10)
    answerDaemonBootstrap(s, live)
    await flush(10)
    return s
  }
  return { connection, daemonStore, sessions, ui, store, sockets, sock, open }
}

const secretIn = (area: Storage, v: string) => JSON.stringify({ ...area }).includes(v)
const CA = 'mogu_dev_' + 'a'.repeat(32)
const CB = 'mogu_dev_' + 'b'.repeat(32)

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('saved daemons', () => {
  it('migrates the address of earlier versions but never their token', async () => {
    const { store } = await setup()
    localStorage.setItem(`${NS}:target`, JSON.stringify('127.0.0.1:8765'))
    localStorage.setItem(`${NS}:token`, JSON.stringify('local-secret'))
    sessionStorage.setItem(`${NS}:token`, JSON.stringify('tab-secret'))
    store.loadDaemons()
    expect(store.daemons.profiles).toHaveLength(1)
    const p = store.daemons.profiles[0]
    expect(p.url).toBe(A)
    expect(p.remember).toBe(false)
    expect(p.legacy).toBe(true)
    expect(store.daemons.current).toBe(p.id)
    expect(store.isPaired(p.id)).toBe(false)
    expect(secretIn(localStorage, 'secret')).toBe(false)
    expect(secretIn(sessionStorage, 'secret')).toBe(false)
    expect(store.statusHelp('needs-pairing', p)).toMatch(/mogud --pair/)
    store.loadDaemons()
    expect(store.daemons.profiles.map((q) => q.id)).toEqual([p.id])
  })

  it('deletes per-daemon tokens of earlier versions unread and asks to pair again', async () => {
    const { store } = await setup()
    localStorage.setItem(`${NS}:daemons`, JSON.stringify({ v: 1, current: 'd1', profiles: [{ id: 'd1', url: A, name: '', remember: true }] }))
    localStorage.setItem(`${NS}:daemon-token:d1`, JSON.stringify('master-secret'))
    sessionStorage.setItem(`${NS}:daemon-token:d1`, JSON.stringify('master-secret'))
    store.loadDaemons()
    const p = store.profileById('d1')!
    expect(p.legacy).toBe(true)
    expect(p.remember).toBe(false)
    expect(store.isPaired('d1')).toBe(false)
    expect(secretIn(localStorage, 'master-secret')).toBe(false)
    expect(secretIn(sessionStorage, 'master-secret')).toBe(false)
  })

  it('persists each paired device credential automatically and replaces it on re-pairing', async () => {
    const { store } = await setup()
    store.loadDaemons()
    const a = store.addPairedDaemon({ url: '127.0.0.1:8765', credential: CA, deviceId: 'dev-a' })
    expect(a.url).toBe(A)
    expect(store.credentialOf(a.id)).toBe(CA)
    expect(secretIn(localStorage, CA)).toBe(true)
    const b = store.addPairedDaemon({ url: B, credential: CB, deviceId: 'dev-b' })
    expect(secretIn(localStorage, CB)).toBe(true)
    expect(secretIn(sessionStorage, CB)).toBe(false)
    expect(localStorage.getItem(`${NS}:daemons`)).not.toContain('mogu_dev_')
    // Pairing again replaces the credential of the same address.
    const again = store.addPairedDaemon({ url: B, credential: 'mogu_dev_' + 'c'.repeat(32), deviceId: 'dev-c' })
    expect(again.id).toBe(b.id)
    expect(secretIn(localStorage, CB)).toBe(false)
    sessionStorage.clear()
    store.loadDaemons()
    expect(store.credentialOf(b.id)).toBe('mogu_dev_' + 'c'.repeat(32))
    expect(store.daemons.profiles).toHaveLength(2)
    // Not a device credential, or not a ws(s):// address: refused.
    expect(() => store.addPairedDaemon({ url: B, credential: 'master', deviceId: 'x' })).toThrow()
    expect(() => store.addPairedDaemon({ url: 'ftp://12.12.123.32:8765/ws', credential: CA, deviceId: 'x' })).toThrow()
    // From an https:// page, plain ws:// to another computer is refused too.
    vi.stubGlobal('location', new URL('https://mogu.example/'))
    expect(() => store.addPairedDaemon({ url: 'ws://12.12.123.32:8765/ws', credential: CA, deviceId: 'x' })).toThrow()
    vi.unstubAllGlobals()
  })

  it('adds, edits and removes; addresses are unique; a new address drops the pairing', async () => {
    const { store } = await setup()
    store.loadDaemons()
    const a = store.addPairedDaemon({ url: A, credential: CA, deviceId: 'a' })
    expect(() => store.addProfile({ url: A })).toThrow('duplicate')
    const b = store.addPairedDaemon({ url: B, credential: CB, deviceId: 'b' })
    // Same automatic name: the port tells them apart; a name of its own wins.
    expect(store.profileLabel(a)).toBe('localhost:8765')
    expect(store.profileLabel(b)).toBe('localhost:9000')
    store.updateProfile(b.id, { url: B, name: 'build box' })
    expect(store.profileLabel(b)).toBe('build box')
    expect(store.credentialOf(b.id)).toBe(CB) // a new name keeps the pairing
    expect(store.profileLabel(a)).toBe('localhost')
    expect(() => store.updateProfile(b.id, { url: A })).toThrow('duplicate')
    // A new address moves the tabs kept for the old one, and forgets the credential.
    localStorage.setItem(`${NS}:daemon:${B}:tabs`, JSON.stringify({ tabs: [] }))
    store.updateProfile(b.id, { url: 'ws://127.0.0.1:9001/ws' })
    expect(localStorage.getItem(`${NS}:daemon:${B}:tabs`)).toBeNull()
    expect(localStorage.getItem(`${NS}:daemon:ws://127.0.0.1:9001/ws:tabs`)).not.toBeNull()
    expect(store.credentialOf(b.id)).toBe('')
    // Removing forgets the credential and the tabs, nothing else.
    store.removeProfile(a.id)
    expect(store.daemons.profiles.map((p) => p.id)).toEqual([b.id])
    expect(store.credentialOf(a.id)).toBe('')
    expect(secretIn(localStorage, CA)).toBe(false)
  })

  it('sorts the current one first, then by last use', async () => {
    const { store } = await setup()
    store.loadDaemons()
    const a = store.addProfile({ url: A })
    const b = store.addProfile({ url: B })
    const c = store.addProfile({ url: 'wss://mogu.example/ws' })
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
    const a = store.addPairedDaemon({ url: A, credential: CA, deviceId: 'a' })
    const b = store.addPairedDaemon({ url: B, credential: CB, deviceId: 'b' })
    let done = store.switchTo(a.id)
    await open({ hostname: 'alpha' }, [{ session: 'x', status: 'working', phase: 'live', cwd: '/p', file: '', nativeId: '', name: '', title: '', modified: 0 }])
    await done
    expect(store.profileById(a.id)!.hostname).toBe('alpha')
    expect(store.liveCounts()).toEqual({ working: 1, waiting: 0 })
    const tab = sessions.newDraft()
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
    expect(sockB.url).not.toContain('mogu_dev_')
    expect(sockB.secret).toBe(CB)
    expect(sockB.methods()).not.toContain(Methods.SessionSubscribe)
    expect(sessions.sessions.tabs).toEqual([])
    expect(sessions.newDraft().draft).toBe('')
    expect(sessions.activeTabs.value).toEqual([]) // the Active list belongs to A's visit
    sessions.setDraft(sessions.sessions.tabs[0].id, 'draft on B')
    void pending

    done = store.switchTo(a.id)
    await open({ hostname: 'alpha' })
    await done
    // Leaving A again without opening New session must still preserve A's in-memory draft.
    expect(sessions.hasWorkspaceDraft.value).toBe(true)
    done = store.switchTo(b.id)
    await open({ hostname: 'beta', pid: 200, startedAt: 2000 })
    await done
    expect(sessions.hasWorkspaceDraft.value).toBe(true)
    done = store.switchTo(a.id)
    await open({ hostname: 'alpha' })
    await done
    // A's New session keeps its text in memory; B's draft waits in memory under B's address (never written to localStorage).
    expect(sessions.newDraft().draft).toBe('draft on A')
    expect(sessions.sessions.tabs.map((t) => t.draft)).not.toContain('draft on B')
    expect(localStorage.getItem(`${NS}:daemon:${B}:views:v3`)).not.toContain('draft on B')
    done = store.switchTo(b.id)
    await open({ hostname: 'beta', pid: 200, startedAt: 2000 })
    await done
    expect(sessions.newDraft().draft).toBe('draft on B')
  })

  it('records why a switch failed and keeps the previous daemon for "back"', async () => {
    const { store, sock } = await setup()
    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new TypeError('refused'))))
    store.loadDaemons()
    const a = store.addPairedDaemon({ url: A, credential: CA, deviceId: 'a' })
    const b = store.addPairedDaemon({ url: B, credential: CB, deviceId: 'b' })
    store.daemons.current = a.id
    const done = store.switchTo(b.id)
    sock().drop() // never opened
    await expect(done).rejects.toBeTruthy()
    await flush(10)
    expect(store.daemons.current).toBe(b.id)
    expect(store.daemons.previous).toBe(a.id)
    expect(store.daemons.failure).toMatchObject({ id: b.id, status: 'offline' })
  })

  it('asks to pair instead of connecting without a pairing, or to ws:// on a public address', async () => {
    const { store, sockets } = await setup()
    store.loadDaemons()
    const a = store.addProfile({ url: A })
    await store.switchTo(a.id)
    expect(sockets).toHaveLength(0)
    expect(store.daemons.pairRequest.id).toBe(a.id)
    const r = store.addProfile({ url: 'ws://12.12.123.32:8765/ws' })
    await store.switchTo(r.id)
    expect(sockets).toHaveLength(0)
    expect(store.daemons.pairRequest.id).toBe(r.id)
  })

  it('never opens a socket with a master token, or from an https:// page to plain ws:// on another computer', async () => {
    const { connection, sockets } = await setup()
    await expect(connection.connect({ url: A, credential: 'master-token' })).rejects.toMatchObject({ code: 'not_paired' })
    vi.stubGlobal('location', new URL('https://mogu.example/'))
    await expect(connection.connect({ url: 'ws://12.12.123.32:8765/ws', credential: CA })).rejects.toMatchObject({ code: 'insecure' })
    await expect(connection.connect({ url: 'ws://nas.lan:8765/ws', credential: CA })).rejects.toMatchObject({ code: 'insecure' })
    await expect(connection.connect({ url: 'ws://172.32.0.1:8765/ws', credential: CA })).rejects.toMatchObject({ code: 'insecure' })
    await expect(connection.connect({ url: 'ws://192.168.31.141:8765/ws', credential: CA })).rejects.toMatchObject({ code: 'insecure' })
    vi.unstubAllGlobals()
    expect(sockets).toHaveLength(0)
  })

  it('switches between daemons on the private network over plain ws://, one connection at a time', async () => {
    const { store, sessions, sockets, sock, open } = await setup()
    const P1 = 'ws://192.168.31.141:8765/ws'
    const P2 = 'ws://10.147.83.2:9000/ws'
    store.loadDaemons()
    const a = store.addPairedDaemon({ url: P1, credential: CA, deviceId: 'a' })
    const b = store.addPairedDaemon({ url: P2, credential: CB, deviceId: 'b' })
    let done = store.switchTo(a.id)
    const sockA = await open({ hostname: 'lan-a' })
    await done
    expect(sockA.url).toBe(P1)
    expect(sockA.secret).toBe(CA)
    sessions.setDraft(sessions.newDraft().id, 'draft on lan A')

    done = store.switchTo(b.id)
    expect(sockA.closed).toBe(true)
    const sockB = await open({ hostname: 'lan-b', pid: 300, startedAt: 3000 })
    await done
    expect(sockB.url).toBe(P2)
    expect(sockB.secret).toBe(CB)
    expect(sockets.filter((s) => !s.closed)).toEqual([sockB])
    expect(sessions.sessions.tabs).toEqual([])
    expect(sessions.newDraft().draft).toBe('')
    sessions.setDraft(sessions.sessions.tabs[0].id, 'draft on lan B')

    done = store.switchTo(a.id)
    expect(sockB.closed).toBe(true)
    await open({ hostname: 'lan-a' })
    await done
    expect(sock().url).toBe(P1)
    expect(sessions.newDraft().draft).toBe('draft on lan A')
    expect(sessions.sessions.tabs.map((t) => t.draft)).not.toContain('draft on lan B')
    expect(store.daemons.current).toBe(a.id)
  })

  it('reports that an https page cannot reach a private ws:// daemon', async () => {
    const { store, sockets } = await setup()
    store.loadDaemons()
    const p = store.addPairedDaemon({ url: 'ws://192.168.31.141:8765/ws', credential: CA, deviceId: 'a' })
    vi.stubGlobal('location', new URL('https://mogu.example/'))
    expect(await store.checkDaemon(p.url, CA)).toMatchObject({ status: 'insecure' })
    expect(sockets).toHaveLength(0)
    expect(store.statusHelp('insecure', p)).toContain('https://')
    expect(store.insecureHelp('ws://12.12.123.32:8765/ws')).toContain('wss://')
    expect(store.insecureHelp('ws://12.12.123.32:8765/ws')).toContain('http://')
    // Loopback stays usable from https://; wss:// to any host too.
    // Loopback stays usable from https://.
    expect(store.insecureHelp('ws://127.0.0.1:8765/ws')).not.toContain('https')
    vi.unstubAllGlobals()
  })
})

describe('checking a daemon', () => {
  it('counts running sessions over a separate connection and closes it', async () => {
    const { store, sock, connection } = await setup()
    const check = store.checkDaemon(A, CA, 3000)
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
    let check = store.checkDaemon(A, CB, 3000)
    sock().drop()
    // Reachable HTTP is not evidence of a bad credential.
    expect((await check).status).toBe('handshake-failed')
    expect(String((fetcher.mock.calls[0] as unknown[])[0])).toBe('http://127.0.0.1:8765/healthz')
    expect(JSON.stringify(fetcher.mock.calls)).not.toContain(CB)
    expect(store.statusText('handshake-failed')).not.toMatch(/配对已失效|no longer valid/i)

    check = store.checkDaemon(A, CB, 3000)
    sock().drop(4401)
    expect((await check).status).toBe('rejected')
    expect(store.statusHelp('rejected')).toMatch(/kept|不会被删除/)

    // The handshake succeeded. Losing sessions.live is a sync failure.
    check = store.checkDaemon(A, CA, 3000)
    sock().open()
    sock().reply(sock().request(Methods.DaemonInfo)!.id!, info())
    await flush(10)
    expect(sock().request(Methods.SessionsLive)).toBeDefined()
    sock().drop()
    expect((await check).status).toBe('offline')
    expect(fetcher).toHaveBeenCalledTimes(1)

    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new TypeError('down'))))
    check = store.checkDaemon(A, CA, 3000)
    sock().drop()
    expect((await check).status).toBe('offline')

    check = store.checkDaemon(A, CA, 3000)
    sock().open()
    sock().reply(sock().request(Methods.DaemonInfo)!.id!, info({ protocol: 99 }))
    expect((await check).status).toBe('incompatible')

    expect((await store.checkDaemon(A, '', 3000)).status).toBe('needs-pairing')
    vi.stubGlobal('location', new URL('https://mogu.example/'))
    expect((await store.checkDaemon('ws://12.12.123.32:8765/ws', CA, 3000)).status).toBe('insecure')
    vi.unstubAllGlobals()
  })

  it('gives up after the timeout', async () => {
    vi.useFakeTimers()
    const { store, sock } = await setup()
    const check = store.checkDaemon(A, CA, 3000)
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
    const a = store.addPairedDaemon({ url: A, credential: CA, deviceId: 'a' })
    const b = store.addPairedDaemon({ url: B, credential: CB, deviceId: 'b' })
    const c = store.addProfile({ url: 'wss://mogu.example/ws' })
    const done = store.switchTo(a.id)
    await open()
    await done
    const calls: string[] = []
    let release: (v: { status: 'online'; working: number; waiting: number }) => void = () => {}
    probe.setChecker((url, credential) => {
      calls.push(url + ' ' + (credential ? 'paired' : 'none'))
      if (url === B) return new Promise((r) => (release = r))
      return Promise.resolve({ status: credential ? 'online' : 'needs-pairing', working: 0, waiting: 0 })
    })
    probe.startProbing()
    await flush(10)
    expect(calls.sort()).toEqual([B + ' paired', 'wss://mogu.example/ws none'].sort())
    expect(probe.probes[c.id].status).toBe('needs-pairing')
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
    env.store.addPairedDaemon({ url: B, credential: CB, deviceId: 'b' })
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
  it('derive names, loopback, host:port, /healthz and the mixed-content rule', async () => {
    const d = await import('@/lib/daemonurl')
    expect(d.autoName(A, 'devbox')).toBe('localhost')
    expect(d.autoName('wss://mogu.example.com/ws', 'devbox')).toBe('devbox')
    expect(d.autoName('wss://mogu.example.com/ws', '')).toBe('mogu.example.com')
    for (const u of ['ws://127.0.0.1:8765/ws', 'ws://localhost:1/ws', 'ws://[::1]:8765/ws', 'ws://127.3.0.9/ws?token=s3cret']) expect(d.isLoopbackURL(u)).toBe(true)
    for (const u of ['ws://10.0.0.2:8765/ws', 'wss://mogu.example.com/ws', 'not a url', '']) expect(d.isLoopbackURL(u)).toBe(false)
    expect(d.hostPort('ws://127.0.0.1:8765/ws?token=s3cret#x')).toBe('127.0.0.1:8765')
    expect(d.hostPort('wss://user:pw@mogu.example.com/ws?token=s3cret')).toBe('mogu.example.com:443')
    expect(d.hostPort('ws://[::1]:9/ws')).toBe('[::1]:9')
    expect(d.hostPort('nope')).toBe('')
    expect(d.healthURL('wss://h.example/mogu/ws')).toBe('https://h.example/mogu/healthz')
    expect(d.healthURL(A)).toBe('http://127.0.0.1:8765/healthz')
    expect(d.isBlockedByPage('ws://10.0.0.5:8765/ws', 'https:')).toBe(true)
    expect(d.isBlockedByPage(A, 'https:')).toBe(false)
    expect(d.isBlockedByPage('ws://10.0.0.5:8765/ws', 'http:')).toBe(false)
  })
})
