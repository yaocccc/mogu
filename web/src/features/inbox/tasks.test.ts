import { expect, it } from 'vitest'
import { bootTestPage, flush, info, installTestPage, snapshot, startTestDaemon, type FakeSocket } from '../../../tests/helpers'
import { Events, Methods, type InboxItem } from '@/protocol/types'
import { live } from '../../../tests/sidebar-helpers'

it('includes overflow work, prioritizes dialogs over work and unread, and excludes hidden sessions', async () => {
  const rows = Array.from({ length: 10 }, (_, i) => live(`s${i}`, `f${i}`, 'working', { modified: i }))
  const { sessions: { sessions } } = await bootTestPage({}, { live: rows })
  const { tasks, attentionCount } = await import('./tasks')
  expect(sessions.tabs.some(tab => tab.summary)).toBe(true)
  const tabs = sessions.tabs.filter(tab => tab.session)
  const [waiting, hidden, working] = tabs
  waiting.snapshot = snapshot(waiting.session, 1, [], {
    status: 'working', busy: true, projectCwd: '/team/repo', cwd: '/worktrees/search',
    dialogs: [{ id: 'd', method: 'confirm', title: 'Approve\nchange?', created: 1 }],
  })
  hidden.snapshot = snapshot(hidden.session, 1, [], { hidden: true, status: 'working' })
  waiting.unread = working.unread = true
  expect(tasks.value).toHaveLength(9)
  expect(tasks.value[0]).toMatchObject({ kind: 'waiting', project: 'repo/search', summary: 'Approve change?' })
  expect(tasks.value.slice(1).every(task => task.kind === 'working')).toBe(true)
  expect(attentionCount.value).toBe(1)

  working.snapshot = snapshot(working.session, 2, [], { status: 'error', error: 'Request\nfailed' })
  expect(tasks.value[1]).toMatchObject({ kind: 'error', summary: 'Request failed' })
  expect(attentionCount.value).toBe(2)
})

it('keeps fallback rows stable for text-only patches', async () => {
  const env = await bootTestPage({}, { live: [live('s', '/file', 'working', { logicalId: 'a' })] })
  await env.reply(Methods.SessionSubscribe, snapshot('s', 1, [{ id: 'text', role: 'assistant', text: 'Hello' }],
    { logicalId: 'a', status: 'working', busy: true }))
  const { tasks } = await import('./tasks')
  const before = tasks.value
  expect(before).toHaveLength(1)
  env.sock().event(Events.SessionPatch, { session: 's', revision: 2, deltas: [{ id: 'text', index: 0, text: '!' }] })
  await flush()
  expect(env.sessions.tabBySession('s')!.snapshot?.items[0].text).toBe('Hello!')
  expect(tasks.value).toBe(before)
})

it('keeps daemon identities distinct and only trusts online work, retaining unread updates', async () => {
  const { daemonStore: { daemon } } = await bootTestPage()
  const { activeHosts } = await import('@/stores/active')
  const { tasks, attentionCount } = await import('./tasks')
  const row = { session: 'same', file: 'f', cwd: '/p', title: 'Shared', status: 'working' as const, unread: false }
  for (const id of ['a', 'b']) {
    activeHosts.set(id, { url: `ws://${id}/ws`, status: 'online', working: 1, waiting: 0,
      list: { info: daemon.info!, projects: [], viewed: '', rows: [{ ...row, at: id === 'a' ? 1 : 2 }] } })
  }
  expect(tasks.value.map(task => task.at)).toEqual([2, 1])
  expect(new Set(tasks.value.map(task => task.key)).size).toBe(2)
  expect(new Set(tasks.value.map(task => task.host)).size).toBe(2)
  const a = activeHosts.get('a')!
  activeHosts.set('a', { ...a, status: 'offline' })
  expect(tasks.value).toHaveLength(1)
  activeHosts.set('a', { ...a, list: { ...a.list!, rows: [{ ...row, status: 'idle', unread: true }] } })
  expect(tasks.value.map(task => task.kind)).toEqual(['unread', 'working'])
  expect(attentionCount.value).toBe(1)
})

// sessions.live is a complete projection, not a reason to open hidden or
// cold sessions or manufacture a result from the resident transcript.
const row = (logicalId: string, kind: string, at: number): InboxItem => ({
  logicalId, title: logicalId, kind, at, cwd: '/p', version: 'v1',
})
const feed = (...items: InboxItem[]) => ({ sessions: [], inbox: { items } })

it('accepts the first push over the initial RPC; empty snapshots replace all tasks', async () => {
  const env = await bootTestPage({}, { live: null })
  const { tasks, attentionCount } = await import('./tasks')
  const s = env.sock()
  const list = [
    row('build', 'working', 95), row('first', 'waiting', 50), row('second', 'waiting', 75),
    row('recent', 'unread', 80), row('error', 'error', 25), row('past', 'unread', 4),
    { ...row('test', 'working', 2), summary: 'streaming text' },
  ]
  s.event(Events.SessionsLive, feed(...list, list[1]))
  await env.reply(Methods.SessionsLive, feed())
  expect(tasks.value.map(t => t.title)).toEqual(['first', 'second', 'error', 'recent', 'past', 'build', 'test'])
  expect(tasks.value.find(t => t.title === 'test')!.summary).toBeFalsy()
  expect(attentionCount.value).toBe(5)
  expect(s.request(Methods.SessionSubscribe)).toBeUndefined()
  expect(s.request(Methods.InboxMark)).toBeUndefined()
  const unchanged = tasks.value
  s.event(Events.SessionsLive, feed(...list, list[1]))
  await flush()
  expect(tasks.value).toBe(unchanged)
  s.event(Events.SessionsLive, feed())
  await flush()
  expect(tasks.value).toEqual([])
})

it('rejects opening a stale handle-only row after the daemon process changes', async () => {
  const env = await bootTestPage()
  const { tasks } = await import('./tasks')
  const s = env.sock()
  const item = { ...row('', 'working', 45), session: 'h1', title: 'before' }
  s.event(Events.SessionsLive, feed(item))
  const stale = tasks.value[0]
  env.daemonStore.daemon.info = { ...env.daemonStore.daemon.info!, startedAt: 1001 }
  s.event(Events.SessionsLive, feed({ ...item, title: 'different session' }))
  stale.open()
  expect(s.request(Methods.SessionSubscribe)).toBeUndefined()
  expect(env.sessions.activeTab.value).toBeNull()
  tasks.value[0].open()
  expect(s.request(Methods.SessionSubscribe)?.params).toMatchObject({ session: 'h1' })
})

it('marks a visible result once, not waiting or merely subscribed tasks, including new results after a conflict', async () => {
  const env = await bootTestPage()
  const { tasks } = await import('./tasks')
  const s = env.sock()
  const ready = { ...row('one', 'unread', 450), session: 'h1' }
  s.event(Events.SessionsLive, feed(ready))
  await flush()
  expect(s.request(Methods.InboxMark)).toBeUndefined()
  tasks.value[0].open()
  await flush()
  expect(s.request(Methods.InboxMark)).toBeUndefined()
  await env.reply(Methods.SessionSubscribe, snapshot('h1', 1, [], { logicalId: 'one' }))
  expect(env.sessions.activeTab.value?.logicalId).toBe('one')
  expect(s.request(Methods.InboxMark)?.params).toEqual({ logicalId: 'one', version: 'v1', read: true })
  await env.fail(Methods.InboxMark, 'conflict')
  s.event(Events.SessionsLive, feed(ready))
  await flush()
  s.event(Events.SessionsLive, feed({ ...ready, kind: 'waiting', version: undefined }))
  await flush()
  expect(s.methods().filter(m => m === Methods.InboxMark)).toHaveLength(1)
  s.event(Events.SessionsLive, feed({ ...ready, at: 456, version: 'v2' }))
  await flush()
  expect(s.request(Methods.InboxMark)?.params).toMatchObject({ version: 'v2' })
  expect(s.methods().filter(m => m === Methods.InboxMark)).toHaveLength(2)
  // Another client explicitly returns the same result to the queue. Do not
  // immediately consume it again just because it has a new CAS version.
  s.event(Events.SessionsLive, feed())
  await flush()
  s.event(Events.SessionsLive, feed({ ...ready, at: 456, version: 'v3' }))
  await flush()
  expect(s.methods().filter(m => m === Methods.InboxMark)).toHaveLength(2)
  env.sessions.showHome()
  await flush()
  tasks.value[0].open()
  await flush()
  expect(s.request(Methods.InboxMark)?.params).toMatchObject({ version: 'v3' })
})

it('resolves authoritative rows for overflow, retains them offline and never revives an old assistant answer', async () => {
  const liveRows = Array.from({ length: 12 }, (_, i) => live('s' + i, 'f' + i, 'working', {
    logicalId: 'task' + i, title: 'work ' + i,
  }))
  const env = await bootTestPage({}, { live: liveRows })
  const { tasks, attentionCount } = await import('./tasks')
  const s = env.sock()
  const tab = env.sessions.sessions.tabs.find(t => t.summary)!
  const warm = env.sessions.sessions.tabs.find(t => t.session)!
  warm.snapshot = snapshot(warm.session, 1, [{ id: 'old', role: 'assistant', text: 'Previous turn' }], { status: 'idle' })
  const before = s.methods().filter(m => m === Methods.SessionSubscribe).length
  const rows = [row(tab.logicalId!, 'waiting', 9), row(warm.logicalId!, 'unread', 8)]
  const payload = { sessions: liveRows, inbox: { items: rows } }
  s.event(Events.SessionsLive, payload)
  await flush()
  expect(tasks.value.map(t => t.logicalId)).toEqual([tab.logicalId, warm.logicalId])
  expect(tasks.value[1].summary).toBeFalsy()
  expect(attentionCount.value).toBe(2)
  expect(warm.unread).toBe(true)
  s.event(Events.SessionsLive, { ...payload, inbox: { items: [rows[0]] } })
  await flush()
  expect(warm.unread).toBe(false)
  expect(s.methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(before)
  s.drop()
  await flush()
  expect(tasks.value).toMatchObject([{ offline: true, kind: 'waiting' }])
  env.connection.disconnect()
})

it.each([true, false])('does not auto-acknowledge a restored chat (initial result present: %s)', async present => {
  const env = await installTestPage()
  const { prefKey } = await import('@/stores/prefs')
  const { tasks } = await import('./tasks')
  const viewed = 'restored'
  const key = prefKey('views:v3', 'daemon', 'ws://127.0.0.1:8765/ws')
  localStorage.setItem(key, JSON.stringify({
    v: 3, viewed, drafts: {}, logicalTabs: [{ logicalId: viewed, cwd: '/p' }],
  }))
  await startTestDaemon(env.connection, env.sock)
  const s = env.sock()
  const result = row(viewed, 'error', 5)
  s.reply(s.request(Methods.SessionsLive)!.id!, present ? feed(result) : feed())
  const meta = { logicalId: viewed, session: 'h1' }
  s.reply(s.request(Methods.SessionOpen)!.id!, { session: meta })
  await flush()
  s.reply(s.request(Methods.SessionSubscribe)!.id!, snapshot('h1', 1, [], meta))
  await flush()
  expect(env.sessions.activeTab.value?.phase).toBe('ready')
  if (!present) {
    s.event(Events.SessionsLive, feed(result))
    await flush()
  }
  expect(s.request(Methods.InboxMark)).toBeUndefined()
  env.sessions.showHome()
  await flush()
  tasks.value[0].open()
  await flush()
  expect(s.request(Methods.InboxMark)?.params).toEqual({ logicalId: viewed, version: 'v1', read: true })
})

async function greet(s: FakeSocket, hostname: string) {
  s.open()
  s.reply(s.request(Methods.DaemonInfo)!.id!, info({ hostname, startedAt: 11 }))
  await flush(10)
}

it('uses the authenticated observer for marks, opens a cold guest explicitly and retains the offline feed', async () => {
  const env = await installTestPage()
  const d = await import('@/stores/daemons')
  d.installDaemonsStore()
  d.loadDaemons()
  const { tasks, markTask, hosts } = await import('./tasks')
  const [a, b] = [1, 2].map(i => d.addPairedDaemon({
    url: 'ws://127.0.0.1:876' + i + '/ws', credential: 'mogu_dev_' + String(i).repeat(32), deviceId: String(i),
  }))
  const result = row('shared', 'unread', 50)
  async function visit(host: typeof a) {
    const done = d.switchTo(host.id)
    const socket = env.sock()
    await greet(socket, host.id)
    socket.reply(socket.request(Methods.SessionsLive)!.id!, feed(result))
    await done
    await flush()
    return socket
  }
  try {
    await visit(a)
    const front = await visit(b)
    const observer = env.sockets.at(-2)!
    await greet(observer, 'first')
    observer.event(Events.SessionsLive, feed({ ...result, version: 'v2' }))
    observer.reply(observer.request(Methods.SessionsLive)!.id!, feed())
    await flush()
    expect(hosts.value).toHaveLength(2)
    expect(new Set(tasks.value.map(t => t.key)).size).toBe(2)
    const task = tasks.value.find(t => t.hostId === a.id)!
    const marked = markTask(task, true)
    expect(observer.request(Methods.InboxMark)?.params).toEqual({ logicalId: 'shared', version: 'v2', read: true })
    observer.event(Events.SessionsLive, feed())
    observer.reply(observer.request(Methods.InboxMark)!.id!, { ...result, version: 'v3', read: true })
    const undo = await marked
    expect(undo.version).toBe('v3')
    expect(tasks.value.map(t => t.hostId)).toEqual([b.id])
    const restored = markTask(undo, false)
    expect(observer.request(Methods.InboxMark)?.params).toEqual({ logicalId: 'shared', version: 'v3', read: false })
    observer.reply(observer.request(Methods.InboxMark)!.id!, { ...result, version: 'v4' })
    observer.event(Events.SessionsLive, feed({ ...result, version: 'v4' }))
    await restored
    expect(front.request(Methods.InboxMark)).toBeUndefined()
    expect(d.chatId()).toBe(b.id)
    const current = tasks.value.find(t => t.hostId === a.id)!
    const bad = markTask(current, true)
    observer.fail(observer.request(Methods.InboxMark)!.id!, 'conflict')
    await expect(bad).rejects.toMatchObject({ code: 'conflict' })
    current.open()
    const guest = env.sock()
    await greet(guest, 'first')
    expect(d.chatId()).toBe(a.id)
    expect(d.daemons.current).toBe(b.id)
    expect(guest.request(Methods.SessionOpen)?.params).toMatchObject({ logicalId: 'shared' })
    const opened = { logicalId: 'shared', session: 'guest', cwd: '/p' }
    guest.reply(guest.request(Methods.SessionsLive)!.id!, feed({ ...result, version: 'v4' }))
    guest.reply(guest.request(Methods.SessionOpen)!.id!, { session: opened })
    await flush()
    guest.reply(guest.request(Methods.SessionSubscribe)!.id!, snapshot('guest', 1, [], opened))
    await flush()
    expect(guest.request(Methods.InboxMark)?.params).toEqual({ logicalId: 'shared', version: 'v4', read: true })
    const pinned = env.sock()
    await greet(pinned, 'second')
    pinned.reply(pinned.request(Methods.SessionsLive)!.id!, feed(row('run', 'working', 41)))
    await flush()
    pinned.drop()
    await flush()
    expect(tasks.value.find(t => t.hostId === b.id)).toMatchObject({ offline: true, kind: 'working', title: 'run' })
    d.disconnectDaemon()
    expect(hosts.value).toEqual([])
    expect(tasks.value).toEqual([])
  } finally {
    d.disconnectDaemon()
  }
})
