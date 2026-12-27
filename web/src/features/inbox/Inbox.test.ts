import { afterEach, expect, it } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { Events, Methods, type InboxItem } from '@/protocol/types'
import { bootTestPage, flush, info, items, meta, snapshot } from '../../../tests/helpers'
import { live } from '../../../tests/sidebar-helpers'

enableAutoUnmount(afterEach)

async function start() {
  const run = live('h1', '/run', 'working', { logicalId: 'run', name: 'Build docs' })
  const env = await bootTestPage({}, { live: [run], projects: [{ name: 'Orchid', cwd: '/p' }] })
  const { installFeatures } = await import('@/features')
  installFeatures()
  const app = mount((await import('@/shell/AppShell.vue')).default, { attachTo: document.body })
  const working = { active: true, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 }
  await env.reply(Methods.SessionSubscribe, snapshot('h1', 1, [], { ...run, busy: true, working }))
  const row: InboxItem = { logicalId: 'run', session: 'h1', kind: 'working', title: run.name, at: 10, cwd: '/p' }
  const feed = async (...rows: InboxItem[]) => {
    env.sock().event(Events.SessionsLive, { sessions: [run], inbox: { items: rows } })
    await flush()
  }
  const get = (id: string) => app.get(`[data-testid="${id}"]`)
  const cards = () => app.findAll('button[data-testid="inbox-task"]')
  return { app, env, get, cards, feed, run, row, working }
}

it('shows Inbox below Home, previews without acknowledgement and restores filters after a full open', async () => {
  const { app, env, get, feed, run, row, working } = await start()
  await feed({ ...row, summary: 'Streaming output' })
  const home = get('open-home')
  const inbox = get('open-inbox')
  expect(home.element.nextElementSibling).toBe(inbox.element)
  await inbox.trigger('click')
  expect(inbox.attributes('aria-current')).toBe('page')
  expect(home.attributes('aria-current')).toBeUndefined()
  expect(get('tab-title').text()).toBe('Inbox')
  expect(app.find('[data-testid="header-project"]').exists()).toBe(false)
  const task = () => get('inbox-task')
  const count = () => app.find('[data-testid="inbox-count"]')
  expect(task().text()).toContain('Build docs')
  expect(task().attributes('data-kind')).toBe('working')
  expect(task().text()).not.toContain('Streaming output')
  expect(count().exists()).toBe(false)

  const search = get('inbox-search')
  await search.setValue('unrelated')
  expect(app.find('[data-testid="inbox-task"]').exists()).toBe(false)
  await search.setValue('ORCHID')
  expect(task().text()).toContain('Orchid')
  await get('inbox-group').setValue('project')
  expect(get('inbox-section').text()).toContain('Orchid')
  env.sock().event(Events.SessionPatch, { session: 'h1', revision: 2,
    items: { start: 0, items: items('Built\n12 pages') },
    meta: meta('h1', { ...run, status: 'idle', working: { ...working, active: false } }) })
  await feed({ ...row, kind: 'unread', version: 'v1', summary: 'Built 12 pages' })
  expect(task().attributes('data-kind')).toBe('unread')
  expect(count().text()).toBe('1')
  expect(task().text()).toContain('Built 12 pages')
  await task().trigger('click')
  await flush()
  expect(env.sessions.activeTab.value).toBeNull()
  expect(get('inbox-detail').text()).toContain('Build docs')
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  get('inbox-list').element.scrollTop = 110
  await get('inbox-open').trigger('click')
  await flush()
  expect(env.sessions.activeTab.value?.logicalId).toBe('run')
  expect(get('tab-title').text()).toBe('Build docs')
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'v1', read: true })
  await feed()
  expect(count().exists()).toBe(false)
  await inbox.trigger('click')
  expect((get('inbox-search').element as HTMLInputElement).value).toBe('ORCHID')
  expect((get('inbox-group').element as HTMLSelectElement).value).toBe('project')
  expect(get('inbox-list').element.scrollTop).toBe(110)
  await get('inbox-search').setValue('')
  expect(get('inbox').text()).toContain('Inbox is empty')
  await home.trigger('click')
  expect(app.find('[data-testid="home"]').exists()).toBe(true)
  expect(inbox.attributes('aria-current')).toBeUndefined()
})

it('keeps same-named projects on different hosts independently collapsible', async () => {
  const { app, get, cards, feed, row } = await start()
  const { activeHosts } = await import('@/stores/active')
  const remote = { ...row, title: 'Remote docs' }
  activeHosts.set('remote', { url: 'ws://remote/ws', status: 'offline', working: 1, waiting: 0,
    list: { info: info(), rows: [], projects: [{ name: 'Orchid', cwd: '/p' }], viewed: '', inbox: { items: [remote] } } })
  await feed(row)
  await get('open-inbox').trigger('click')
  await get('inbox-group').setValue('project')
  const sections = app.findAll('[data-testid="inbox-section"]')
  expect(sections).toHaveLength(2)
  await sections[0].trigger('click')
  expect(cards()).toHaveLength(1)
})

it('retains selection across priority changes, skips running work on Next, and filters offline hosts', async () => {
  const { app, env, get, cards, feed, row } = await start()
  const { activeHosts } = await import('@/stores/active')
  const remote: InboxItem = { ...row, kind: 'error', summary: 'Build failed', title: 'Remote run', version: 'e1' }
  activeHosts.set('remote', { url: 'ws://remote/ws', status: 'offline', working: 0, waiting: 0,
    list: { info: info(), rows: [], projects: [], viewed: '', inbox: { items: [remote] } } })
  const question = { ...row, kind: 'waiting', summary: 'Keep compatibility?' }
  const answer = { ...row, logicalId: 'other', session: 'h2', title: 'Other result', kind: 'unread', version: 'a1' }
  await feed(question, answer)
  await get('open-inbox').trigger('click')
  expect(cards().map(x => x.attributes('data-kind'))).toEqual(['waiting', 'error', 'unread'])
  expect(cards()[0].text()).toContain('Keep compatibility?')
  expect(get('inbox-count').text()).toBe('3')
  expect(get('inbox-detail').text()).toContain('Build docs')
  await cards()[0].trigger('click')
  ;(cards()[0].element as HTMLElement).focus()
  await feed(row, answer)
  expect(document.activeElement).toBe(cards()[2].element)
  expect(cards()[2].attributes('aria-current')).toBe('true')
  await get('inbox').trigger('keydown', { key: 'ArrowDown', ctrlKey: true })
  expect(get('inbox-detail').text()).toContain('Other result')
  await get('inbox-host').setValue('remote')
  expect(cards()).toHaveLength(1)
  expect(cards()[0].text()).toContain('Offline')
  expect(get('inbox-open').attributes('disabled')).toBeDefined()
  expect(get('inbox-mark').attributes('disabled')).toBeDefined()
  await get('inbox-section').trigger('click')
  expect(cards()).toHaveLength(0)
  expect(app.find('[data-testid="inbox-detail"]').exists()).toBe(false)
  await get('inbox-section').trigger('click')
  expect(cards()).toHaveLength(1)
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  expect(env.sessions.activeTab.value).toBeNull()
})

it('retires pressed header controls when a different host or result becomes selected', async () => {
  const { get, env, feed, row } = await start()
  const { activeHosts } = await import('@/stores/active')
  const result = { ...row, kind: 'unread', version: 'v1' }
  activeHosts.set('remote', { url: 'ws://remote/ws', status: 'online', working: 0, waiting: 0,
    list: { info: info(), rows: [], projects: [], viewed: '', inbox: { items: [{ ...result, title: 'Remote', kind: 'error' }] } } })
  await feed(result)
  await get('open-inbox').trigger('click')
  expect(get('inbox-detail').text()).toContain('Remote')
  const mark = get('inbox-mark')
  const open = get('inbox-open')
  await mark.trigger('pointerdown')
  activeHosts.delete('remote')
  await flush()
  expect(get('inbox-detail').text()).toContain('Build docs')
  await mark.trigger('pointerup')
  await mark.trigger('click')
  await open.trigger('click')
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
  expect(env.sessions.activeTab.value).toBeNull()
  const local = get('inbox-mark')
  await feed({ ...result, version: 'v2' })
  await local.trigger('click')
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
})

it('clears a forgotten host filter when the board remounts', async () => {
  const { get, cards, feed, row } = await start()
  const { board } = await import('./board')
  await feed(row)
  board.host = 'removed'
  await get('open-inbox').trigger('click')
  expect(board.host).toBeNull()
  expect(cards()).toHaveLength(1)
})

it('retains the read result for undo when the feed races the mark response', async () => {
  const { get, cards, env, feed, row } = await start()
  const unread = { ...row, kind: 'unread', summary: 'Ready', version: 'v1' }
  await feed(unread)
  await get('open-inbox').trigger('click')
  await get('inbox-mark').trigger('click')
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'v1', read: true })
  await feed()
  await env.reply(Methods.InboxMark, { ...unread, version: 'v2', read: true })
  expect(cards()).toHaveLength(0)
  await get('inbox-mark').trigger('click')
  expect(env.sock().request(Methods.InboxMark)?.params).toEqual({ logicalId: 'run', version: 'v2', read: false })
  await feed({ ...unread, version: 'v3' })
  await env.reply(Methods.InboxMark, { ...unread, version: 'v3' })
  expect(cards()[0].attributes('aria-current')).toBe('true')
  expect(get('inbox-count').text()).toBe('1')

  // Conversely, the mark reply can precede the replacement feed.
  await get('inbox-mark').trigger('click')
  await env.reply(Methods.InboxMark, { ...unread, version: 'v4', read: true })
  await feed()
  expect(get('inbox-mark').attributes('aria-label')).toBe('Mark unread')
  await feed({ ...row, kind: 'waiting', summary: 'Another question' })
  expect(cards()[0].attributes('aria-current')).toBe('true')
  expect(cards()[0].text()).toContain('Another question')
})

it.each(['selection', 'filter', 'back', 'draft'])('ignores a late remote handshake after newer %s navigation', async action => {
  const { env, get, cards, feed, row } = await start()
  const { activeHosts } = await import('@/stores/active')
  const d = await import('@/stores/daemons')
  const { narrow } = await import('@/lib/media')
  narrow.value = action === 'back'
  const draft = env.sessions.newDraft()
  draft.isolated = true
  draft.draft = 'Keep this'
  const remote = d.addPairedDaemon({ url: 'ws://127.0.0.1:8763/ws', credential: 'mogu_dev_' + '3'.repeat(32), deviceId: '3' })
  const previous = d.chatId()
  const front = env.sock()
  activeHosts.set(previous, { url: front.url, status: 'online', working: 1, waiting: 0 })
  activeHosts.set(remote.id, { url: remote.url, status: 'online', working: 0, waiting: 0,
    list: { info: info(), rows: [], projects: [], viewed: '', inbox: { items: [
      { ...row, title: 'Remote', kind: 'error', version: 'v1' },
    ] } } })
  await feed(row)
  await get('open-inbox').trigger('click')
  await cards()[0].trigger('click')
  await get('inbox-open').trigger('click')
  const guest = env.sock()
  guest.open()
  const hello = guest.request(Methods.DaemonInfo)!
  if (action === 'back') await get('inbox-back').trigger('click')
  if (action === 'draft') await get('recover-draft').trigger('click')
  if (action === 'selection') await cards()[1].trigger('click')
  if (action === 'filter') await get('inbox-search').setValue('Build docs')
  guest.reply(hello.id!, info())
  await flush()
  expect(d.chatId()).toBe(previous)
  expect(front.closed).toBe(false)
  expect(guest.request(Methods.SessionOpen)).toBeUndefined()
  if (action === 'draft') expect(env.sessions.activeTab.value?.draft).toBe('Keep this')
})

it('navigates between mobile list and detail without acknowledging or moving the list', async () => {
  const { app, env, get, cards, feed, row } = await start()
  const { narrow } = await import('@/lib/media')
  narrow.value = true
  await feed({ ...row, kind: 'unread', version: 'u1' })
  await get('open-inbox').trigger('click')
  expect(app.find('[data-testid="inbox-detail"]').exists()).toBe(false)
  get('inbox-list').element.scrollTop = 75
  await cards()[0].trigger('click')
  expect(get('inbox-detail').isVisible()).toBe(true)
  expect(get('show-sidebar').isVisible()).toBe(true)
  await get('inbox-back').trigger('click')
  expect(get('inbox-list').element.scrollTop).toBe(75)
  expect(get('inbox-list').isVisible()).toBe(true)
  expect(env.sock().request(Methods.InboxMark)).toBeUndefined()
})
