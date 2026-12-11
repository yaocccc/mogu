import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Methods } from '@/protocol/types'
import type { Frame } from '@/protocol/types'
import { FakeSocket, flush, info, items, snapshot } from './helpers'
import { storageKey } from '@/lib/storage'

// Fresh store modules per test: the stores are page singletons.
async function setup(over: Record<string, unknown> = {}, keepStorage = false) {
  vi.resetModules()
  if (!keepStorage) {
    localStorage.clear()
    sessionStorage.clear()
  }
  const connection = await import('@/stores/connection')
  const daemonStore = await import('@/stores/daemon')
  const workspace = await import('@/stores/workspace')
  const store = await import('@/stores/sessions')
  const ui = await import('@/stores/ui')
  daemonStore.installDaemonStore()
  workspace.installWorkspaceStore()
  store.installSessionStore()
  const sockets: FakeSocket[] = []
  connection.setSocketFactory((url) => {
    const s = new FakeSocket(url)
    sockets.push(s)
    return s
  })
  const ready = connection.connect({ url: 'ws://127.0.0.1:8765/ws', credential: 'mogu_dev_testcredential00000000', remember: false })
  const sock = () => sockets[sockets.length - 1]
  sock().open()
  sock().reply(sock().request(Methods.DaemonInfo)!.id!, info(over))
  await ready
  await flush()
  /** answer the newest unanswered request of a method on the current socket. */
  const answered = new Set<string>()
  function pending(method: string): Frame | undefined {
    const s = sock()
    return s.sent.find((f) => f.method === method && !answered.has(sockets.indexOf(s) + ':' + f.id))
  }
  async function reply(method: string, result: unknown) {
    const f = pending(method)
    if (!f) throw new Error('no pending ' + method + ' in ' + sock().methods().join(','))
    answered.add(sockets.indexOf(sock()) + ':' + f.id)
    sock().reply(f.id!, result)
    await flush(10)
    return f
  }
  async function fail(method: string, code: string) {
    const f = pending(method)
    if (!f) throw new Error('no pending ' + method)
    answered.add(sockets.indexOf(sock()) + ':' + f.id)
    sock().fail(f.id!, code)
    await flush(10)
    return f
  }
  // Bootstrap calls of the daemon store.
  await reply(Methods.SessionsLive, { sessions: [] })
  await reply(Methods.ProjectsList, { projects: [] })
  return { connection, store, ui, sockets, sock, reply, fail, pending }
}

beforeEach(() => vi.useRealTimers())
afterEach(() => vi.useRealTimers())

describe('session store', () => {
  it('turns a draft into a session strictly in order: new → subscribe → prompt', async () => {
    const { store, sock, reply } = await setup()
    const tab = store.activeTab.value!
    expect(store.isDraft(tab)).toBe(true)
    store.setDraft(tab.id, 'hello')
    const sent = store.send(tab.id, 'hello')
    await flush()
    expect(tab.pending).toBe('hello')
    expect(tab.draft).toBe('')
    const order = () => sock().methods().filter((m) => m.startsWith('session.'))
    expect(order()).toEqual([Methods.SessionNew])
    const created = await reply(Methods.SessionNew, { session: { session: 'h1', cwd: '/home/u/proj' } })
    expect(created.params).toMatchObject({ cwd: '/home/u/proj' })
    expect(order()).toEqual([Methods.SessionNew, Methods.SessionSubscribe])
    await reply(Methods.SessionSubscribe, snapshot('h1', 1, []))
    expect(order()).toEqual([Methods.SessionNew, Methods.SessionSubscribe, Methods.SessionPrompt])
    expect(sock().request(Methods.SessionPrompt)!.params).toMatchObject({ session: 'h1', text: 'hello' })
    await reply(Methods.SessionPrompt, {})
    await expect(sent).resolves.toBe(true)
    expect(store.getTab(tab.id)!.sending).toBe(false)
    expect(store.getTab(tab.id)!.pending).toBe('')
  })

  it('subscribes to a bounded window, loads one adjacent page on request, and resubscribes on reset', async () => {
    const { store, sock, reply, pending } = await setup()
    const { loadOlder } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    const sub = await reply(Methods.SessionSubscribe, { ...snapshot('h', 2, items('c')), itemBase: 2 })
    expect(sub.params).toEqual({ session: 'h', maxBytes: 65536 })
    expect(pending(Methods.SessionHistory)).toBeUndefined()
    const page = loadOlder(tab)
    expect(await loadOlder(tab)).toBe(false)
    expect((await reply(Methods.SessionHistory, { revision: 2, itemBase: 1, items: items('b') })).params).toEqual({ session: 'h', before: 2, revision: 2, maxBytes: 65536 })
    expect(await page).toBe(true)
    expect(tab.snapshot?.items.map(i => i.id)).toEqual(['b', 'c'])
    sock().event('session.patch', { session: 'h', revision: 3, deltas: [{ index: 2, id: 'c', text: '!' }] })
    expect(tab.snapshot?.items[1].text).toBe('c!')
    sock().event('session.patch', { session: 'h', revision: 4, windowReset: true })
    expect(pending(Methods.SessionSubscribe)?.params).toEqual({ session: 'h', maxBytes: 65536 })
    // A legacy daemon ignores maxBytes and supplies all items without itemBase.
    await reply(Methods.SessionSubscribe, snapshot('h', 4, items('a', 'b', 'c')))
    expect(await loadOlder(tab)).toBe(false)
    expect(pending(Methods.SessionHistory)).toBeUndefined()
  })

  it('discards stale or noncontiguous pages without losing the loaded window', async () => {
    const { store, sock, reply } = await setup()
    const { loadOlder } = await import('@/stores/sessionHistory')
    const tab = store.openSession({ session: 'h' })!
    await reply(Methods.SessionSubscribe, { ...snapshot('h', 1, items('b')), itemBase: 2 })
    for (const mode of ['changed', 'left', 'gap']) {
      const rev = tab.snapshot!.revision
      const waiting = loadOlder(tab)
      if (mode === 'changed') sock().event('session.patch', { session: 'h', revision: rev + 1 })
      if (mode === 'left') { store.newDraft(); store.activate(tab.id) }
      await reply(Methods.SessionHistory, { revision: rev, itemBase: mode === 'gap' ? 0 : 1, items: items('a') })
      expect(await waiting).toBe(false)
      expect(tab.snapshot!.items.map(i => i.id)).toEqual(['b'])
    }
  })

  it('only reads a deferred item on demand in ordered byte chunks (split UTF-8)', async () => {
    const { store, reply, pending } = await setup()
    const { loadDeferred } = await import('@/stores/sessionHistory')
    const item = { id: 'a', role: 'assistant', text: '很大' }
    const bytes = new TextEncoder().encode(JSON.stringify(item))
    const stub = { id: item.id, role: item.role, deferredBytes: bytes.length }
    const tab = store.openSession({ session: 'h' })!
    await reply(Methods.SessionSubscribe, { ...snapshot('h', 5, [stub]), itemBase: 9 })
    expect(pending(Methods.SessionItemChunk)).toBeUndefined()
    const split = bytes.findIndex(b => b > 127) + 1
    const loading = loadDeferred(tab, 9)
    let offset = 0
    for (const end of [split, bytes.length]) {
      expect(pending(Methods.SessionItemChunk)?.params).toEqual({ session: 'h', index: 9, revision: 5, offset })
      await reply(Methods.SessionItemChunk, { revision: 5, next: end, done: end === bytes.length, data: btoa(String.fromCharCode(...bytes.slice(offset, end))) })
      offset = end
    }
    expect(await loading).toBe(true)
    expect(tab.snapshot!.items).toEqual([item])
  })

  it('stops an item download on disconnect or a wrong chunk offset, preserving the placeholder', async () => {
    const { store, connection, reply, pending } = await setup()
    const { loadDeferred } = await import('@/stores/sessionHistory')
    const stub = { id: 'a', role: 'user', deferredBytes: 8 }
    const tab = store.openSession({ session: 'h' })!
    await reply(Methods.SessionSubscribe, snapshot('h', 1, [stub]))
    const broken = loadDeferred(tab, 0)
    await reply(Methods.SessionItemChunk, { revision: 1, data: 'YQ==', next: 2, done: false })
    expect(await broken).toBe(false)
    const waiting = loadDeferred(tab, 0)
    expect(pending(Methods.SessionItemChunk)).toBeTruthy()
    connection.disconnect()
    expect(await waiting).toBe(false)
    expect(tab.snapshot!.items).toEqual([stub])
  })

  it('buffers patches that arrive while subscribing and applies the newer ones', async () => {
    const { store, sock, reply } = await setup()
    const tab = store.openSession({ session: 'h2' })!
    expect(tab.phase).toBe('subscribing')
    sock().event('session.patch', { session: 'h2', revision: 5, deltas: [] }) // older: dropped
    sock().event('session.patch', { session: 'h2', revision: 6, items: { start: 1, items: items('b2') } })
    expect(store._bufferedPatches(tab.id).length).toBe(2)
    await reply(Methods.SessionSubscribe, snapshot('h2', 5, items('a', 'b')))
    const t = store.getTab(tab.id)!
    expect(t.phase).toBe('ready')
    expect(t.snapshot!.revision).toBe(6)
    expect(t.snapshot!.items.map((i) => i.id)).toEqual(['a', 'b2'])
  })

  it('applies patches in order and resubscribes on a gap', async () => {
    const { store, sock, reply } = await setup()
    const tab = store.openSession({ session: 'h3' })!
    await reply(Methods.SessionSubscribe, snapshot('h3', 1, items('a')))
    sock().event('session.patch', { session: 'h3', revision: 2, deltas: [{ index: 0, id: 'a', text: '+' }] })
    expect(store.getTab(tab.id)!.snapshot!.items[0].text).toBe('a+')
    const before = sock().methods().filter((m) => m === Methods.SessionSubscribe).length
    sock().event('session.patch', { session: 'h3', revision: 4 })
    await flush()
    expect(sock().methods().filter((m) => m === Methods.SessionSubscribe).length).toBe(before + 1)
    expect(store.getTab(tab.id)!.snapshot!.revision).toBe(2) // unchanged until the new snapshot
  })

  it('restores the draft when the outcome is unknown and never resends', async () => {
    const { store, sock, reply, sockets } = await setup()
    const tab = store.openSession({ session: 'h4' })!
    await reply(Methods.SessionSubscribe, snapshot('h4', 1, []))
    void store.send(tab.id, 'do it')
    await flush()
    expect(sock().request(Methods.SessionPrompt)).toBeDefined()
    sock().drop()
    await flush(10)
    const t = store.getTab(tab.id)!
    expect(t.draft).toBe('do it')
    expect(t.pending).toBe('')
    expect(t.sending).toBe(false)
    // Reconnect to the same daemon: resubscribe only.
    await new Promise((r) => setTimeout(r, 300))
    const s2 = sockets[sockets.length - 1]
    s2.open()
    s2.reply(s2.request(Methods.DaemonInfo)!.id!, info())
    await flush(10)
    expect(s2.methods()).toContain(Methods.SessionSubscribe)
    expect(s2.methods()).not.toContain(Methods.SessionPrompt)
  })

  it('after a daemon restart reloads the viewed session by file, parks the others and moves unsaved text to New session', async () => {
    const { store, sock, reply, sockets, ui } = await setup()
    const saved = store.openSession({ session: 'h5' })!
    await reply(Methods.SessionSubscribe, snapshot('h5', 1, items('a'), { file: '/s/one.jsonl' }))
    expect(store.getTab(saved.id)!.file).toBe('/s/one.jsonl')
    const other = store.openSession({ session: 'h12' })!
    await reply(Methods.SessionSubscribe, snapshot('h12', 1, items('b'), { file: '/s/other.jsonl' }))
    const fresh = store.openSession({ session: 'h6' })!
    await reply(Methods.SessionSubscribe, snapshot('h6', 1, []))
    store.setDraft(fresh.id, 'unsent')
    store.activate(saved.id)
    sock().drop()
    await flush()
    await new Promise((r) => setTimeout(r, 300))
    const s2 = sockets[sockets.length - 1]
    s2.open()
    s2.reply(s2.request(Methods.DaemonInfo)!.id!, info({ pid: 200, startedAt: 2000 }))
    await flush(10)
    // Only the viewed session is reloaded; the other saved one waits, parked.
    expect(s2.sent.filter((f) => f.method === Methods.SessionOpen).map((f) => f.params)).toEqual([{ file: '/s/one.jsonl' }])
    expect(store.getTab(other.id)!.phase).toBe('parked')
    // The never-saved session is gone; its text is in the project's New session.
    expect(store.getTab(fresh.id)).toBeUndefined()
    expect(store.sessions.tabs.find((t) => store.isDraft(t))!.draft).toBe('unsent')
    expect(ui.ui.toasts.some((t) => /restarted|重启/.test(t.text))).toBe(true)
    // Viewing the parked one reopens it by file.
    store.activate(other.id)
    await flush()
    expect(s2.sent.filter((f) => f.method === Methods.SessionOpen).map((f) => f.params)).toContainEqual({ file: '/s/other.jsonl' })
  })

  it('reopens by file when the handle is gone', async () => {
    const { store, sock, reply, fail } = await setup()
    const tab = store.openSession({ file: '/s/two.jsonl' })!
    expect(sock().request(Methods.SessionOpen)!.params).toEqual({ file: '/s/two.jsonl' })
    await reply(Methods.SessionOpen, { session: { session: 'h7', file: '/s/two.jsonl', cwd: '/w' } })
    await fail(Methods.SessionSubscribe, 'not_found')
    expect(sock().methods().filter((m) => m === Methods.SessionOpen).length).toBe(2)
    expect(store.getTab(tab.id)!.cwd).toBe('/w')
  })

  it('applies a staged model with the wire field names before prompting', async () => {
    const { store, sock, reply } = await setup()
    const tab = store.openSession({ session: 'h10' })!
    await reply(Methods.SessionSubscribe, snapshot('h10', 1, []))
    store.setStaged(tab.id, { provider: 'openai', modelId: 'gpt-x', thinking: 'high' })
    const sent = store.send(tab.id, 'go')
    await flush()
    expect((await reply(Methods.SessionSetModel, {})).params).toEqual({ session: 'h10', provider: 'openai', id: 'gpt-x' })
    expect((await reply(Methods.SessionSetThinking, {})).params).toEqual({ session: 'h10', level: 'high' })
    await reply(Methods.SessionPrompt, {})
    await expect(sent).resolves.toBe(true)
    expect(store.getTab(tab.id)!.staged.modelId).toBeUndefined()
    const order = sock().methods().filter((m) => m.startsWith('session.') && m !== Methods.SessionSubscribe)
    expect(order).toEqual([Methods.SessionSetModel, Methods.SessionSetThinking, Methods.SessionPrompt])
  })

  it('drops the pending bubble once the transcript has the message, before the reply', async () => {
    const { store, sock, reply } = await setup()
    const tab = store.openSession({ session: 'h11' })!
    await reply(Methods.SessionSubscribe, snapshot('h11', 1, [{ id: 'u0', role: 'user', text: 'old' }]))
    const sent = store.send(tab.id, 'new')
    await flush()
    expect(store.getTab(tab.id)!.pending).toBe('new')
    sock().event('session.patch', { session: 'h11', revision: 2, items: { start: 1, items: [{ id: 'u1', role: 'user', text: 'new' }] } })
    await flush()
    const t = store.getTab(tab.id)!
    expect(t.pending).toBe('')
    expect(t.sending).toBe(true) // still waiting for the reply
    await reply(Methods.SessionPrompt, {})
    await expect(sent).resolves.toBe(true)
  })

  it('does not restore a draft that already reached the transcript when the reply is lost', async () => {
    const { store, sock, reply } = await setup()
    const tab = store.openSession({ session: 'h12' })!
    await reply(Methods.SessionSubscribe, snapshot('h12', 1, []))
    void store.send(tab.id, 'once')
    await flush()
    sock().event('session.patch', { session: 'h12', revision: 2, items: { start: 0, items: [{ id: 'u1', role: 'user', text: 'once' }] } })
    await flush()
    sock().drop()
    await flush(10)
    const t = store.getTab(tab.id)!
    expect(t.draft).toBe('')
    expect(t.sending).toBe(false)
  })

  it('keeps one tab per session', async () => {
    const { store, reply } = await setup()
    const a = store.openSession({ session: 'h9' })!
    await reply(Methods.SessionSubscribe, snapshot('h9', 1, []))
    const b = store.openSession({ session: 'h9' })!
    expect(b.id).toBe(a.id)
  })
})

const URL = 'ws://127.0.0.1:8765/ws'
const unsubscribed = (sock: FakeSocket) => sock.sent.filter((f) => f.method === Methods.SessionUnsubscribe).map((f) => (f.params as { session: string }).session)

/** view loads a saved, idle session and views it. */
async function view(env: Awaited<ReturnType<typeof setup>>, handle: string, over: Record<string, unknown> = {}) {
  const tab = env.store.openSession({ session: handle })!
  await env.reply(Methods.SessionSubscribe, snapshot(handle, 1, items('x'), { file: '/s/' + handle + '.jsonl', ...over }))
  return env.store.getTab(tab.id)!
}

describe('background subscriptions (no tabs to close)', () => {
  it('releases an idle session IDLE_KEEP_MS after it was left, keeps its draft, and reloads it when viewed again', async () => {
    const env = await setup()
    const { store, sock } = env
    const tab = await view(env, 'h20')
    store.setDraft(tab.id, 'half written')
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    store.newDraft()
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS - 10_000)
    expect(unsubscribed(sock())).toEqual([])
    await vi.advanceTimersByTimeAsync(20_000)
    expect(unsubscribed(sock())).toEqual(['h20'])
    const parked = store.getTab(tab.id)!
    expect(parked.phase).toBe('parked')
    expect(parked.session).toBe('')
    expect(parked.draft).toBe('half written')
    store.activate(tab.id)
    await flush()
    expect(sock().request(Methods.SessionOpen)!.params).toEqual({ file: '/s/h20.jsonl' })
    expect(sock().methods()).not.toContain(Methods.SessionClose)
  })

  it('keeps running and waiting sessions; the idle clock starts when the run ends', async () => {
    const env = await setup()
    const { store, sock } = env
    const run = await view(env, 'h21', { busy: true, working: { active: true, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 } })
    const ask = await view(env, 'h22', { dialogs: [{ id: 'd1', method: 'confirm', title: 'Sure?' }] })
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    store.newDraft()
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS * 3)
    expect(unsubscribed(sock())).toEqual([])
    // The run ends while viewed elsewhere: marked unread, then kept IDLE_KEEP_MS more.
    sock().event('session.patch', { session: 'h21', revision: 2, meta: { busy: false, working: { active: false, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 } } })
    await flush()
    expect(store.getTab(run.id)!.unread).toBe(true)
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS - 10_000)
    expect(unsubscribed(sock())).toEqual([])
    await vi.advanceTimersByTimeAsync(20_000)
    expect(unsubscribed(sock())).toEqual(['h21'])
    expect(store.getTab(ask.id)!.phase).toBe('ready')
    expect(store.getTab(run.id)!.unread).toBe(true) // still marked until viewed
    store.activate(run.id)
    expect(store.getTab(run.id)!.unread).toBe(false)
  })

  it('marks a session that starts waiting for an answer while viewed elsewhere', async () => {
    const env = await setup()
    const { store, sock } = env
    const tab = await view(env, 'h23')
    store.newDraft()
    sock().event('session.patch', { session: 'h23', revision: 2, meta: { dialogs: [{ id: 'd1', method: 'confirm', title: 'Sure?' }] } })
    await flush()
    expect(store.getTab(tab.id)!.unread).toBe(true)
  })

  it('viewing a session again before IDLE_KEEP_MS keeps it subscribed', async () => {
    const env = await setup()
    const { store, sock } = env
    const tab = await view(env, 'h24')
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    store.newDraft()
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS - 60_000)
    store.activate(tab.id)
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS * 2)
    expect(unsubscribed(sock())).toEqual([])
    expect(store.getTab(tab.id)!.phase).toBe('ready')
  })

  it('keeps at most MAX_BACKGROUND loaded sessions: the idle one left longest ago goes first', async () => {
    const env = await setup()
    const { store, sock } = env
    const run = await view(env, 'h-run', { busy: true })
    const handles: string[] = []
    for (let i = 0; i < store.MAX_BACKGROUND + 1; i++) {
      handles.push('h-' + i)
      await view(env, 'h-' + i)
      await new Promise((r) => setTimeout(r, 2)) // distinct leave times
    }
    await flush(10)
    // MAX_BACKGROUND idle ones and the running one are left behind: the idle one left first goes; the running one stays.
    expect(unsubscribed(sock())).toEqual(handles.slice(0, 1))
    expect(store.getTab(run.id)!.phase).toBe('ready')
    expect(sock().methods()).not.toContain(Methods.SessionClose)
  })

  it('stops checking while disconnected', async () => {
    const env = await setup()
    const { store, sock } = env
    await view(env, 'h25')
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    store.newDraft()
    const first = sock()
    first.drop()
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS * 2)
    expect(unsubscribed(first)).toEqual([])
  })

  it('deleting the viewed session shows the New session; nothing is ever closed', async () => {
    const env = await setup()
    const { store, sock } = env
    const tab = await view(env, 'h26')
    store.setDraft(tab.id, 'gone with it')
    store.forgetSession({ file: '/s/h26.jsonl' })
    expect(store.getTab(tab.id)).toBeUndefined()
    expect(store.isDraft(store.activeTab.value)).toBe(true)
    expect(sock().methods()).not.toContain(Methods.SessionClose)
  })

  it('has one New session per project that keeps its text, and a clean one after the first send', async () => {
    const env = await setup()
    const { store, reply } = env
    const draft = store.activeTab.value!
    store.setDraft(draft.id, 'plan')
    await view(env, 'h27')
    expect(store.newDraft().id).toBe(draft.id)
    expect(store.activeTab.value!.draft).toBe('plan')
    const sent = store.send(draft.id, 'plan')
    await flush()
    await reply(Methods.SessionNew, { session: { session: 'h28', cwd: '/home/u/proj' } })
    await reply(Methods.SessionSubscribe, snapshot('h28', 1, []))
    await reply(Methods.SessionPrompt, {})
    await sent
    const fresh = store.newDraft()
    expect(fresh.id).not.toBe(draft.id)
    expect(fresh.draft).toBe('')
    expect(store.sessions.tabs.filter((t) => store.isDraft(t))).toHaveLength(1)
  })
})

describe('the Active list (memory only)', () => {
  it('lists each viewed or created session once, in joining order; New session drafts are not listed', async () => {
    const env = await setup()
    const { store, reply } = env
    const draft = store.activeTab.value!
    expect(store.activeTabs.value).toEqual([])
    const a = await view(env, 'h40')
    const b = await view(env, 'h41')
    store.openSession({ session: 'h40' }) // viewed again: not moved, not repeated
    store.newDraft()
    expect(store.activeTabs.value.map((t) => t.id)).toEqual([a.id, b.id])
    // The New session joins with its first send.
    const sent = store.send(draft.id, 'hello')
    await flush()
    await reply(Methods.SessionNew, { session: { session: 'h42', cwd: '/home/u/proj' } })
    expect(store.activeTabs.value.map((t) => t.id)).toEqual([a.id, b.id, draft.id])
    await reply(Methods.SessionSubscribe, snapshot('h42', 1, []))
    await reply(Methods.SessionPrompt, {})
    await sent
    expect(store.activeTabs.value.map((t) => t.session)).toEqual(['h40', 'h41', 'h42'])
  })

  it('closing unsubscribes only, keeps the draft by file, and shows the next, the previous, then New session', async () => {
    const env = await setup()
    const { store, sock } = env
    const a = await view(env, 'h43')
    const b = await view(env, 'h44')
    const c = await view(env, 'h45')
    store.setDraft(b.id, 'keep me')
    store.activate(b.id)
    store.closeSession(b.id)
    expect(store.activeTab.value!.id).toBe(c.id) // the next one
    expect(store.getTab(b.id)).toBeUndefined()
    expect(unsubscribed(sock())).toEqual(['h44'])
    store.closeSession(c.id)
    expect(store.activeTab.value!.id).toBe(a.id) // no next: the previous one
    store.closeSession(a.id)
    expect(store.isDraft(store.activeTab.value)).toBe(true) // the list is empty
    expect(store.activeTabs.value).toEqual([])
    expect(unsubscribed(sock())).toEqual(['h44', 'h45', 'h43'])
    expect(sock().methods()).not.toContain(Methods.SessionClose)
    // Closing a background one leaves the viewed session alone.
    const d = await view(env, 'h46')
    const e = await view(env, 'h47')
    store.closeSession(d.id)
    expect(store.activeTab.value!.id).toBe(e.id)
    // The draft of a closed session comes back when it is viewed again.
    const again = store.openSession({ file: '/s/h44.jsonl' })!
    expect(again.draft).toBe('keep me')
  })

  it('a session released in the background stays on the list until closed', async () => {
    const env = await setup()
    const { store, sock } = env
    const tab = await view(env, 'h48')
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'Date'] })
    store.newDraft()
    await vi.advanceTimersByTimeAsync(store.IDLE_KEEP_MS + 10_000)
    expect(unsubscribed(sock())).toEqual(['h48'])
    expect(store.getTab(tab.id)!.phase).toBe('parked')
    expect(store.activeTabs.value.map((t) => t.id)).toEqual([tab.id])
    store.closeSession(tab.id)
    expect(store.activeTabs.value).toEqual([])
    expect(unsubscribed(sock())).toEqual(['h48']) // nothing more to release
  })
})

describe('saved views and drafts', () => {
  it('a reload starts on the New session with an empty Active list, and brings back drafts by session and by project', async () => {
    const env = await setup()
    const { store } = env
    const a = await view(env, 'h30')
    store.setDraft(a.id, 'for h30')
    store.newDraft()
    store.setDraft(store.activeTab.value!.id, 'for the project')
    const b = await view(env, 'h31')
    store.setDraft(b.id, 'for h31')
    expect(store.activeTabs.value.map((t) => t.id)).toEqual([a.id, b.id])
    await new Promise((r) => setTimeout(r, 300)) // saved after 250 ms
    // Reload: a new page on the same daemon (same pid and start time).
    const env2 = await setup({}, true)
    await flush(10)
    expect(env2.store.activeTabs.value).toEqual([]) // memory only
    const viewed = env2.store.activeTab.value!
    expect(env2.store.isDraft(viewed)).toBe(true)
    expect(viewed.draft).toBe('for the project')
    expect(env2.store.sessions.tabs).toHaveLength(1) // nothing else is loaded
    expect(env2.sock().methods()).not.toContain(Methods.SessionOpen)
    expect(env2.store.openSession({ file: '/s/h31.jsonl' })!.draft).toBe('for h31')
    expect(env2.store.openSession({ file: '/s/h30.jsonl' })!.draft).toBe('for h30')
  })

  it('migrates the saved tabs of the previous version without errors', async () => {
    localStorage.clear()
    sessionStorage.clear()
    localStorage.setItem(
      storageKey('daemon', URL, 'tabs'),
      JSON.stringify({
        daemon: { pid: 100, startedAt: 1000 },
        active: 1,
        tabs: [
          { session: '', file: '/s/old.jsonl', cwd: '/home/u/proj', draft: 'old draft' },
          { session: '', file: '', cwd: '/home/u/proj', draft: 'old new-session text' },
          { session: 'gone', file: '', cwd: '/home/u/proj', draft: 'unsaved: dropped' },
          'junk',
          { session: 7, file: null, draft: 3 },
        ],
      }),
    )
    const env = await setup({}, true)
    await flush(10)
    const { store } = env
    expect(store.isDraft(store.activeTab.value)).toBe(true)
    expect(store.activeTab.value!.draft).toBe('old new-session text')
    expect(store.openSession({ file: '/s/old.jsonl' })!.draft).toBe('old draft')
    expect(localStorage.getItem(storageKey('daemon', URL, 'tabs'))).toBe('null')
    expect(JSON.stringify(store.sessions.tabs)).not.toContain('unsaved: dropped')
  })
})
