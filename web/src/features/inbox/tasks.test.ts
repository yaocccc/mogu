import { expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { bootTestPage, flush, info, installTestPage, type FakeSocket } from '../../../tests/helpers'
import { live } from '../../../tests/sidebar-helpers'
import { Events, Methods, type InboxItem } from '@/protocol/types'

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
  s.event(Events.SessionsLive, { sessions: [] })
  await flush()
  expect(tasks.value).toBe(unchanged)
  s.event(Events.SessionsLive, feed(...list.map(({ kind, ...i }) => ({ kind, ...i })), list[1]))
  expect(tasks.value).toBe(unchanged)
  s.event(Events.SessionsLive, feed(...list.map(i => i.logicalId === 'recent' ? { ...i, manual: true } : i), list[1]))
  expect(tasks.value.find(t => t.logicalId === 'recent')?.manual).toBe(true)
  s.event(Events.SessionsLive, feed())
  await flush()
  expect(tasks.value).toEqual([])
})

it('does not carry a read or an undo across connections even if a version is reused', async () => {
  const env = await bootTestPage()
  const { tasks, markTask, markUnread, canMarkUnread } = await import('./tasks')
  env.sock().event(Events.SessionsLive, initial)
  const task = tasks.value[0]
  const done = markTask(task)
  await env.reply(Methods.InboxMark, {})
  await done
  expect(canMarkUnread.value).toBe(true)
  env.sock().drop()
  env.connection.retryNow()
  env.sock().open()
  await env.reply(Methods.DaemonInfo, info())
  await env.reply(Methods.SessionsLive, initial)
  expect(canMarkUnread.value).toBe(false)
  await markUnread()
  await expect(markTask(task)).rejects.toThrow()
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
})

it('opens the same logical task even if its handle changes before the click is handled', async () => {
  const env = await bootTestPage()
  const { tasks } = await import('./tasks')
  const s = env.sock()
  s.event(Events.SessionsLive, feed({ ...row('build', 'working', 1), session: 'old' }))
  const selected = tasks.value[0]
  s.event(Events.SessionsLive, feed(row('build', 'unread', 2)))
  selected.open()
  expect(s.request(Methods.SessionSubscribe)).toBeUndefined()
  expect(s.request(Methods.SessionOpen)?.params).toEqual({ logicalId: 'build' })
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

async function greet(s: FakeSocket, hostname: string) {
  s.open()
  s.reply(s.request(Methods.DaemonInfo)!.id!, info({ hostname, startedAt: 11 }))
  await flush(10)
}

const pushed = { sessions: [{ session: 'new', status: 'working' }] }
const initial = feed(row('initial', 'unread', 1))

it.each([false, true])('merges foreground live fields independently (empty inbox pushed: %s)', async empty => {
  const env = await bootTestPage({}, { live: null })
  const { tasks } = await import('./tasks')
  if (empty) env.sock().event(Events.SessionsLive, feed())
  env.sock().event(Events.SessionsLive, pushed)
  await env.reply(Methods.SessionsLive, initial)
  expect(env.daemonStore.daemon.live).toEqual(pushed.sessions)
  expect(tasks.value.map(t => t.title)).toEqual(empty ? [] : ['initial'])
})

it.each([false, true])('merges parked live fields independently (empty inbox pushed: %s)', async empty => {
  const { env, d, a, b, visit } = await pairedHosts()
  const { tasks } = await import('./tasks')
  const { activeHosts } = await import('@/stores/active')
  try {
    await visit(a)
    await visit(b)
    const observer = env.sockets.at(-2)!
    await greet(observer, a.id)
    if (empty) observer.event(Events.SessionsLive, feed())
    observer.event(Events.SessionsLive, pushed)
    observer.reply(observer.request(Methods.SessionsLive)!.id!, initial)
    await flush()
    expect(activeHosts.get(a.id)!.working).toBe(1)
    expect(tasks.value.map(t => t.title)).toEqual(empty ? [] : ['initial'])
  } finally {
    d.disconnectDaemon()
  }
})

async function pairedHosts() {
  const env = await installTestPage()
  const d = await import('@/stores/daemons')
  d.installDaemonsStore()
  d.loadDaemons()
  const [a, b] = [1, 2].map(i => d.addPairedDaemon({
    url: 'ws://127.0.0.1:876' + i + '/ws', credential: 'mogu_dev_' + String(i).repeat(32), deviceId: String(i),
  }))
  async function visit(host: typeof a, ...items: InboxItem[]) {
    const done = d.switchTo(host.id)
    const socket = env.sock()
    await greet(socket, host.id)
    socket.reply(socket.request(Methods.SessionsLive)!.id!, feed(...items))
    await done
    await flush()
    return socket
  }
  return { env, d, a, b, visit }
}

it('uses addresses only for colliding Build labels in the sidebar and Inbox, retaining host IDs', async () => {
  const { env, d, a, b, visit } = await pairedHosts()
  const { hosts } = await import('./tasks')
  const run = live('h', '/p/log', 'working', { logicalId: 'job', name: 'Job' })
  try {
    await visit(a)
    const front = await visit(b)
    const observer = env.sockets.at(-2)!
    await greet(observer, a.id)
    observer.reply(observer.request(Methods.SessionsLive)!.id!, { sessions: [run] })
    front.event(Events.SessionsLive, { sessions: [run] })
    for (const { id, url } of [a, b]) d.updateProfile(id, { url, name: 'Build' })
    await flush()
    const sidebar = mount((await import('@/features/sidebar/Sidebar.vue')).default)
    try {
      const labels = () => sidebar.findAll('[data-testid="row-daemon"]').map(el => el.text()).sort()
      expect(labels()).toEqual(['127.0.0.1:8761', '127.0.0.1:8762'])
      expect(hosts.value.map(h => [h.id, h.label])).toEqual([[a.id, 'Build (127.0.0.1:8761)'], [b.id, 'Build (127.0.0.1:8762)']])
      d.updateProfile(b.id, { url: b.url, name: 'Test' })
      await flush()
      expect(labels()).toEqual(['Build', 'Test'])
      expect(hosts.value.map(h => h.label)).toEqual(['Build', 'Test'])
    } finally {
      sidebar.unmount()
    }
  } finally {
    d.disconnectDaemon()
  }
})

it.each([false, true])('opens the clicked guest task once after completion during connect (marked read: %s)', async mark => {
  const { env, d, a, b, visit } = await pairedHosts()
  const inbox = (await import('./Inbox.vue')).default
  const running = { ...row('build', 'working', 10), session: 'old' }
  const result = { ...row('build', 'unread', 20), session: 'new', version: 'v2', title: 'Finished', summary: 'Done' }
  try {
    await visit(b)
    const front = await visit(a)
    const observer = env.sockets.at(-2)!
    await greet(observer, b.id)
    observer.reply(observer.request(Methods.SessionsLive)!.id!, feed(running))
    await flush()
    const app = mount(inbox)
    try {
      await app.get('[data-testid="inbox-task"][data-kind="working"]').trigger('click')
      const guest = env.sock()
      observer.event(Events.SessionsLive, feed(result))
      await flush()
      expect(app.get('[data-kind="unread"]').text()).toContain('Finished')
      if (mark) {
        await app.get('[data-testid="inbox-mark"]').trigger('click')
        observer.event(Events.SessionsLive, feed())
        observer.reply(observer.request(Methods.InboxMark)!.id!, {})
        await flush()
        expect(app.find('[data-testid="inbox-task"]').exists()).toBe(false)
      }
      await greet(guest, b.id)
      expect(d.chatId()).toBe(b.id)
      expect(d.daemons.current).toBe(a.id)
      expect(front.request(Methods.SessionOpen)).toBeUndefined()
      expect(guest.request(Methods.SessionSubscribe)).toBeUndefined()
      guest.reply(guest.request(Methods.SessionsLive)!.id!, mark ? feed() : feed(result))
      guest.reply(guest.request(Methods.SessionOpen)!.id!, { session: { logicalId: 'build', session: 'opened', cwd: '/p' } })
      await flush()
      expect(guest.request(Methods.SessionSubscribe)?.params).toMatchObject({ session: 'opened' })
      expect(guest.sent.filter(f => f.method === Methods.SessionOpen).map(f => f.params)).toEqual([{ logicalId: 'build' }])
    } finally {
      app.unmount()
    }
  } finally {
    d.disconnectDaemon()
  }
})

it('uses the authenticated observer for marks, opens a cold guest explicitly and retains the offline feed', async () => {
  const { env, d, a, b, visit } = await pairedHosts()
  const { tasks, markTask, markUnread, hosts } = await import('./tasks')
  const result = row('shared', 'unread', 50)
  try {
    await visit(a, result)
    const saved = env.sessions.openSession({ logicalId: 'shared', cwd: '/p' })!
    env.sessions.setDraft(saved.id, 'guest draft')
    const front = await visit(b, result)
    const local = env.sessions.newDraft()
    env.sessions.setDraft(local.id, 'workspace draft')
    const observer = env.sockets.at(-2)!
    await greet(observer, 'first')
    observer.event(Events.SessionsLive, feed({ ...result, version: 'v2' }))
    observer.reply(observer.request(Methods.SessionsLive)!.id!, feed())
    await flush()
    expect(hosts.value).toHaveLength(2)
    for (const { id, url } of [a, b]) d.updateProfile(id, { url, name: 'Shared' })
    expect(new Set(hosts.value.map(h => h.label)).size).toBe(2)
    expect(new Set(tasks.value.map(t => t.host)).size).toBe(2)
    expect(new Set(tasks.value.map(t => t.key)).size).toBe(2)
    const { activeHosts } = await import('@/stores/active')
    activeHosts.get(a.id)!.list!.skew = 100
    env.daemonStore.daemon.skew = 0
    expect(tasks.value.map(t => [t.hostId, t.at])).toEqual([[b.id, 50], [a.id, -50]])
    const task = tasks.value.find(t => t.hostId === a.id)!
    const marked = markTask(task)
    expect(observer.request(Methods.InboxMark)?.params).toEqual({ logicalId: 'shared', version: 'v2' })
    observer.event(Events.SessionsLive, feed())
    observer.reply(observer.request(Methods.InboxMark)!.id!, {})
    await marked
    expect(tasks.value.map(t => t.hostId)).toEqual([b.id])
    const undo = markUnread()
    expect(observer.request(Methods.InboxMark)?.params).toEqual({ logicalId: 'shared', version: 'v2', unread: true })
    observer.reply(observer.request(Methods.InboxMark)!.id!, {})
    await undo
    observer.event(Events.SessionsLive, feed({ ...result, version: 'v4' }))
    observer.event(Events.SessionsLive, { sessions: [] })
    await flush()
    expect(front.request(Methods.InboxMark)).toBeUndefined()
    expect(d.chatId()).toBe(b.id)
    const current = tasks.value.find(t => t.hostId === a.id)!
    const bad = markTask(current)
    observer.fail(observer.request(Methods.InboxMark)!.id!, 'conflict')
    await expect(bad).rejects.toMatchObject({ code: 'conflict' })
    current.open()
    const { inboxEntry } = await import('./navigation')
    const stale = env.sock()
    inboxEntry.value.run()
    expect(stale.closed).toBe(true)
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
    expect(guest.request(Methods.SessionSubscribe)?.params).toMatchObject({ session: 'guest' })
    expect(guest.request(Methods.InboxMark)).toBeUndefined()
    const pinned = env.sock()
    await greet(pinned, 'second')
    pinned.reply(pinned.request(Methods.SessionsLive)!.id!, feed(row('run', 'working', 41)))
    await flush()
    pinned.drop()
    await flush()
    expect(tasks.value.find(t => t.hostId === b.id)).toMatchObject({ offline: true, kind: 'working', title: 'run' })
    expect(env.sessions.activeTab.value?.draft).toBe('guest draft')
    const app = mount((await import('@/shell/AppShell.vue')).default, { attachTo: document.body })
    try {
      const count = env.sockets.length
      await app.get('[data-testid="open-inbox"]').trigger('click')
      await flush()
      expect(env.sockets).toHaveLength(count)
      await app.get('[data-testid="inbox-host"]').setValue(b.id)
      const offline = app.get('[data-testid="inbox-task"]')
      expect(offline.attributes('disabled')).toBeDefined()
      expect(offline.text()).toContain('run')
      expect(app.findAll('[data-testid="inbox-task"]')).toHaveLength(1)
    } finally {
      app.unmount()
    }
    expect(env.sessions.activeTab.value?.logicalId).toBe('shared')
    expect(d.chatId()).toBe(a.id)
    d.disconnectDaemon()
    expect(hosts.value).toEqual([])
    expect(tasks.value).toEqual([])
  } finally {
    d.disconnectDaemon()
  }
})
