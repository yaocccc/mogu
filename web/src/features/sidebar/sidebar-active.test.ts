import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { storageKey } from '@/lib/storage'
import { Methods } from '@/protocol/types'
import type { SessionInfo } from '@/protocol/types'
import { bootTestPage, connectTestPage, flush, installTestPage } from '../../../tests/helpers'
import { sum, live, boot, mountSidebar, cleanupSidebar } from '../../../tests/sidebar-helpers'

afterEach(cleanupSidebar)

describe('Active across page loads', () => {
  let page: Awaited<ReturnType<typeof installTestPage>>
  beforeEach(async () => {
    vi.useFakeTimers()
    page = await installTestPage()
  })

  const key = storageKey('daemon', 'ws://127.0.0.1:8765/ws', 'active')

  const row = (id: string, modified = 0) => sum('/private/' + id, { logicalId: id, name: 'title ' + id, modified })
  const run = (id: string, modified: number, status: SessionInfo['status'] = 'working') =>
    live('handle-' + id, '/private/' + id, status, row(id, modified))
  const read = () => JSON.parse(localStorage.getItem(key) ?? '[]')
  const seed = (...entries: [string, number][]) => {
    localStorage.setItem(key, JSON.stringify(entries.map(([logicalId, at]) => ({ logicalId, at }))))
  }
  async function render() {
    const w = mount((await import('./Sidebar.vue')).default, { attachTo: document.body })
    const entries = () => w.findAll('[data-testid="active-entry"]')
    return { w, entries, ids: () => entries().map(el => el.attributes('title')?.split('/').pop()) }
  }

  it('merges visible work with validated cached rows in activity order once', async () => {
    seed(['idle', 2], ['gone', 3], ['work', 4], ['fallback', 30], ['hidden', 5])
    const sessions = [run('work', 10), { ...run('wait', 0, 'waiting'), workingStartedAt: 40 },
      run('foreign', 50, 'idle'), { ...run('hidden', 60), hidden: true }, { ...run('start', 15, 'idle'), phase: 'starting' }]
    const env = await connectTestPage(page, sessions)
    const { w, ids } = await render()
    await env.reply(Methods.SessionsList, { sessions: [row('idle', 20), row('work', 10), row('fallback')] })
    expect(ids()).toEqual(['wait', 'fallback', 'idle', 'start', 'work'])
    expect(w.text()).toContain('title idle')
    expect(w.findAll('[data-testid="active-row"]')[3].attributes('data-state')).toBe('working')
    expect(read().map((r: {logicalId: string}) => r.logicalId).sort()).toEqual(['fallback', 'idle', 'start', 'wait', 'work'])
    expect(env.sessions.activeTab.value).toBeNull()
    w.unmount()
  })

  it('writes only stable IDs and times and restores idle summaries on a new page', async () => {
    const env = await connectTestPage(page, [run('first', 42)])
    env.sessions.openSession(row('second', 50))
    env.sessions.newDraft()
    await flush()
    expect(read()).toEqual([{ logicalId: 'second', at: 50 }, { logicalId: 'first', at: 42 }])
    const next = await bootTestPage({}, { keepStorage: true })
    await next.reply(Methods.SessionsList, { sessions: [row('first'), row('second')] })
    const { w, ids } = await render()
    expect(ids()).toEqual(['second', 'first'])
    expect(next.sock().methods()).not.toContain(Methods.SessionOpen)
    w.unmount()
  })

  it('batches validation once, caps automatic subscriptions at eight and loads summaries on click', async () => {
    seed(['x', 1], ['y', 2], ['z', 3])
    const work = Array.from({ length: 100 }, (_, i) => run('run' + i, i + 10))
    const env = await connectTestPage(page, work)
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ logicalIds: ['x', 'y', 'z'], indexed: true })
    await env.reply(Methods.SessionsList, { sessions: [row('x'), row('y'), row('z')] })
    const { w, entries, ids } = await render()
    const requests = (method: string) => env.sock().sent.filter(f => f.method === method)
    await vi.advanceTimersByTimeAsync(300)
    // RECENTS also reads a project page; Active must use just one ID batch.
    expect(requests(Methods.SessionsList).filter(r => 'logicalIds' in (r.params as object))).toHaveLength(1)
    expect(requests(Methods.SessionOpen)).toHaveLength(0)
    expect(requests(Methods.SessionSubscribe)).toHaveLength(8)
    expect(ids()).toEqual([...work.reverse().map(s => s.logicalId), 'z', 'y', 'x'])
    expect(entries().every(entry => !entry.element.hasAttribute('disabled'))).toBe(true)
    // Two cached tabs now have live handles, but there is no free slot.
    env.sock().event('sessions.live', { sessions: [...work, run('y', 4), run('z', 5)] })
    await flush()
    expect(requests(Methods.SessionSubscribe)).toHaveLength(8)
    expect(requests(Methods.SessionOpen)).toHaveLength(0)
    await entries()[0].trigger('click')
    expect(requests(Methods.SessionSubscribe)).toHaveLength(9)
    expect(requests(Methods.SessionSubscribe).at(-1)?.params).toMatchObject({ session: 'handle-run99' })
    await entries().at(-1)!.trigger('click')
    expect(requests(Methods.SessionOpen).map(r => r.params)).toEqual([{ logicalId: 'x' }])
    w.unmount()
  })

  it.each(['unsupported', 'failed', 'ignored', 'partial', 'disconnect'])('keeps cache but hides unverified rows on %s lookup', async reason => {
    seed(['idle', 5])
    const env = await connectTestPage(page)
    if (reason === 'disconnect') env.sock().drop()
    else if (reason === 'ignored') await env.reply(Methods.SessionsList, { sessions: [row('idle'), row('unrelated')] })
    else if (reason === 'partial') await env.reply(Methods.SessionsList, { sessions: [], next: 'cursor' })
    else await env.fail(Methods.SessionsList, reason === 'unsupported' ? 'unknown_method' : 'unavailable')
    const { w, ids } = await render()
    expect(ids()).toEqual([])
    expect(read()).toEqual([{ logicalId: 'idle', at: 5 }])
    w.unmount()
  })

  it('suppresses closed work on this page only and never reopens a closed idle row', async () => {
    seed(['idle', 5])
    const sessions = [run('task', 10)]
    const env = await connectTestPage(page, sessions)
    await env.reply(Methods.SessionsList, { sessions: [row('idle')] })
    const { w, ids } = await render()
    expect(ids()).toEqual(['task', 'idle'])
    for (const close of w.findAll('[data-testid="active-close"]')) await close.trigger('click')
    expect(read()).toEqual([])
    env.sock().event('sessions.live', { sessions })
    await flush()
    expect(ids()).toEqual([])
    env.sock().event('sessions.live', { sessions: [run('task', 11, 'waiting')] })
    await flush()
    expect(ids()).toEqual(['task'])
    expect(w.get('[data-testid="active-row"]').attributes('data-state')).toBe('waiting')
    expect(env.sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(1)
    expect(env.sessions.activeTab.value).toBeNull()
    await w.get('[data-testid="active-close"]').trigger('click')
    env.sock().event('sessions.live', { sessions: [run('task', 12, 'waiting')] })
    await flush()
    expect(ids()).toEqual([])
    expect(read()).toEqual([])
    w.unmount()
    await bootTestPage({}, { keepStorage: true, live: sessions })
    const next = await render()
    expect(next.ids()).toEqual(['task'])
    next.w.unmount()
  })

  it('merges a provisional handle into a cached logical row without losing its draft', async () => {
    seed(['saved', 5])
    localStorage.setItem(storageKey('daemon', 'ws://127.0.0.1:8765/ws', 'views:v3'), JSON.stringify({
      v: 3, drafts: { 'logical:saved': { draft: 'unsent', at: 1 } }, logicalTabs: [],
    }))
    const handle = live('fresh', '', 'working', { phase: 'starting' })
    const env = await connectTestPage(page, [handle])
    await env.reply(Methods.SessionsList, { sessions: [row('saved', 10)] })
    env.sock().event('sessions.live', { sessions: [{ ...handle, logicalId: 'saved', phase: 'live' }] })
    await flush()
    expect(env.sessions.activeTabs.value.map(tab => tab.logicalId)).toEqual(['saved'])
    expect(env.sessions.activeTabs.value[0].draft).toBe('unsent')
    expect(env.sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(1)
  })

  it('refreshes cached titles and prunes newly archived sessions on history changes', async () => {
    seed(['keep', 3], ['cold', 2], ['archive', 1])
    const env = await connectTestPage(page)
    await env.reply(Methods.SessionsList, {
      titlesPending: true, sessions: [row('keep'), { ...row('cold'), name: '' }, row('archive')],
    })
    expect(env.sessions.activeTabs.value[1].listTitle).toBe('')
    await vi.advanceTimersByTimeAsync(160)
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(160)
    // An incomplete result cannot establish that a missing card was archived.
    await env.reply(Methods.SessionsList, { total: 3, sessions: [row('keep')] })
    expect(env.sessions.activeTabs.value.map(t => t.logicalId)).toEqual(['keep', 'cold', 'archive'])
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(160)
    await env.reply(Methods.SessionsList, { sessions: [
      { ...row('keep'), name: 'Renamed' }, { ...row('cold'), name: '', firstMessage: 'Loaded' },
    ] })
    expect(env.sessions.activeTabs.value.map(env.sessions.tabTitle)).toEqual(['Renamed', 'Loaded'])
    expect(read()).toEqual([{ logicalId: 'keep', at: 3 }, { logicalId: 'cold', at: 2 }])
    expect(env.sock().methods()).not.toContain(Methods.SessionOpen)
  })

  it('sorts the viewed session by validated activity without reopening the rest', async () => {
    seed(['viewed', 1], ['idle', 2])
    localStorage.setItem(storageKey('daemon', 'ws://127.0.0.1:8765/ws', 'views:v3'), JSON.stringify({
      v: 3, drafts: {}, viewed: 'viewed', logicalTabs: [{ logicalId: 'viewed', cwd: '/p' }],
    }))
    const env = await connectTestPage(page)
    await env.reply(Methods.SessionsList, { sessions: [row('idle', 10), row('viewed', 20)] })
    expect(env.sessions.activeTabs.value.map(t => t.logicalId)).toEqual(['viewed', 'idle'])
    expect(env.sessions.activeTab.value?.logicalId).toBe('viewed')
    expect(env.sock().sent.filter(f => f.method === Methods.SessionOpen).map(f => f.params)).toEqual([{ logicalId: 'viewed' }])
  })

  it('drops a closed task’s question when it resolves without a second dismissal', async () => {
    const env = await connectTestPage(page, [run('task', 10)])
    env.sessions.closeSession(env.sessions.activeTabs.value[0].id)
    env.sock().event('sessions.live', { sessions: [run('task', 11, 'waiting')] })
    await flush()
    expect(env.sessions.activeTabs.value.map(t => t.summary)).toMatchObject([{ logicalId: 'task', status: 'waiting' }])
    env.sock().event('sessions.live', { sessions: [run('task', 12, 'idle')] })
    await flush()
    expect(env.sessions.activeTabs.value).toHaveLength(0)
    expect(read()).toEqual([])
  })

  it('uses the first valid live snapshot and keeps changes made during validation', async () => {
    seed(['old', 10], ['task', 8])
    const env = await connectTestPage(page, null)
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    await env.fail(Methods.SessionsLive, 'unavailable')
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    env.sock().event('sessions.live', { sessions: [run('task', 20), run('later', 1)] })
    await flush()
    env.sessions.closeSession(env.sessions.tabByLogicalId('task')!.id)
    env.sock().event('sessions.live', { sessions: [run('later', 200), run('new', 2)] })
    await flush()
    await env.reply(Methods.SessionsList, { sessions: [row('old', 10), row('task', 20)] })
    expect(env.sessions.activeTabs.value.map(tab => tab.logicalId)).toEqual(['new', 'old', 'later'])
    expect(read().map((r: {logicalId: string}) => r.logicalId)).not.toContain('task')
  })

  it('does not cap the merged startup list when new work displaces older cached IDs', async () => {
    const saved = Array.from({ length: 200 }, (_, i): [string, number] => ['old' + i, i + 1])
    seed(...saved)
    const env = await connectTestPage(page, [run('new', 300)])
    await env.reply(Methods.SessionsList, { sessions: saved.map(([id, at]) => row(id, at)) })
    expect(env.sessions.activeTabs.value).toHaveLength(201)
    expect(env.sessions.activeTabs.value.at(-1)?.logicalId).toBe('old0')
    expect(read()).toHaveLength(200)
    expect(read().at(-1)).toEqual({ logicalId: 'old1', at: 2 })
  })

  it('retains at most 200 logical IDs by activity, even with more live work', async () => {
    const work = Array.from({ length: 210 }, (_, i) => run('id' + i, i + 1))
    const env = await connectTestPage(page, work)
    expect(env.sessions.activeTabs.value).toHaveLength(210)
    expect(read()).toEqual(work.slice(10).reverse().map(s => ({ logicalId: s.logicalId, at: s.modified })))
  })

  it('applies only local membership changes across two pages, including during validation', async () => {
    const a = await connectTestPage(page, [run('first', 1), run('second', 2)])
    const b = await bootTestPage({}, { keepStorage: true })
    a.sessions.closeSession(a.sessions.tabByLogicalId('first')!.id)
    a.sessions.openSession(row('third', 3))
    await flush()
    await b.reply(Methods.SessionsList, { sessions: [row('first'), row('second')] })
    expect(b.sessions.activeTabs.value.map(t => t.logicalId)).toEqual(['second'])
    b.sessions.openSession(row('fourth', 4))
    await flush()
    expect(read().map((r: {logicalId: string}) => r.logicalId)).toEqual(['fourth', 'third', 'second'])
    b.sessions.closeSession(b.sessions.tabByLogicalId('second')!.id)
    a.sessions.openSession(row('fifth', 5))
    await flush()
    expect(read().map((r: {logicalId: string}) => r.logicalId)).toEqual(['fifth', 'fourth', 'third'])
  })

  it('keeps Active usable when setItem throws', async () => {
    const env = await connectTestPage(page)
    const write = vi.fn(() => { throw new Error('quota') })
    const storage = Object.create(window.localStorage, { setItem: { value: write } })
    const denied = vi.spyOn(window, 'localStorage', 'get').mockReturnValue(storage)
    try {
      const opened = env.sessions.openSession(row('local', 5))!
      await flush()
      expect(write).toHaveBeenCalledWith(key, expect.any(String))
      expect(env.sessions.activeTabs.value).toEqual([opened])
      env.sessions.closeSession(opened.id)
      expect(env.sessions.activeTabs.value).toEqual([])
    } finally { denied.mockRestore() }
  })

  it('prepends new work and manually opened sessions without moving existing rows', async () => {
    const env = await connectTestPage(page, [run('a', 30), run('b', 20)])
    const { w, ids } = await render()
    expect(ids()).toEqual(['a', 'b'])
    env.sock().event('sessions.live', { sessions: [run('b', 60), run('c', 1), run('a', 30)] })
    await flush()
    expect(ids()).toEqual(['c', 'a', 'b'])
    env.sessions.openSession(row('d', 5))
    env.sessions.openSession(row('a'))
    await flush()
    expect(ids()).toEqual(['d', 'c', 'a', 'b'])
    w.unmount()
  })
})

it.each(['cancel', 'confirm', 'noId', 'other', 'reconnect'])('logical delete refusal: %s', async (action) => {
  const env = await boot()

  const { deleteSession } = await import('./actions')
  const { closeLayer, ui } = await import('@/stores/ui')
  const { connection } = await import('@/stores/connection')
  const before = env.daemonStore.daemon.historyVersion
  const done = deleteSession({ logicalId: action === 'noId' ? undefined : 'logical-A', file: '/history', title: 'A' })
  const req = env.sock().request(Methods.SessionsDelete)!
  expect(req.params).toEqual({ file: '/history' })
  env.sock().push({ id: req.id, error: { code: 'unavailable', reason: action === 'other' ? 'unverified_identity' : 'logical_session_required', message: 'refused' } })
  await done
  if (action === 'other' || action === 'noId') {
    expect(ui.layers).toHaveLength(0)
    expect(env.daemonStore.daemon.historyVersion).toBe(before + Number(action === 'noId'))
  } else {
    expect(ui.layers).toHaveLength(1)
    const run = ui.layers[0].props.run as () => Promise<void>
    closeLayer()
    if (action === 'confirm') {
      const hiding = run()
      expect(env.sock().request(Methods.SessionsHide)?.params).toEqual({ logicalId: 'logical-A' })
      await env.reply(Methods.SessionsHide, {})
      await hiding
    } else if (action === 'reconnect') {
      connection.generation++
      await run()
    }
  }
  expect(env.sock().methods().filter(m => m === Methods.SessionsHide)).toHaveLength(Number(action === 'confirm'))
})

it.each([
  ['file', '/p/A', true, Methods.SessionsDelete],
  ['fileless native Pi', '', true, Methods.SessionsDelete],
  ['hide-only logical', '', undefined, Methods.SessionsHide],
] as const)('confirms and addresses the selected row: %s', async (_, file, nativeDelete, method) => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { })
  const { ui } = await import('@/stores/ui')
  const logicalId = 'logical-A'
  const sidebar = await mountSidebar()
  await env.reply(Methods.SessionsList, { sessions: [sum(file, { logicalId, nativeDelete, name: 'A', projectCwd: '/p' })] })
  await sidebar.get('[data-testid="history-more"]').trigger('click')
  const hiding = method === Methods.SessionsHide
  const remove = document.querySelector<HTMLButtonElement>('[data-testid="menu-delete"]')!
  expect(remove.disabled).toBe(hiding)
  if (hiding) {
    remove.click()
    expect(ui.layers).toHaveLength(0)
    document.querySelector<HTMLButtonElement>('[data-testid="menu-archive"]')!.click()
  } else remove.click()
  const tab = env.sessions.openSession({ logicalId, file, cwd: '/p' })!
  const dialog = ui.layers[0].props
  expect(dialog.extra).toBeUndefined()
  expect([dialog.title, dialog.message, dialog.confirm]).toEqual(hiding
    ? ['Archive this session?', 'The native history is kept. Restore the session from Archived in the session picker.', 'Archive']
    : ['Delete session?', '“A” and its file are deleted permanently.', 'Delete'])
  expect(env.sock().methods()).not.toContain(method)
  const done = (dialog.run as () => Promise<void>)()
  if (!hiding) {
    expect(env.pending(method)).toBeUndefined()
    await vi.advanceTimersByTimeAsync(3000)
  }
  expect(env.pending(method)?.params).toEqual(file ? { file } : { logicalId })
  await env.reply(method, {})
  await done
  expect(env.sessions.getTab(tab.id)).toBeUndefined()
  sidebar.unmount()
})

it('hides a linked session during Undo and only deletes the confirmed worktree on explicit choice', async () => {
  vi.useFakeTimers()
  const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }])
  const { ui, closeLayer } = await import('@/stores/ui')
  const sidebar = await mountSidebar()
  const toasts = mount((await import('@/features/notices/Toasts.vue')).default)
  const cwd = '/trees/linked topic'
  const logicalId = 'linked'
  await env.reply(Methods.SessionsList, { sessions: [sum('/log', { logicalId, cwd, projectCwd: '/p', name: 'Topic' })] })
  async function confirm() {
    await sidebar.get('[data-testid="history-more"]').trigger('click')
    document.querySelector<HTMLButtonElement>('[data-testid="menu-delete"]')!.click()
    const layer = ui.layers[0]
    closeLayer()
    return mount(layer.component, { props: layer.props })
  }
  const first = await confirm()
  expect(first.text()).toContain(cwd)
  expect(first.text()).toMatch(/uncommitted.*branch/i)
  expect(first.get('[data-testid="confirm-yes"]').text()).toBe('Delete session only')
  const tab = env.sessions.openSession({ logicalId, file: '/log', cwd })!
  await first.get('[data-testid="confirm-yes"]').trigger('click')
  first.unmount()
  expect(sidebar.find('[data-testid="history-more"]').exists()).toBe(false)
  expect(sidebar.find('[data-testid="active-entry"]').exists()).toBe(false)
  await vi.advanceTimersByTimeAsync(2999)
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  await toasts.get('button').trigger('click')
  await vi.advanceTimersByTimeAsync(1)
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  expect(sidebar.find('[data-testid="active-entry"]').exists()).toBe(true)
  const second = await confirm()
  await second.get('[data-testid="confirm-extra"]').trigger('click')
  second.unmount()
  await vi.advanceTimersByTimeAsync(2999)
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  await vi.advanceTimersByTimeAsync(1)
  expect(env.pending(Methods.SessionsDelete)?.params).toEqual({ logicalId, removeWorktree: cwd })
  await env.reply(Methods.SessionsDelete, {})
  expect(env.sessions.getTab(tab.id)).toBeUndefined()
  expect(ui.toasts.at(-1)).toMatchObject({ level: 'warning', text: 'Session deleted, worktree not removed' })
  sidebar.unmount()
  toasts.unmount()
})

it('cancels on daemon change and keeps the archived deleteAll target fixed across the delay', async () => {
  vi.useFakeTimers()
  const env = await boot()
  const { connection } = await import('@/stores/connection')
  const { askDelete, tabTarget } = await import('./actions')
  const { ui, closeLayer } = await import('@/stores/ui')
  const { language } = await import('@/lib/i18n')
  language.value = 'zh'
  const logicalId = 'old'
  const tab = env.sessions.openSession({ logicalId, file: '/log', cwd: '/tree' })!
  env.daemonStore.daemon.live = [live('h', '/log', 'idle', { logicalId, hidden: true, deleteAll: 'members', projectCwd: '/p', cwd: '/tree' })]
  const target = tabTarget(tab, 'A')!
  askDelete(target)
  const stale = ui.layers[0].props
  closeLayer()
  const run = (stale.extra as { run: () => Promise<void> }).run
  const canceled = run()
  connection.generation++
  await vi.advanceTimersByTimeAsync(3000)
  await canceled
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  expect(ui.toasts).toHaveLength(0)
  askDelete(target)
  const dialog = ui.layers[0].props
  expect(dialog.confirm).toBe('仅删除会话')
  expect(dialog.extra).toMatchObject({ label: '连同工作树删除' })
  target.logicalId = 'other'
  target.worktree = '/other'
  const done = (dialog.extra as { run: () => Promise<void> }).run()
  await vi.advanceTimersByTimeAsync(3000)
  expect(env.pending(Methods.SessionsDelete)?.params).toEqual({ archivedId: logicalId, deleteAll: 'members', removeWorktree: '/tree' })
  await env.reply(Methods.SessionsDelete, { worktreeRemoved: true })
  await done
  expect(ui.toasts.at(-1)?.level).toBe('success')
  expect(env.sessions.getTab(tab.id)).toBeUndefined()
})

it.each(['hide_only', 'delete_referenced'])('confirms all histories and offers hiding separately for %s', async (reason) => {
  const env = await boot([], { })
  vi.useFakeTimers()
  const { askDelete, tabTarget } = await import('./actions')
  const { ui, closeLayer } = await import('@/stores/ui')
  const { daemon } = await import('@/stores/daemon')
  const logicalId = 'mixed'
  const tab = env.sessions.openSession({ logicalId, file: '', cwd: '/p' })!
  daemon.live = [live('handle', '', 'idle', { logicalId, deleteAll: 'members', projectCwd: '/root' })]
  askDelete(tabTarget(tab, 'A'))
  const layer = ui.layers[0]
  expect(layer.props.message).toContain('all native histories')
  expect(layer.props.message).toContain('subthreads')
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  closeLayer()
  const deleting = (layer.props.run as () => Promise<void>)()
  await vi.advanceTimersByTimeAsync(3000)
  const request = env.pending(Methods.SessionsDelete)!
  expect(request.params).toEqual({ logicalId, deleteAll: 'members' })
  env.sock().push({ id: request.id, error: { code: 'unavailable', reason, message: 'refused' } })
  await deleting
  if (reason === 'delete_referenced') expect(ui.layers[0].props.message).toContain('fork')
  expect(ui.layers[0].props.confirm).toBe('Archive')
  expect(env.sock().methods()).not.toContain(Methods.SessionsHide)
  expect(env.sessions.getTab(tab.id)).toBeDefined()
})

it('archives the selected file-backed row by logical ID without deleting it', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { })
  const { ui } = await import('@/stores/ui')
  const sidebar = await mountSidebar()
  await env.reply(Methods.SessionsList, { sessions: [sum('/p/A', { logicalId: 'A' }), sum('/p/B', { logicalId: 'B' })] })
  await sidebar.findAll('[data-testid="history-more"]')[1].trigger('click')
  const menu = [...document.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')]
  expect(menu.map(item => item.dataset.testid)).toEqual(['menu-rename', 'menu-archive', 'menu-delete'])
  menu[1].click()
  expect(ui.layers[0].props.confirm).toBe('Archive')
  expect(env.pending(Methods.SessionsHide)).toBeUndefined()
  const done = (ui.layers[0].props.run as () => Promise<void>)()
  expect(env.pending(Methods.SessionsHide)?.params).toEqual({ logicalId: 'B' })
  await env.reply(Methods.SessionsHide, {})
  await done
  expect(env.sock().methods()).not.toContain(Methods.SessionsDelete)
  sidebar.unmount()
})
