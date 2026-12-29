import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { Events, Methods } from '@/protocol/types'
import { answerDaemonBootstrap, flush, info, loadPageStores, scriptedSockets, type FakeSocket } from '../../../tests/helpers'

const A = 'ws://127.0.0.1:8765/ws'
const B = 'ws://127.0.0.1:9000/ws'
const CA = 'mogu_dev_' + 'a'.repeat(32)
const CB = 'mogu_dev_' + 'b'.repeat(32)
const PIN = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn-_0'
const BAD_LAST = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmn-_1'
let disconnect: (() => void) | undefined

it.each(['127.0.0.1', '192.168.10.20'])('opens a trusted embedded host %s without persisting credentials and renews on reconnect', async host => {
  vi.resetModules()
  vi.stubGlobal('location', new URL('http://' + host + ':8765/'))
  localStorage.clear()
  sessionStorage.clear()
  const meta = document.createElement('meta')
  meta.name = 'mogu-hosted'
  document.head.append(meta)
  let issued = CA
  const grant = vi.fn(async () => ({ ok: true, status: 200, text: async () => issued }))
  vi.stubGlobal('fetch', grant)
  try {
    const { connection } = await loadPageStores()
    const store = await import('@/stores/daemons')
    const { sockets, sock } = scriptedSockets(connection.setSocketFactory)
    disconnect = store.disconnectDaemon
    store.loadDaemons()
    const id = await store.hostedDaemon()
    const opened = store.switchTo(id)
    await flush(10)
    expect(sockets).toHaveLength(1)
    expect(sock().url).toBe('ws://' + location.host + '/ws')
    expect(sock().secret).toBe(CA)
    expect(grant).toHaveBeenCalledTimes(1)
    expect(grant).toHaveBeenCalledWith('/web/local', expect.objectContaining({
      method: 'POST', mode: 'same-origin', redirect: 'error', referrerPolicy: 'origin',
    }))
    await greet(sock())
    await opened
    expect(JSON.stringify([localStorage, sessionStorage])).not.toContain(CA)
    issued = CB
    grant.mockRejectedValueOnce(new Error('offline'))
    sock().drop()
    connection.retryNow()
    connection.retryNow() // do not start a second request while the first is pending
    await flush(12)
    expect(grant).toHaveBeenCalledTimes(2)
    expect(connection.connection.state).toBe('reconnecting')
    expect(store.isPaired(id)).toBe(true)
    connection.retryNow()
    await flush(12)
    expect(sockets).toHaveLength(2)
    expect(sock().secret).toBe(CB)
    expect(JSON.stringify([localStorage, sessionStorage])).not.toContain(CB)
    await greet(sock())

    // The restarted host now requires pairing. Do not keep retrying the grant.
    grant.mockResolvedValueOnce({ ok: false, status: 403, text: async () => '' })
    sock().drop()
    connection.retryNow()
    await flush(12)
    expect(connection.connection.state).toBe('failed')
    expect(connection.connection.errorCode).toBe('not_paired')
    expect(store.isPaired(id)).toBe(false)
    expect(sockets).toHaveLength(2)
  } finally {
    meta.remove()
    vi.unstubAllGlobals()
  }
})

it('handles pairing links opened in the same tab without reloading or submitting explicit targets', async () => {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
  const meta = document.createElement('meta')
  meta.name = 'mogu-hosted'
  document.head.append(meta)
  vi.stubGlobal('fetch', vi.fn(async () => ({ ok: false, status: 403 })))
  const pairing = await import('@/lib/pairing')
  const { sockets } = scriptedSockets(pairing.setPairSocketFactory)
  const w = mount((await import('@/shell/App.vue')).default, { attachTo: document.body })
  const visit = async (hash: string) => {
    history.pushState(null, '', '/#' + hash)
    window.dispatchEvent(new HashChangeEvent('hashchange'))
    await flush(12)
    expect(location.hash).toBe('')
  }
  try {
    await flush(12)
    for (const invalid of ['pin=0123456', 'pin=' + PIN + 'A', 'daemon=invalid&pin=' + PIN]) {
      await visit('daemon=' + encodeURIComponent(B) + '&pin=' + PIN)
      expect(w.get('[data-testid="pair-confirm-target"]').text()).toContain('127.0.0.1:9000')
      expect(w.get<HTMLInputElement>('[data-testid="pair-pin"]').element.value).toBe(PIN)
      expect(sockets).toHaveLength(0)
      await visit(invalid)
      expect(sockets).toHaveLength(0)
      expect(w.get<HTMLInputElement>('[data-testid="connect-url"]').element.value).toBe('')
      expect(w.get<HTMLInputElement>('[data-testid="pair-pin"]').element.value).toBe('')
      expect(w.find('[data-testid="pair-confirm-target"]').exists()).toBe(false)
      expect(w.find('[data-testid="connect-error"]').exists()).toBe(true)
      await w.get('[data-testid="daemon-pair"]').trigger('submit')
      await flush(3)
      expect(sockets).toHaveLength(0)
    }
    await visit('pin=' + PIN)
    expect(sockets).toHaveLength(1)
    expect(w.find('[data-testid="pair-waiting"]').exists()).toBe(true)
  } finally {
    w.unmount()
    meta.remove()
    history.replaceState(null, '', '/')
  }
})

/** Opens s and answers daemon.info with props. */
async function greet(s: FakeSocket, props: Record<string, unknown> = {}, ticks = 5) {
  s.open()
  s.reply(s.request(Methods.DaemonInfo)!.id!, info(props))
  await flush(ticks)
}

async function handshake(s: FakeSocket, props: Record<string, unknown>) {
  await greet(s, props, 10)
}

async function setup() {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
  document.body.innerHTML = ''
  const { connection, daemonStore, workspace, sessions } = await loadPageStores()
  const store = await import('@/stores/daemons')
  const { activeHosts } = await import('@/stores/active')
  const probe = await import('./probe')
  daemonStore.installDaemonStore()
  store.installDaemonsStore()
  workspace.installWorkspaceStore()
  sessions.installSessionStore()
  const { sockets, sock } = scriptedSockets(connection.setSocketFactory)
  const pairing = await import('@/lib/pairing')
  const { sockets: pairSockets } = scriptedSockets(pairing.setPairSocketFactory)
  async function open(live: unknown[] = [], s = sock(), props = {}) {
    await handshake(s, { hostname: 'alpha', version: '0.9.1', ...props })
    answerDaemonBootstrap(s, live)
    await flush(10)
  }
  disconnect = store.disconnectDaemon
  store.loadDaemons()
  const a = store.addPairedDaemon({ url: A, credential: CA, deviceId: 'a' })
  const b = store.addPairedDaemon({ url: B, credential: CB, deviceId: 'b' })
  store.updateProfile(b.id, { url: B, name: 'build box' })
  const c = store.addProfile({ url: 'wss://mogu.example/ws' })
  const done = store.switchTo(a.id)
  await open([
    { session: '1', status: 'working', phase: 'live' },
    { session: '2', status: 'waiting', phase: 'live' },
  ])
  await done
  probe.setChecker((url) => Promise.resolve(url === B ? { status: 'online', working: 1, waiting: 0 } : { status: 'needs-pairing', working: 0, waiting: 0 }))
  const Panel = (await import('./DaemonPanel.vue')).default
  async function visit(id = b.id) {
    const there = store.switchTo(id)
    await open()
    await there
    const back = store.switchTo(a.id)
    const observer = sockets.at(-2)!
    await open([{ session: '1', status: 'working', phase: 'live' }])
    await back
    return observer
  }
  return { store, probe, sockets, sock, open, a, b, c, Panel, connection, pairing, pairSockets, daemonStore, sessions, visit, activeHosts }
}

afterEach(() => {
  disconnect?.()
  disconnect = undefined
  vi.useRealTimers()
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})

function clipboard(text: string) {
  return { clipboardData: { getData: () => text } }
}

describe('the daemon switcher', () => {
  it.each(['', 'Alpha'])('/daemon prefers an exact label over a case variant (first alias: "%s")', async (name) => {
    const { store, a, b, open } = await setup()
    const { installFeatures } = await import('@/features')
    const { runCommand } = await import('@/ext')
    installFeatures()
    store.updateProfile(a.id, { url: A, name })
    store.updateProfile(b.id, { url: B, name: 'ALPHA' })

    runCommand('/daemon ALPHA', null)
    expect(store.daemons.current).toBe(b.id)
    await open()
    runCommand('/daemon AlPhA', null)
    expect(store.daemons.current).toBe(b.id)
    expect(store.daemons.panel).toBe(true)
  })

  it('restores only verified targets and invalidates a remembered address when edited', async () => {
    const env = await setup()
    const { store, a, b } = env
    const saved = () => JSON.parse(localStorage.getItem('mogu.web.v1:daemons')!).current
    const rejected = store.switchTo(b.id)
    const sock = env.sock()
    sock.open()
    sock.reply(sock.request(Methods.DaemonInfo)!.id!, info({ protocol: 999 }))
    await expect(rejected).rejects.toThrow()
    expect(saved()).toBe(a.id)
    const pending = store.switchTo(b.id)
    expect(store.daemons.current).toBe(b.id)
    store.updateProfile(b.id, { url: B, name: 'pending' })
    expect(saved()).toBe(a.id)
    await env.open()
    await pending
    expect(saved()).toBe(b.id)
    env.connection.disconnect()
    sessionStorage.clear()
    store.loadDaemons()
    expect(store.daemons.current).toBe(b.id)
    expect(store.isPaired(b.id)).toBe(true)
    store.updateProfile(b.id, { url: 'ws://localhost:9002/ws' })
    expect(saved()).toBe('')
  })

  it('opts a remembered daemon into startup work tracking without switching or sending, and stops on removal', async () => {
    const { store, Panel, a, b, sockets, sock, open, activeHosts, connection } = await setup()
    // A tab-only pairing created by an earlier release must not be promoted.
    const key = 'mogu.web.v1:daemon-credential:' + b.id
    sessionStorage.setItem(key, localStorage.getItem(key)!)
    localStorage.removeItem(key)
    const w = mount(Panel, { attachTo: document.body })
    const edit = () => w.get(`[data-id="${b.id}"] [data-testid="daemon-edit"]`).trigger('click')
    const follow = () => w.get<HTMLInputElement>('[data-testid="daemon-follow"]')
    await edit()
    expect(follow().element.disabled).toBe(true) // only remembered in this tab
    await w.get('[data-testid="daemon-form-back"]').trigger('click')
    store.addPairedDaemon({ url: B, credential: CB, deviceId: 'b' })
    await edit()
    expect(follow().element.checked).toBe(false)
    await follow().setValue(true)
    await w.get('form').trigger('submit')
    expect(w.find('[data-testid="daemon-follow-label"]').exists()).toBe(true)
    expect(JSON.stringify(store.daemons.profiles)).not.toContain(CB)
    w.unmount()
    store.disconnectDaemon()
    const before = sockets.length
    store.loadDaemons()
    expect(sockets).toHaveLength(before)
    const done = store.switchTo(a.id)
    const front = sock()
    expect(sockets).toHaveLength(before + 1)
    await open([], front)
    await done
    expect(sockets).toHaveLength(before + 2)
    const observer = sock()
    await open([{ session: 'remote', status: 'waiting' }], observer)
    expect(observer.sent.map(f => f.method)).toEqual([Methods.DaemonInfo, Methods.SessionsLive])
    expect(activeHosts.get(b.id)?.list?.rows[0].session).toBe('remote')
    expect(store.daemons.current).toBe(a.id)
    expect(connection.connection.url).toBe(A)
    expect(front.closed).toBe(false)
    store.removeProfile(b.id)
    expect(observer.closed).toBe(true)
    expect(activeHosts.has(b.id)).toBe(false)
  })

  it('observes each daemon’s live work independently without restoring old memberships', async () => {
    const { store, a, b, open, sock, activeHosts, sessions } = await setup()
    store.updateProfile(b.id, { url: B, followAtStartup: true })
    store.disconnectDaemon()
    store.loadDaemons()
    const key = (url: string) => 'mogu.web.v1:daemon:' + url + ':active'
    const stale = JSON.stringify([{ logicalId: 'stale', at: 10 }])
    for (const url of [A, B]) localStorage.setItem(key(url), stale)
    const ready = store.switchTo(a.id)
    const front = sock()
    const task = { session: 'h', logicalId: 'run', status: 'working', modified: 20 }
    await open([{ ...task, indexName: 'Local', nativeName: '', title: 'Local' }], front)
    await ready
    const other = sock()
    await open([{ ...task, indexName: 'Remote', nativeName: '', title: 'Remote' }], other)
    expect([...activeHosts.keys()]).toEqual([a.id, b.id])
    expect(sessions.sharedDraft.value).toMatchObject({ draft: '' })
    expect(sessions.sessions.tabs.filter(t => !sessions.isDraft(t)).map(t => t.logicalId)).toEqual(['run'])
    const list = activeHosts.get(b.id)!.list!
    expect(list.rows.map(r => r.title)).toEqual(['Remote'])
    front.event(Events.SessionsChanged, {})
    other.event(Events.SessionsChanged, {})
    other.event(Events.SessionsLive, { sessions: [
      { ...task, status: 'waiting', indexName: 'Question', nativeName: '', title: 'Question', modified: 40 },
      { session: 'new', logicalId: 'new', status: 'working' },
    ] })
    await flush()
    expect(list.rows.find(row => row.logicalId === 'run')).toMatchObject({ status: 'waiting', title: 'Question', at: 40 })
    expect(list.rows.map(row => row.logicalId).sort()).toEqual(['new', 'run'])
    expect(sessions.tabLive(sessions.tabByLogicalId('run')!)).toMatchObject({ indexName: 'Local', title: 'Local', status: 'working' })
    expect(front.methods()).not.toContain(Methods.SessionsList)
    expect(other.methods()).not.toContain(Methods.SessionsList)
    expect(other.methods()).not.toContain(Methods.SessionOpen)
    expect(other.methods()).not.toContain(Methods.SessionSubscribe)
    for (const url of [A, B]) expect(localStorage.getItem(key(url))).toBe(stale)
  })

  it('groups followed work by that host’s saved projects without opening the conversation', async () => {
    const { store, a, b, open, sock } = await setup()
    store.updateProfile(b.id, { url: B, followAtStartup: true })
    store.disconnectDaemon()
    store.loadDaemons()
    const ready = store.switchTo(a.id)
    await open()
    await ready
    const other = sock()
    await open([{ session: 'run', status: 'working', cwd: '/trees/topic', projectCwd: '/p', indexName: 'Remote task', nativeName: '', title: 'Remote task' }], other)
    expect(other.methods()).not.toContain(Methods.ProjectsList)
    const { savePref } = await import('@/stores/prefs')
    savePref('sidebar.groupBy', 'project')
    const sidebar = mount((await import('@/features/sidebar/Sidebar.vue')).default)
    await flush()
    const heading = () => sidebar.get('[data-testid="project-toggle"]').text()
    const query = other.request(Methods.ProjectsList)
    expect(query).toBeDefined()
    other.reply(query!.id!, { projects: [{ cwd: '/p', name: 'Remote root' }] })
    await flush()
    expect(heading()).toContain('Remote root')
    expect(sidebar.find('[data-testid="project-actions"]').exists()).toBe(false)
    other.event(Events.ProjectsChanged, { projects: [] })
    await flush()
    expect(heading()).toContain('No project')
    expect(other.methods().filter(m => m === Methods.ProjectsList)).toHaveLength(1)
    expect(other.methods()).not.toContain(Methods.SessionSubscribe)
    expect(other.methods()).not.toContain(Methods.SessionOpen)
    sidebar.unmount()
  })

  it('refreshes only unresolved unread titles and ignores live and hidden rows during lookup', async () => {
    const { visit, b, open, activeHosts } = await setup()
    const observer = await visit()
    const live = ['named', 'hidden', 'live', 'idle'].map(logicalId => ({
      session: 'h-' + logicalId, logicalId, status: 'working', indexName: logicalId === 'named' ? 'Known' : '', nativeName: '', title: logicalId === 'named' ? 'Known' : '',
    }))
    await open(live, observer)
    observer.event(Events.SessionsLive, { sessions: [] })
    const queries = () => observer.sent.filter(f => f.method === Methods.SessionsList)
    const list = activeHosts.get(b.id)!.list!
    expect(list.rows.every(row => row.unread)).toBe(true)
    observer.event(Events.SessionsChanged, {})
    await flush()
    expect(queries()[0].params).toEqual({ indexed: true, logicalIds: ['hidden', 'live', 'idle'] })
    observer.event(Events.SessionsLive, { sessions: [
      { ...live[1], hidden: true }, { ...live[2], indexName: 'Working', title: 'Working' },
    ] })
    observer.reply(queries()[0].id!, { titlesPending: true, sessions: [
      { logicalId: 'hidden', indexName: 'Stale', nativeName: '', title: 'Stale' },
      { logicalId: 'live', indexName: 'Stale', nativeName: '', title: 'Stale' },
      { logicalId: 'idle', indexName: '', nativeName: '', title: '' },
    ] })
    await flush()
    expect(list.rows.map(r => [r.logicalId, r.title])).toEqual([
      ['live', 'Working'], ['named', 'Known'], ['idle', ''],
    ])
    observer.event(Events.SessionsChanged, {})
    await flush()
    expect(queries()[1].params).toEqual({ indexed: true, logicalIds: ['idle'] })
    observer.reply(queries()[1].id!, { total: 2, sessions: [{ logicalId: 'idle', indexName: '', nativeName: '', title: '' }] })
    await flush()
    observer.event(Events.SessionsChanged, {})
    await flush()
    expect(queries()[2].params).toEqual({ indexed: true, logicalIds: ['idle'] })
    observer.reply(queries()[2].id!, { sessions: [{ logicalId: 'idle', indexName: 'Resolved', nativeName: '', title: 'Resolved' }] })
    await flush()
    expect(list.rows.find(row => row.logicalId === 'idle')?.title).toBe('Resolved')
    observer.event(Events.SessionsChanged, {})
    await flush()
    expect(queries()).toHaveLength(3)
    expect(observer.methods()).not.toContain(Methods.SessionOpen)
    expect(observer.methods()).not.toContain(Methods.SessionSubscribe)
  })

  it('refreshes titles and ownership for live observer rows and drops hidden work', async () => {
    const { visit, b, open, activeHosts } = await setup()
    const observer = await visit()
    const task = { session: 'h', logicalId: 'remote', status: 'working', cwd: '/tree', projectCwd: '/repo' }
    await open([task, { ...task, session: 'second', logicalId: 'hidden' }], observer)
    const list = activeHosts.get(b.id)!.list!
    expect(list.rows).toHaveLength(2)
    observer.event(Events.SessionsChanged, {})
    observer.event(Events.SessionsLive, { sessions: [
      { ...task, indexName: 'Ready', nativeName: '', title: 'Ready', projectCwd: '/updated' },
      { ...task, session: 'second', logicalId: 'hidden', hidden: true },
    ] })
    await flush()
    expect(list.rows).toMatchObject([{ logicalId: 'remote', title: 'Ready', projectCwd: '/updated' }])
    observer.event(Events.SessionsLive, { sessions: [] })
    await flush()
    expect(list.rows).toMatchObject([{ title: 'Ready', projectCwd: '/updated', unread: true }])
    expect(observer.methods()).not.toContain(Methods.SessionsList)
    expect(observer.methods()).not.toContain(Methods.SessionOpen)
    expect(observer.methods()).not.toContain(Methods.SessionSubscribe)
  })

  it('restores only opted-in pairings, isolates background failures and respects disconnect and opt-out', async () => {
    const { store, a, b, activeHosts, sockets, sock, open, connection } = await setup()
    const pair = { url: B, credential: CB, deviceId: 'b' }
    const reload = async () => {
      store.disconnectDaemon()
      store.loadDaemons()
      const done = store.switchTo(a.id)
      await open()
      await done
    }
    const follow = (value: boolean) => store.updateProfile(b.id, { url: B, followAtStartup: value })
    store.addPairedDaemon(pair)
    const key = 'mogu.web.v1:daemons'
    const legacy = JSON.parse(localStorage.getItem(key)!)
    for (const p of legacy.profiles) delete p.followAtStartup
    localStorage.setItem(key, JSON.stringify(legacy))
    await reload()
    expect(activeHosts.has(b.id)).toBe(false)
    follow(true)
    await reload()
    const observer = sock()
    await greet(observer, { protocol: 999 }, 10)
    expect(activeHosts.get(b.id)?.status).toBe('incompatible')
    expect(connection.connection.state).toBe('open')
    expect(store.daemons.current).toBe(a.id)
    expect(store.daemons.failure).toBeNull()
    await reload()
    store.disconnectDaemon()
    expect(activeHosts.size).toBe(0)
    expect(sockets.every(s => s.closed)).toBe(true)
    follow(false)
    await reload()
    expect(activeHosts.has(b.id)).toBe(false)
    follow(true)
    const credentialKey = 'mogu.web.v1:daemon-credential:' + b.id
    sessionStorage.setItem(credentialKey, localStorage.getItem(credentialKey)!)
    localStorage.removeItem(credentialKey)
    await reload()
    expect(activeHosts.has(b.id)).toBe(false) // stale session credential is not enough
    expect(store.credentialOf(b.id)).toBe(CB)
    expect(localStorage.getItem(credentialKey)).toBeNull()
  })

  it('lists every daemon with its address, state and running sessions, never a secret', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await nextTick()
    const rows = w.findAll('[data-testid="daemon-row"]')
    expect(rows.map((r) => r.attributes('data-id'))[0]).toBe(env.a.id) // the current one first
    const byId = (id: string) => rows.find((r) => r.attributes('data-id') === id)!
    const cur = byId(env.a.id)
    expect(cur.attributes('data-current')).toBe('true')
    expect(cur.find('[data-testid="daemon-row-name"]').text()).toBe('alpha')
    expect(cur.find('[data-testid="daemon-row-address"]').text()).toBe('127.0.0.1:8765')
    expect(cur.attributes('data-status')).toBe('online')
    expect(cur.find('[data-testid="daemon-row-working"]').text()).toMatch(/1/)
    expect(cur.find('[data-testid="daemon-row-waiting"]').text()).toMatch(/\? 1/)
    expect(cur.find('[data-testid="daemon-detail"]').text()).toContain('0.9.1')
    expect(byId(env.b.id).find('[data-testid="daemon-row-name"]').text()).toBe('build box')
    expect(byId(env.b.id).attributes('data-status')).toBe('online')
    expect(byId(env.c.id).find('[data-testid="daemon-row-name"]').text()).toBe('mogu.example:443')
    expect(byId(env.c.id).find('[data-testid="daemon-row-address"]').exists()).toBe(false)
    expect(byId(env.c.id).attributes('data-status')).toBe('needs-pairing')
    expect(document.body.innerHTML).not.toContain('mogu_dev_')
    w.unmount()
    expect(env.probe._probing().active).toBe(false) // closing stops the probes
  })

  it('switches on a click, and opens the pairing form of a daemon this browser is not paired with', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await w.find(`[data-daemon-row="${env.c.id}"]`).trigger('click')
    await nextTick()
    expect(w.find('[data-testid="daemon-pair"]').exists()).toBe(true)
    expect((w.find('[data-testid="connect-url"]').element as HTMLInputElement).value).toBe('wss://mogu.example/ws')
    await w.find('[data-testid="daemon-form-back"]').trigger('click')
    await nextTick()
    const before = env.sockets.length
    await w.find(`[data-daemon-row="${env.b.id}"]`).trigger('click')
    await flush(5)
    expect(env.sockets.length).toBe(before + 2) // foreground B plus A's live feed
    expect(env.sockets.at(-2)?.url).toBe(A)
    expect(env.sock().url).toContain(':9000/')
    expect(env.sock().secret).toBe(CB)
    expect(env.store.daemons.current).toBe(env.b.id)
    w.unmount()
  })

  it('keeps only visited hosts, follows new work, and jumps without leaking identical session IDs', async () => {
    const { store, a, b, sock, open, daemonStore, sessions, visit, activeHosts } = await setup()
    expect([...activeHosts.keys()]).toEqual([a.id])
    const observer = await visit()
    const front = sock()
    expect(observer.secret).toBe(CB)
    await open([], observer)
    expect(observer.methods()).toEqual([Methods.DaemonInfo, Methods.SessionsLive])
    expect(front.closed).toBe(false)
    expect(store.daemons.current).toBe(a.id)
    expect([...activeHosts.keys()]).toEqual([a.id, b.id])

    const work = { session: '1', status: 'waiting', phase: 'live', title: 'Review B', cwd: '/b' }
    observer.event(Events.SessionsLive, { sessions: [work, { ...work, session: 'secret', hidden: true }] })
    observer.event(Events.SessionEditor, { session: '1', text: 'not for A' })
    await flush()
    const rows = activeHosts.get(b.id)!.list!.rows
    expect(rows).toHaveLength(1)
    expect(rows[0]).toMatchObject({ title: 'Review B', status: 'waiting' })
    expect(daemonStore.daemon.live[0].status).toBe('working')
    expect(sessions.sessions.tabs.some(tab => tab.draft === 'not for A')).toBe(false)
    expect(observer.methods()).not.toContain(Methods.SessionSubscribe)
    const jump = store.switchTo(b.id, rows[0])
    const chat = sock()
    expect(observer.closed || front.closed).toBe(false)
    await open([work])
    await jump
    expect(observer.closed && front.closed).toBe(true)
    expect(store.daemons.current).toBe(a.id)
    expect(store.chatId()).toBe(b.id)
    expect(JSON.parse(localStorage.getItem('mogu.web.v1:daemons')!).current).toBe(a.id)
    expect(sessions.activeTab.value).toMatchObject({ session: '1', cwd: '/b' })
    expect(chat.request(Methods.SessionSubscribe)?.params).toMatchObject({ session: '1' })
    expect(sock().url).toBe(A)
    expect(sock().request(Methods.SessionSubscribe)).toBeUndefined()
  })

  it('selects the workspace draft, not the previously viewed chat, when a guest disappears', async () => {
    const { store, a, b, visit, activeHosts, open, sock, sessions } = await setup()
    const observer = await visit()
    sessions.newDraft().draft = 'workspace text'
    const viewed = { session: '10', logicalId: 'alpha', cwd: '/alpha', file: '/alpha.jsonl' }
    sessions.openSession(viewed)
    const work = [{ session: 'guest', cwd: '/beta', status: 'working' }]
    await open(work, observer)
    const jump = store.switchTo(b.id, activeHosts.get(b.id)!.list!.rows[0])
    const chat = sock()
    await open(work, chat)
    await jump
    await open([viewed])
    expect(sessions.activeTab.value?.session).toBe('guest')
    chat.event(Events.SessionClosed, { session: 'guest' })
    await flush()
    await open([viewed])
    expect(store.chatId()).toBe(a.id)
    expect(sessions.sharedDraft.value?.draft).toBe('workspace text')
  })

  it.each(['close', 'lost'])('returns to the workspace, not another guest view, when the selected guest disappears (%s) and A is offline', async (reason) => {
    const { store, a, b, visit, activeHosts, open, sock, sessions, sockets } = await setup()
    const observer = await visit()
    sessions.newDraft().draft = 'workspace text'
    const work = ['one', 'two'].map(session => ({ session, cwd: '/beta', status: 'working' }))
    await open(work, observer)
    const jump = store.switchTo(b.id, activeHosts.get(b.id)!.list!.rows[0])
    const chat = sock()
    await open(work, chat, { defaultCwd: '/beta' })
    await jump
    await open([], sock())
    const tab = sessions.activeTab.value!
    expect(tab.session).toBe('one')
    expect(sessions.sessions.tabs.some(row => row.session === 'two')).toBe(true)
    tab.draft = 'B only'
    if (reason === 'close') sessions.closeSession(tab.id)
    else chat.event(Events.SessionClosed, { session: tab.session })
    await flush()
    const attempt = sock()
    expect(attempt.url).toBe(A)
    expect(attempt.request(Methods.DaemonInfo)).toBeUndefined()
    attempt.drop()
    await flush()
    expect(store.daemons.current).toBe(a.id)
    expect(store.chatId()).toBe(b.id)
    expect(sessions.activeTab.value).toBeNull()
    expect(await sessions.send(tab.id, 'stale action')).toBe(false)
    expect(sessions.sessions.tabs.some(sessions.isDraft)).toBe(false)
    expect(chat.methods()).not.toContain(Methods.ModelsPreview)
    expect(chat.methods()).not.toContain(Methods.SessionNew)

    // New retries the workspace handshake, without submitting any input.
    store.inWorkspace(() => sessions.newDraft())
    await open()
    expect(store.chatId()).toBe(a.id)
    expect(sessions.activeTab.value?.draft).toBe('workspace text')
    const promote = store.switchTo(b.id)
    await open(work, sock(), { defaultCwd: '/beta' })
    await promote
    expect(sessions.recoveredDrafts.value).toHaveLength(1)
    expect(sessions.recoveredDrafts.value[0]).toMatchObject({ cwd: '/beta', draft: 'B only', isolated: true })
    expect(sessions.sharedDraft.value).toMatchObject({ draft: '' })
    expect(sockets.flatMap(s => s.methods())).not.toContain(Methods.SessionNew)
  })

  it('keeps Workspace requests on A, blocks a failed jump, and fences a removed chat', async () => {
    const { store, a, b, visit, activeHosts, open, connection, sock, sessions } = await setup()
    const { browsing, pinned, workspace } = await import('@/stores/workspace')
    const observer = await visit()
    const front = sock()
    const project = { name: 'Selected A', cwd: '/alpha' }
    front.event(Events.ProjectsChanged, { projects: [project] })
    await open([{ session: '1', cwd: '/beta', status: 'working' }], observer)
    expect(workspace.project).toMatchObject(project)
    const remote = activeHosts.get(b.id)!.list!.rows[0]
    const offline = store.switchTo(b.id, remote)
    sock().drop()
    await expect(offline).rejects.toThrow()
    expect(store.chatId()).toBe(a.id)
    expect(front.closed || observer.closed).toBe(false)

    const jump = store.switchTo(b.id, remote)
    const chat = sock()
    await open([], chat)
    await jump
    const sidebar = sock()
    await open([], sidebar)
    chat.event(Events.ProjectsChanged, { projects: [{ name: 'B', cwd: '/beta' }] })
    await flush()
    expect(connection.connection.url).toBe(B)
    expect(sessions.activeTab.value?.cwd).toBe('/beta')
    expect(workspace.project).toMatchObject(project)
    expect(browsing.value.projects).toMatchObject([project])
    const history = pinned.value!.call!(Methods.SessionsList, { cwd: workspace.cwd })
    expect(sidebar.url).toBe(A)
    expect(chat.request(Methods.SessionsList)).toBeUndefined()
    const request = sidebar.request(Methods.SessionsList)!
    expect(request.params).toMatchObject({ cwd: project.cwd })
    sidebar.reply(request.id!, { sessions: [] })
    await expect(history).resolves.toMatchObject({ sessions: [] })

    // New/Recent cannot fall back to B if the user's selected host fails.
    const action = vi.fn()
    store.inWorkspace(action)
    sock().drop()
    await flush()
    expect(action).not.toHaveBeenCalled()
    expect(store.chatId()).toBe(b.id)
    expect(store.daemons.current).toBe(a.id)
    store.removeProfile(b.id)
    expect(chat.closed).toBe(true)
    expect(store.daemons.current).toBe(a.id)
    expect(activeHosts.has(b.id)).toBe(false)
    expect(sock().url).toBe(A)
    await open([])
    expect(connection.connection.state).toBe('open')
    expect(connection.connection.url).toBe(A)
    store.disconnectDaemon()
    expect(pinned.value).toBeNull()
    expect(sidebar.closed).toBe(true)
  })

  it('follows the browsed host\'s plugin sidebar, not the chat host\'s, without losing early updates', async () => {
    const { store, b, visit, activeHosts, open, sock } = await setup()
    const { browsing } = await import('@/stores/workspace')
    const observer = await visit()
    await open([{ session: '1', cwd: '/beta', status: 'working' }], observer)
    const remote = activeHosts.get(b.id)!.list!.rows[0]
    const jump = store.switchTo(b.id, remote)
    const chat = sock()
    await open([], chat, { pluginSidebar: [{ id: 'b.x', title: 'B', text: 'chat host' }] })
    await jump

    // The browsed host A: an update during the initial live list wins over
    // the handshake snapshot.
    const sidebar = sock()
    expect(sidebar.url).toBe(A)
    await handshake(sidebar, { pluginSidebar: [{ id: 'a.x', title: 'A', text: 'old' }] })
    sidebar.event(Events.PluginSidebarChanged, { items: [{ id: 'a.x', title: 'A', text: 'early' }], footer: { title: 'F', meters: [{ label: 'early', percent: 1 }] } })
    await flush()
    sidebar.reply(sidebar.request(Methods.SessionsLive)!.id!, { sessions: [] })
    await flush(10)
    const shown = () => browsing.value.info?.pluginSidebar?.map((c) => c.text)
    expect(shown()).toEqual(['early'])
    const meters = () => browsing.value.info?.pluginFooter?.meters.map((m) => m.label)
    expect(meters()).toEqual(['early'])

    sidebar.event(Events.PluginSidebarChanged, { items: [{ id: 'a.x', title: 'A', text: 'later' }], footer: { title: 'F', meters: [{ label: 'later', percent: 2 }] } })
    await flush()
    expect(shown()).toEqual(['later'])
    expect(meters()).toEqual(['later'])
    chat.event(Events.PluginSidebarChanged, { items: [{ id: 'b.x', title: 'B', text: 'not here' }], footer: { title: 'F', meters: [{ label: 'not here', percent: 3 }] } })
    await flush()
    expect(shown()).toEqual(['later'])
    expect(meters()).toEqual(['later'])
    sidebar.event(Events.PluginSidebarChanged, { items: [] })
    await flush()
    expect(shown()).toEqual([])
    expect(meters()).toBeUndefined()
  })

  it('bounds background subscriptions when an observed daemon with handle-only work becomes foreground', async () => {
    const { store, b, visit, open, sock, activeHosts, sessions } = await setup()
    const observer = await visit()
    const work = Array.from({ length: 20 }, (_, i) => ({ session: 'h' + i, status: 'working', modified: i + 1 }))
    await open(work, observer)
    const list = activeHosts.get(b.id)!.list!
    expect(list.rows).toHaveLength(20)
    const jump = store.switchTo(b.id, list.rows[0])
    const chat = sock()
    await open(work, chat)
    await jump
    expect(sessions.activeTab.value?.session).toBe(list.rows[0].session)
    expect(sessions.sessions.tabs.filter(t => !sessions.isDraft(t))).toHaveLength(20)
    expect(chat.methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(9) // selected + eight
  })

  it('retains the last viewed chat, unread completions and questions, not every idle visit', async () => {
    const { store, a, b, sessions, sock, sockets, open, activeHosts } = await setup()
    sessions.openSession({ session: '10', logicalId: 'one', file: '/one.jsonl' })!.draft = 'from A'
    sessions.openSession({ session: '11', logicalId: 'two', file: '/two.jsonl' })
    sessions.openSession({ session: '12', logicalId: 'three', file: '/three.jsonl' })
    const there = store.switchTo(b.id)
    const observer = sockets.at(-2)!
    await open()
    await there
    await open([{ session: '13', status: 'working' }], observer)
    const lookup = observer.request(Methods.SessionsList)!
    expect(lookup.params).toEqual({ indexed: true, logicalIds: ['three'] })
    observer.reply(lookup.id!, { sessions: [{ logicalId: 'three', indexName: 'Last viewed', nativeName: '', title: 'Last viewed' }] })
    await flush()
    observer.event(Events.SessionsLive, { sessions: [{ session: '13', logicalId: 'done', file: '/done.jsonl', status: 'idle' }] })
    observer.event(Events.SessionsLive, { sessions: [] })
    const list = activeHosts.get(a.id)!.list!
    expect(list.rows.map(r => r.logicalId).sort()).toEqual(['done', 'three'])
    expect(list.rows.find(row => row.logicalId === 'three')?.title).toBe('Last viewed')
    expect(list.rows.find(row => row.logicalId === 'done')?.unread).toBe(true)
    const work = { session: '14', status: 'working' }
    observer.event(Events.SessionsLive, { sessions: [work] })
    observer.event(Events.SessionsLive, { sessions: [{ ...work, logicalId: 'q' }] })
    observer.event(Events.SessionsLive, { sessions: [{ ...work, logicalId: 'q', status: 'waiting' }] })
    expect(list.rows.filter(row => row.logicalId === 'q')).toMatchObject([{ status: 'waiting' }])
    expect(list.rows).toHaveLength(3)
    expect(observer.methods()).toEqual([Methods.DaemonInfo, Methods.SessionsLive, Methods.SessionsList])
    const jump = store.switchTo(a.id, list.rows.find(row => row.logicalId === 'three')!)
    const chat = sock()
    await open([], chat, { pid: 123, startedAt: 2000 })
    await jump
    expect(sessions.activeTab.value?.logicalId).toBe('three')
    expect(chat.request(Methods.SessionOpen)?.params).toEqual({ logicalId: 'three' })
    expect(chat.request(Methods.SessionSubscribe)).toBeUndefined()
    expect(sessions.tabByLogicalId('two')).toBeUndefined()
    expect(sessions.openSession({ logicalId: 'one' })!.draft).toBe('from A')
  })

  it('keeps the same logical ID and draft isolated across hosts when a handle is reused', async () => {
    const { store, a, b, sessions, open, sock, sockets, activeHosts } = await setup()
    const same = { logicalId: 'shared', session: '5', cwd: '/p' }
    const there = store.switchTo(b.id)
    await open([], sock(), {})
    await there
    sessions.openSession(same)!.draft = 'draft B'
    const back = store.switchTo(a.id)
    const observer = sockets.at(-2)!
    await open([], sock(), {})
    await back
    sessions.openSession(same)!.draft = 'draft A'
    await open([{ ...same, status: 'waiting', title: 'Remote B' }], observer, {})
    const row = activeHosts.get(b.id)!.list!.rows[0]
    expect(row.title).toBe('Remote B')
    expect(sessions.activeTab.value?.draft).toBe('draft A')
    const jump = store.switchTo(b.id, row)
    const chat = sock()
    await open([{ ...same, logicalId: 'different', status: 'idle' }], chat, { pid: 700 })
    await jump
    expect(chat.request(Methods.SessionOpen)?.params).toEqual({ logicalId: 'shared' })
    expect(chat.request(Methods.SessionSubscribe)).toBeUndefined()
    expect(sessions.activeTab.value?.draft).toBe('draft B')
    expect(sessions.sessions.tabs.filter(t => !sessions.isDraft(t))).toHaveLength(1)
  })

  it('drops an obsolete jump and closes all background connections on disconnect', async () => {
    const { store, a, b, open, sock, sockets, sessions, activeHosts, visit } = await setup()
    const remote = await visit()
    await open([{ session: 'gone', status: 'waiting' }], remote)
    const previous = activeHosts.get(b.id)!.list!.rows[0]
    remote.event(Events.SessionsLive, { sessions: [{ session: 'now', status: 'working' }] })
    await store.switchTo(b.id, previous)
    expect(store.daemons.current).toBe(a.id)

    const current = activeHosts.get(b.id)!.list!.rows[0]
    const jump = store.switchTo(b.id, current)
    const cancelled = sock()
    const back = store.switchTo(a.id)
    await expect(jump).rejects.toThrow()
    await back
    expect(cancelled.closed).toBe(true)
    expect(sessions.sessions.tabs.some(t => t.session === 'now')).toBe(false)
    const front = sockets.at(-2)!
    expect(front.closed || remote.closed).toBe(false)
    store.disconnectDaemon()
    expect(activeHosts.size).toBe(0)
    expect(front.closed && remote.closed).toBe(true)
  })

  it('rejects stale snapshots and handles disconnect, redial, revoked credentials and cleanup', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('fetch', vi.fn(() => Promise.resolve({ ok: true })))
    const env = await setup()
    const { store, b, sock, activeHosts, visit } = env
    const observer = await visit()
    await greet(observer)
    const work = { session: '2', status: 'working', title: 'Background' }
    observer.event(Events.SessionsLive, { sessions: [work] })
    observer.reply(observer.request(Methods.SessionsLive)!.id!, { sessions: [] })
    await flush()
    const feed = activeHosts.get(b.id)!
    expect(feed.list?.rows[0]).toMatchObject(work)
    const stale = observer.onmessage!
    observer.drop()
    expect(feed.status).toBe('offline')
    await vi.advanceTimersByTimeAsync(600)
    expect(sock()).not.toBe(observer)
    await env.open([])
    stale({ data: JSON.stringify({ event: Events.SessionsLive, data: { sessions: [work] } }) })
    expect(feed.list?.rows).toEqual([])
    expect(feed.status).toBe('online')
    sock().drop()
    await vi.advanceTimersByTimeAsync(600)
    sock().drop() // handshake failed, but HTTP health is reachable: keep retrying
    await flush(15)
    expect(feed.status).toBe('handshake-failed')
    await vi.advanceTimersByTimeAsync(1100)
    sock().drop(4401) // the daemon did not accept the credential
    await flush(15)
    expect(feed.status).toBe('rejected')
    const attempts = env.sockets.length
    await vi.advanceTimersByTimeAsync(20000)
    expect(env.sockets).toHaveLength(attempts)

    store.addPairedDaemon({ url: B, deviceId: 'new', credential: CB })
    expect(activeHosts.has(b.id)).toBe(false)
    const moved = await visit()
    store.updateProfile(b.id, { url: 'ws://127.0.0.1:9001/ws' })
    expect(moved.closed).toBe(true)
    expect(activeHosts.has(b.id)).toBe(false)
    const removed = store.addPairedDaemon({ url: B, deviceId: 'b', credential: CB })
    const deleted = await visit(removed.id)
    store.removeProfile(removed.id)
    expect(deleted.closed).toBe(true)
    expect(activeHosts.size).toBe(1) // only the foreground remains
  })

  it('binds remembered credentials to the paired URL across tab edits, redials, probes and switches', async () => {
    vi.useFakeTimers()
    const { store, b, sockets, open, probe, activeHosts, visit } = await setup()
    const key = `mogu.web.v1:daemon-credential:${b.id}`
    store.addPairedDaemon({ url: B, deviceId: 'b', credential: CB })
    sessionStorage.removeItem(key) // this tab relies on the shared pairing
    const remote = await visit()
    await open([], remote)
    const before = sockets.length
    remote.drop()

    // Another tab edits the same profile and remembers a different pairing.
    const url = 'ws://127.0.0.1:9020/ws'
    const list = JSON.parse(localStorage.getItem('mogu.web.v1:daemons')!)
    Object.assign(list.profiles.find((p: { id: string }) => p.id === b.id), { url, deviceId: 'new' })
    localStorage.setItem('mogu.web.v1:daemons', JSON.stringify(list))
    localStorage.setItem(key, JSON.stringify({ url, credential: CA }))
    await vi.advanceTimersByTimeAsync(1000)
    expect(activeHosts.has(b.id)).toBe(false)
    expect(store.credentialOf(b.id)).toBe('')
    probe.setChecker(null)
    probe.startProbing()
    await flush()
    expect(probe.probes[b.id].status).toBe('needs-pairing')
    await store.switchTo(b.id)
    expect(sockets).toHaveLength(before)

    // The reverse mismatch is also unsafe: a stale sessionStorage entry
    // for B must not override the new address after a reload.
    sessionStorage.setItem(key, JSON.stringify({ url: B, credential: CB }))
    store.loadDaemons()
    expect(store.profileById(b.id)?.url).toBe(url)
    expect(store.credentialOf(b.id)).toBe(CA)
    probe.stopProbing()
  })

  it.each(['replace', 'remove'])('does not reuse a feed after another tab changes the pairing: %s', async change => {
    vi.useFakeTimers()
    const { store, b, sock, open, visit, activeHosts } = await setup()
    const key = `mogu.web.v1:daemon-credential:${b.id}`
    store.addPairedDaemon({ url: B, deviceId: 'b', credential: CB })
    sessionStorage.removeItem(key)
    const observer = await visit()
    await open([], observer)
    const foreground = sock()
    observer.drop()
    if (change === 'remove') localStorage.removeItem(key)
    else localStorage.setItem(key, JSON.stringify({ url: B, credential: CA }))
    await vi.advanceTimersByTimeAsync(1000)
    expect(sock()).toBe(foreground)
    expect(activeHosts.has(b.id)).toBe(false)
  })

  it('never assigns an unbound string credential to a profile', async () => {
    const { store, b } = await setup()
    const key = `mogu.web.v1:daemon-credential:${b.id}`
    store.addPairedDaemon({ url: B, deviceId: 'b', credential: CB })
    localStorage.setItem(key, JSON.stringify(CB))
    sessionStorage.setItem(key, JSON.stringify(CA))
    store.loadDaemons()
    expect(store.credentialOf(b.id)).toBe('')
    expect(localStorage.getItem('mogu.web.v1:daemons')).not.toContain('mogu_dev_')
  })

  it('retries a timed-out live list after authentication instead of reporting a revoked pairing', async () => {
    vi.useFakeTimers()
    const health = vi.fn(() => Promise.resolve({ ok: true }))
    vi.stubGlobal('fetch', health)
    const { b, sock, open, visit, activeHosts } = await setup()
    const slow = await visit()
    await greet(slow)
    expect(slow.request(Methods.SessionsLive)).toBeDefined()
    await vi.advanceTimersByTimeAsync(8001)
    expect(activeHosts.get(b.id)?.status).toBe('offline')
    expect(health).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(1000)
    expect(sock()).not.toBe(slow)
    await open()
    expect(activeHosts.get(b.id)?.status).toBe('online')
  })

  it('restores the feed after a temporarily offline foreground switch', async () => {
    vi.stubGlobal('fetch', vi.fn(() => Promise.reject(new Error('offline'))))
    const { store, a, b, open, sock, sockets, visit, activeHosts } = await setup()
    await open([], await visit())
    const failed = store.switchTo(b.id)
    sock().drop()
    await expect(failed).rejects.toThrow()
    expect(activeHosts.get(b.id)?.status).toBe('offline')
    const back = store.switchTo(a.id)
    const resumed = sockets.at(-2)!
    expect(resumed.url).toBe(B)
    await open()
    await back
    await greet(resumed)
    resumed.reply(resumed.request(Methods.SessionsLive)!.id!, { sessions: [{ session: '2', status: 'waiting' }] })
    await flush()
    expect(activeHosts.get(b.id)?.status).toBe('online')
    expect(activeHosts.get(b.id)?.list?.rows[0].session).toBe('2')
    expect(store.daemons.current).toBe(a.id)
  })

  it.each([
    'https://web.example/#pin=0123456',
    'https://web.example/#pin=' + BAD_LAST,
    'https://web.example/#daemon=invalid&pin=' + PIN,
    B + '?pin=' + PIN + '#pin=' + PIN,
    B + '#daemon=' + encodeURIComponent(A) + '&pin=' + PIN,
    'https://web.example/?pin=' + PIN + '#daemon=' + encodeURIComponent(B) + '&pin=' + PIN,
  ])('never combines an invalid link with a previous PIN (case %#)', async (link) => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await w.get('[data-testid="daemon-add"]').trigger('click')
    const pin = w.get<HTMLInputElement>('[data-testid="pair-pin"]')
    await pin.setValue(PIN)
    await w.get('[data-testid="connect-url"]').setValue(link)
    await w.get('[data-testid="daemon-pair"]').trigger('submit')
    await flush(3)
    expect(env.pairSockets).toHaveLength(0)
    expect(pin.element.value).toBe('')
    expect(w.find('[data-testid="connect-error"]').exists()).toBe(true)
    w.unmount()
  })

  it('does not split a typed link at a valid prefix or send its PIN before confirmation', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await w.get('[data-testid="daemon-add"]').trigger('click')
    const address = w.get<HTMLInputElement>('[data-testid="connect-url"]')
    const pin = w.get<HTMLInputElement>('[data-testid="pair-pin"]')
    const submit = () => w.get('[data-testid="daemon-pair"]').trigger('submit')
    for (const ch of 'https://box.example/#pin=' + PIN + 'C') {
      address.element.value += ch
      await address.trigger('input')
    }
    expect(address.element.value).toBe('https://box.example/#pin=' + PIN + 'C')
    await submit()
    expect(env.pairSockets).toHaveLength(0)
    expect(pin.element.value).toBe('')
    const native = 'wss://box.example/ws#pin=' + PIN
    for (const ch of native) {
      pin.element.value += ch
      await pin.trigger('input')
    }
    expect(pin.element.value).toBe(native)
    await submit()
    expect(w.get('[data-testid="pair-confirm-target"]').text()).toContain('box.example')
    expect(pin.element.value).toBe(PIN)
    expect(env.pairSockets).toHaveLength(0)
    await submit()
    expect(env.pairSockets.map(s => s.url)).toEqual(['wss://box.example/pair'])
    w.unmount()
  })

  it('pairs a new daemon: PIN in the first frame only, check code, then save and switch on approval', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await w.find('[data-testid="daemon-add"]').trigger('click')
    await nextTick()
    // A pasted native link is split into address and PIN; the query is dropped.
    await w.get('[data-testid="connect-url"]').trigger('paste', clipboard('ws://127.0.0.1:9100/ws?pin=' + PIN))
    await nextTick()
    expect((w.find('[data-testid="connect-url"]').element as HTMLInputElement).value).toBe('ws://127.0.0.1:9100/ws')
    expect((w.find('[data-testid="pair-pin"]').element as HTMLInputElement).value).toBe(PIN)
    expect(w.find('[data-testid="daemon-pair"] [type="checkbox"]').exists()).toBe(false)
    await w.find('[data-testid="pair-label"]').setValue('my phone')
    await w.find('[data-testid="daemon-pair"]').trigger('submit')
    await flush(3)
    const ps = env.pairSockets[0]
    expect(ps.url).toBe('ws://127.0.0.1:9100/pair')
    expect(ps.secret).toBe(PIN)
    ps.open()
    expect(ps.sent).toEqual([{ version: 3, invite: PIN, label: 'my phone' } as never])
    ps.push({ state: 'pending', check: '424242', expiresAt: Date.now() + 60_000 } as never)
    await nextTick()
    expect(w.find('[data-testid="pair-check"]').text()).toBe('424242')
    expect(env.store.profileByURL('ws://127.0.0.1:9100/ws')).toBeUndefined() // nothing before approval
    const cred = 'mogu_dev_' + 'n'.repeat(32)
    ps.push({ state: 'approved', credential: cred, deviceId: 'dev9' } as never)
    await flush(5)
    expect(ps.sent).toHaveLength(1) // nothing after the PIN
    expect(ps.closed).toBe(true)
    expect(w.find('[data-testid="pair-done"]').exists()).toBe(false)
    expect(w.find('[data-testid="daemon-list"]').exists()).toBe(false)
    const p = env.store.profileByURL('ws://127.0.0.1:9100/ws')!
    expect(env.store.credentialOf(p.id)).toBe(cred)
    expect(p.remember).toBe(true)
    expect(JSON.parse(localStorage.getItem('mogu.web.v1:daemon-credential:' + p.id)!)).toEqual({ url: p.url, credential: cred })
    expect(JSON.stringify({ ...localStorage, ...sessionStorage })).not.toContain(PIN)
    expect(env.store.daemons.current).toBe(p.id)
    expect(env.sock().url).toBe(p.url)
    expect(env.sock().secret).toBe(cred)
    await env.open()
    expect(env.connection.connection.state).toBe('open')
    expect(document.body.innerHTML).not.toContain('mogu_dev_')
    w.unmount()
  })

  it('pairs the current daemon again with a fresh connection and no return to the list', async () => {
    const { store, Panel, a, sock, sockets, open, pairSockets } = await setup()
    const old = sock()
    store.daemons.panel = true
    store.updateProfile(a.id, { url: A, followAtStartup: true })
    const w = mount(Panel, { props: { pairId: a.id }, attachTo: document.body })
    const pin = w.get<HTMLInputElement>('[data-testid="pair-pin"]')
    await pin.setValue(PIN)
    await pin.trigger('paste', clipboard(B + '#pin=' + PIN))
    expect(w.get<HTMLInputElement>('[data-testid="connect-url"]').element.value).toBe(A)
    expect(pin.element.value).toBe('')
    expect(pairSockets).toHaveLength(0)
    await pin.setValue(PIN)
    await w.get('form').trigger('submit')
    const ps = pairSockets[0]
    ps.open()
    ps.push({ state: 'pending', check: '123456', expiresAt: Date.now() + 60_000 } as never)
    const replacement = 'mogu_dev_' + 'y'.repeat(32)
    ps.push({ state: 'approved', credential: replacement, deviceId: 'replaced' } as never)
    await flush(10)
    expect(old.closed).toBe(true)
    expect(sockets).toHaveLength(2)
    expect(sock().secret).toBe(replacement)
    expect(store.daemons.panel).toBe(false)
    expect(store.profileById(a.id)?.followAtStartup).toBe(true)
    expect(w.find('[data-testid="daemon-list"]').exists()).toBe(false)
    await open()
    w.unmount()
  })

  it.each([true, false])('reports unavailable storage without using a stale credential (tab available: %s)', async tab => {
    const { store, Panel, sock, open, pairSockets, a, b } = await setup()
    const ui = (await import('@/stores/ui')).ui
    const w = mount(Panel, { props: { pairId: b.id }, attachTo: document.body })
    const front = sock()
    vi.stubGlobal('localStorage', null)
    if (!tab) vi.stubGlobal('sessionStorage', null)
    await w.get('[data-testid="pair-pin"]').setValue(PIN)
    await w.get('form').trigger('submit')
    const ps = pairSockets[0]
    ps.open()
    ps.push({ state: 'pending', check: '123456', expiresAt: Date.now() + 60_000 } as never)
    const credential = 'mogu_dev_' + 'z'.repeat(32)
    ps.push({ state: 'approved', credential, deviceId: 'replacement' } as never)
    await flush(10)
    if (tab) {
      expect(sock().secret).toBe(credential)
      await open()
      expect(ui.toasts.at(-1)?.text).toContain('only in this tab')
      expect(store.canFollowAtStartup(b)).toBe(false)
    } else {
      expect(w.get('[data-testid="connect-error"]').text()).toContain('Allow browser storage')
      expect((w.get('[data-testid="pair-pin"]').element as HTMLInputElement).value).toBe('')
      expect(store.daemons.current).toBe(a.id)
      expect(sock()).toBe(front)
      expect(front.closed).toBe(false)
    }
    w.unmount()
  })

  it('refuses ws:// to another computer from an https:// page and a short PIN without opening a socket', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await w.find('[data-testid="daemon-add"]').trigger('click')
    await nextTick()
    await w.find('[data-testid="connect-url"]').setValue('ws://192.168.31.141:8765/ws')
    await nextTick()
    // ws:// to another computer gets a note that the http:// page is unprotected.
    expect(w.find('[data-testid="pair-plain-warning"]').exists()).toBe(true)
    await w.find('[data-testid="connect-url"]').setValue('ws://12.12.123.32:8765/ws')
    await nextTick()
    expect(w.find('[data-testid="pair-plain-warning"]').exists()).toBe(true)
    await w.find('[data-testid="connect-url"]').setValue('ws://127.0.0.1:8765/ws')
    await nextTick()
    expect(w.find('[data-testid="pair-plain-warning"]').exists()).toBe(false)
    await w.find('[data-testid="connect-url"]').setValue('ws://12.12.123.32:8765/ws')
    vi.stubGlobal('location', new URL('https://web.example/'))
    await w.find('[data-testid="pair-pin"]').setValue(PIN)
    await w.find('[data-testid="daemon-pair"]').trigger('submit')
    await flush(3)
    expect(w.find('[data-testid="connect-error"]').text()).toContain('wss://')
    vi.unstubAllGlobals()
    await w.find('[data-testid="connect-url"]').setValue('wss://mogu.example/ws')
    const pinEl = w.find('[data-testid="pair-pin"]').element as HTMLInputElement
    expect(pinEl.getAttribute('inputmode')).not.toBe('numeric')
    expect(pinEl.maxLength).toBeGreaterThan(43)
    for (const bad of ['123', '0123456', BAD_LAST, PIN + '=', PIN + 'A', PIN.slice(0, 40) + '+/0', PIN.slice(0, 20) + ' ' + PIN.slice(21)]) {
      await w.find('[data-testid="pair-pin"]').setValue(bad)
      await w.find('[data-testid="daemon-pair"]').trigger('submit')
      await flush(3)
      expect(w.find('[data-testid="connect-error"]').exists()).toBe(true)
      expect(env.pairSockets).toHaveLength(0)
    }
    // An invalid link must not carry a previous invite over to a new address.
    await w.find('[data-testid="pair-pin"]').setValue(PIN)
    await w.get('[data-testid="connect-url"]').trigger('paste', clipboard('ws://127.0.0.1:9101/ws#pin=0123456'))
    expect(pinEl.value).toBe('')
    // Pasting a pairing link into the PIN field splits it and never auto-submits; an invalid link PIN is not accepted.
    await w.get('[data-testid="pair-pin"]').trigger('paste', clipboard('http://127.0.0.1:9100/#pin=' + PIN))
    expect((w.find('[data-testid="connect-url"]').element as HTMLInputElement).value).toBe('ws://127.0.0.1:9100/ws')
    expect((w.find('[data-testid="pair-pin"]').element as HTMLInputElement).value).toBe(PIN)
    expect(w.find('[data-testid="pair-confirm-target"]').text()).toContain('127.0.0.1:9100')
    expect(env.pairSockets).toHaveLength(0)
    await w.get('[data-testid="pair-pin"]').trigger('paste', clipboard('ws://127.0.0.1:9101/ws#pin=0123456'))
    expect((w.find('[data-testid="connect-url"]').element as HTMLInputElement).value).toBe('ws://127.0.0.1:9101/ws')
    expect((w.find('[data-testid="pair-pin"]').element as HTMLInputElement).value).toBe('')
    await w.find('[data-testid="daemon-pair"]').trigger('submit')
    await flush(3)
    expect(w.find('[data-testid="connect-error"]').exists()).toBe(true)
    expect(env.pairSockets).toHaveLength(0)
    w.unmount()
  })

  it('cancelling while waiting closes the pairing socket and keeps nothing', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    await w.find('[data-testid="daemon-add"]').trigger('click')
    await nextTick()
    await w.find('[data-testid="connect-url"]').setValue('wss://mogu.example/ws')
    await w.find('[data-testid="pair-pin"]').setValue(PIN)
    await w.find('[data-testid="daemon-pair"]').trigger('submit')
    await flush(3)
    const ps = env.pairSockets[0]
    ps.open()
    ps.push({ state: 'pending', check: '111111', expiresAt: Date.now() + 60_000 } as never)
    await nextTick()
    await w.find('[data-testid="pair-cancel"]').trigger('click')
    await flush(3)
    expect(ps.closed).toBe(true)
    // A late approval on the closed socket changes nothing.
    ps.onmessage?.({ data: JSON.stringify({ state: 'approved', credential: 'mogu_dev_' + 'x'.repeat(32), deviceId: 'z' }) })
    await flush(3)
    expect(env.store.isPaired(env.c.id)).toBe(false)
    expect(w.find('[data-testid="pair-pin"]').exists()).toBe(true)
    w.unmount()
  })

  it('opens on a pairing link and asks to confirm its target', async () => {
    const env = await setup()
    env.store.daemons.pairLink = { daemon: 'wss://mogu.example/ws', pin: PIN }
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    expect(w.find('[data-testid="daemon-pair"]').exists()).toBe(true)
    expect(w.find('[data-testid="pair-confirm-target"]').text()).toContain('mogu.example:443')
    expect(env.store.daemons.pairLink).toBeNull()
    expect(env.pairSockets).toHaveLength(0) // nothing is sent before the user confirms
    w.unmount()
  })

  it('renames a daemon; a new address must be paired again', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    const row = () => w.findAll('[data-testid="daemon-row"]').find((r) => r.attributes('data-id') === env.b.id)!
    await row().find('[data-testid="daemon-edit"]').trigger('click')
    await nextTick()
    await w.find('[data-testid="connect-name"]').setValue('builder')
    await w.find('[data-testid="daemon-form"]').trigger('submit')
    await nextTick()
    expect(env.store.profileById(env.b.id)!.name).toBe('builder')
    expect(env.store.isPaired(env.b.id)).toBe(true)
    await row().find('[data-testid="daemon-edit"]').trigger('click')
    await nextTick()
    await w.find('[data-testid="connect-url"]').setValue('127.0.0.1:9001')
    await nextTick()
    expect(w.find('[data-testid="edit-repair-note"]').exists()).toBe(true)
    await w.find('[data-testid="daemon-form"]').trigger('submit')
    await nextTick()
    expect(env.store.isPaired(env.b.id)).toBe(false)
    w.unmount()
  })

  it('removes a daemon only after asking', async () => {
    const env = await setup()
    const w = mount(env.Panel, { attachTo: document.body })
    await flush(10)
    const row = w.findAll('[data-testid="daemon-row"]').find((r) => r.attributes('data-id') === env.b.id)!
    await row.find('[data-testid="daemon-remove"]').trigger('click')
    await nextTick()
    expect(w.find('[data-testid="daemon-remove-confirm"]').text()).toContain('build box')
    await w.find('[data-testid="daemon-remove-cancel"]').trigger('click')
    await nextTick()
    expect(env.store.daemons.profiles).toHaveLength(3)
    await w.findAll('[data-testid="daemon-row"]').find((r) => r.attributes('data-id') === env.b.id)!.find('[data-testid="daemon-remove"]').trigger('click')
    await nextTick()
    await w.find('[data-testid="daemon-remove-ok"]').trigger('click')
    await nextTick()
    expect(env.store.profileById(env.b.id)).toBeUndefined()
    expect(env.store.credentialOf(env.b.id)).toBe('')
    w.unmount()
  })
})

describe('scanning a pairing QR code', () => {
  function camera() {
    const track = { stop: vi.fn() }
    const stream = { getTracks: () => [track] }
    const getUserMedia = vi.fn(() => Promise.resolve(stream))
    vi.stubGlobal('navigator', { ...navigator, mediaDevices: { getUserMedia } })
    HTMLMediaElement.prototype.play = vi.fn(() => Promise.resolve())
    Object.defineProperty(HTMLMediaElement.prototype, 'readyState', { configurable: true, get: () => 4 })
    Object.defineProperty(HTMLMediaElement.prototype, 'srcObject', { configurable: true, get: () => null, set: () => {} })
    return { track, getUserMedia }
  }

  it('reads the code on this device with the back camera, then stops the camera', async () => {
    const cam = camera()
    vi.useFakeTimers()
    let code = ''
    vi.stubGlobal(
      'BarcodeDetector',
      class {
        constructor(readonly opts: { formats: string[] }) {}
        detect() {
          return Promise.resolve(code ? [{ rawValue: code }] : [])
        }
      },
    )
    const Scanner = (await import('./PairScanner.vue')).default
    const w = mount(Scanner, { attachTo: document.body })
    await flush(10)
    expect(cam.getUserMedia).toHaveBeenCalledWith({ video: { facingMode: 'environment' }, audio: false })
    expect(w.find('[data-testid="pair-scanner"]').attributes('data-state')).toBe('scanning')
    code = 'https://web.example/#daemon=' + encodeURIComponent('wss://h.example/ws') + '&pin=' + PIN
    await vi.advanceTimersByTimeAsync(300)
    await flush(5)
    expect(w.emitted('result')?.[0]).toEqual([code])
    expect(cam.track.stop).toHaveBeenCalled()
    w.unmount()
  })

  it('explains the other ways without BarcodeDetector, and closing stops the camera', async () => {
    const cam = camera()
    vi.stubGlobal('BarcodeDetector', undefined)
    const Scanner = (await import('./PairScanner.vue')).default
    let w = mount(Scanner, { attachTo: document.body })
    await flush(5)
    expect(w.find('[data-testid="pair-scanner-unavailable"]').exists()).toBe(true)
    expect(cam.getUserMedia).not.toHaveBeenCalled()
    w.unmount()
    vi.stubGlobal(
      'BarcodeDetector',
      class {
        detect() {
          return Promise.resolve([])
        }
      },
    )
    w = mount(Scanner, { attachTo: document.body })
    await flush(10)
    w.unmount()
    expect(cam.track.stop).toHaveBeenCalled()
  })
})
