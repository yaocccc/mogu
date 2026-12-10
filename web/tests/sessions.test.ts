import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Methods } from '@/protocol/types'
import type { Frame } from '@/protocol/types'
import { FakeSocket, flush, info, items, snapshot } from './helpers'

// Fresh store modules per test: the stores are page singletons.
async function setup(over: Record<string, unknown> = {}) {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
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
  const ready = connection.connect({ url: 'ws://127.0.0.1:8765/ws', token: 'tok', remember: false })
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

  it('after a daemon restart reopens saved sessions by file and keeps unsaved ones as drafts', async () => {
    const { store, sock, reply, sockets, ui } = await setup()
    const saved = store.openSession({ session: 'h5' })!
    await reply(Methods.SessionSubscribe, snapshot('h5', 1, items('a'), { file: '/s/one.jsonl' }))
    expect(store.getTab(saved.id)!.file).toBe('/s/one.jsonl')
    const fresh = store.openSession({ session: 'h6' })!
    await reply(Methods.SessionSubscribe, snapshot('h6', 1, []))
    sock().drop()
    await flush()
    await new Promise((r) => setTimeout(r, 300))
    const s2 = sockets[sockets.length - 1]
    s2.open()
    s2.reply(s2.request(Methods.DaemonInfo)!.id!, info({ pid: 200, startedAt: 2000 }))
    await flush(10)
    expect(s2.request(Methods.SessionOpen)!.params).toEqual({ file: '/s/one.jsonl' })
    expect(store.getTab(fresh.id)!.session).toBe('')
    expect(store.isDraft(store.getTab(fresh.id))).toBe(true)
    expect(ui.ui.toasts.some((t) => /restarted|重启/.test(t.text))).toBe(true)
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

  it('closing a tab unsubscribes and never closes the session', async () => {
    const { store, sock, reply } = await setup()
    const tab = store.openSession({ session: 'h8' })!
    await reply(Methods.SessionSubscribe, snapshot('h8', 1, []))
    store.closeTab(tab.id)
    expect(sock().methods()).toContain(Methods.SessionUnsubscribe)
    expect(sock().methods()).not.toContain(Methods.SessionClose)
    expect(store.sessions.tabs.length).toBe(1) // a fresh draft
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
