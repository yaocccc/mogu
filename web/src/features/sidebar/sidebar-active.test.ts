import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { storageKey } from '@/lib/storage'
import { Methods } from '@/protocol/types'
import type { SessionInfo } from '@/protocol/types'
import { bootTestPage, connectTestPage, flush, installTestPage, snapshot } from '../../../tests/helpers'
import { sum, live, boot, mountSidebar, cleanupSidebar } from '../../../tests/sidebar-helpers'

afterEach(cleanupSidebar)

describe('sidebar runtime views', () => {
  let page: Awaited<ReturnType<typeof installTestPage>>
  beforeEach(async () => {
    vi.useFakeTimers()
    page = await installTestPage()
  })

  const key = storageKey('daemon', 'ws://127.0.0.1:8765/ws', 'active')

  const row = (id: string, modified = 0) => sum('/private/' + id, { logicalId: id, indexName: 'title ' + id, title: 'title ' + id, modified })
  const run = (id: string, modified: number, status: SessionInfo['status'] = 'working') =>
    live('handle-' + id, '/private/' + id, status, row(id, modified))

  it('routes waiting to the original child without changing parent controls or reporting child completion', async () => {
    const env = await connectTestPage(page, [])
    const { installFeatures } = await import('@/features')
    const { ui } = await import('@/stores/ui')
    installFeatures()
    const w = await mountSidebar()
    await env.reply(Methods.SessionsList, { sessions: [row('parent')] })
    const parent = env.sessions.openSession(run('parent', 1, 'idle'))!
    await env.reply(Methods.SessionSubscribe, snapshot(parent.session, 1, [], row('parent')))
    const child = { ...run('child', 2, 'waiting'), delegatedBy: 'parent' }
    env.sock().event('sessions.live', { sessions: [child] })
    await flush()
    expect(w.get('.mg-sidebar-entry').attributes('data-state')).toBe('waiting')
    expect(env.sessions.activeTab.value).toBe(parent)
    expect(env.sessions.isBusy(parent)).toBe(false)
    expect(parent.snapshot?.meta.status).toBe('idle')
    expect(env.pending(Methods.SessionSubscribe)).toBeUndefined()
    expect(env.pending(Methods.SessionOpen)).toBeUndefined()
    await w.get('[data-testid="waiting-subtask"]').trigger('click')
    expect(env.pending(Methods.SessionSubscribe)?.params).toMatchObject({ session: child.session })
    const working = { active: true, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 }
    await env.reply(Methods.SessionSubscribe, snapshot(child.session, 1, [], {
      ...child, working, dialogs: [{ id: 'd', created: 1, method: 'confirm', title: 'Approve?' }],
    }))
    const opened = env.sessions.activeTab.value!
    expect(opened.snapshot?.meta.dialogs?.[0].title).toBe('Approve?')
    await w.get('.mg-sidebar-entry').trigger('click')
    expect(env.sessions.activeTab.value).toBe(parent)
    env.sock().event('session.patch', { session: child.session, revision: 2,
      meta: { ...child, status: 'idle', working: { ...working, active: false }, dialogs: [] } })
    env.sock().event('sessions.live', { sessions: [] })
    env.sock().event('session.notify', { session: child.session, level: 'info', message: 'child complete' })
    env.sock().event('session.notify', { session: parent.session, level: 'info', message: 'parent complete' })
    await flush()
    expect(opened.unread).toBe(false)
    expect(ui.toasts.map(t => t.text)).toEqual(['parent complete'])
    expect(w.findAll('.mg-sidebar-entry')).toHaveLength(1)
    expect(w.find('[data-testid="row-status"]').exists()).toBe(false)
    env.sessions.activate(opened.id)
    await flush()
    expect(w.text()).not.toContain('title child')
    w.unmount()
  })

  it.each(['archived', 'absent'])('keeps an archived request actionable with an %s parent', async (state) => {
    const env = await connectTestPage(page, [])
    const { liveCounts } = await import('@/stores/daemons')
    const w = await mountSidebar()
    await env.reply(Methods.SessionsList, { sessions: [] })
    const parents = state === 'archived' ? [{ ...run('parent', 1), hidden: true }] : []
    const child = { ...run('child', 2, 'waiting'), delegatedBy: 'parent', hidden: true }
    env.sock().event('sessions.live', { sessions: [...parents, child] })
    await flush()
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ indexed: true, logicalIds: ['parent'] })
    await env.reply(Methods.SessionsList, { sessions: [] })
    expect(w.text()).not.toMatch(/title parent|title child/)
    expect(w.findAll('[data-testid="waiting-subtask"]')).toHaveLength(1)
    expect(liveCounts()).toEqual({ working: 0, waiting: 1 })
    expect(env.pending(Methods.SessionSubscribe)).toBeUndefined()
    await w.get('[data-testid="waiting-subtask"]').trigger('click')
    expect(env.pending(Methods.SessionSubscribe)?.params).toMatchObject({ session: child.session })
    expect(env.sock().methods()).not.toContain(Methods.SessionsRestore)
    env.sock().event('sessions.live', { sessions: [...parents, { ...child, status: 'working' }] })
    await flush()
    expect(w.find('.mg-sidebar-entry').exists()).toBe(false)
    expect(liveCounts()).toEqual({ working: 0, waiting: 0 })
    w.unmount()
  })

  it('locates an off-page parent once and groups it under its own project, not the child checkout', async () => {
    const env = await connectTestPage(page, [], {}, [{ name: 'Main', cwd: '/p' }])
    const w = await mountSidebar()
    await env.reply(Methods.SessionsList, { sessions: [row('idle')], next: 'more' })
    const child = { ...run('child', 2), delegatedBy: 'parent', cwd: '/other' }
    env.sock().event('sessions.live', { sessions: [child, { ...child, logicalId: 'second', session: 'second', status: 'waiting' }] })
    await flush()
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ indexed: true, logicalIds: ['parent'] })
    await env.reply(Methods.SessionsList, { sessions: [row('parent')] })
    expect(w.get('[data-testid="active-row"]').text()).toContain('title parent')
    expect(w.find('[data-testid="waiting-subtask"]').exists()).toBe(true)
    expect(env.pending(Methods.SessionSubscribe)).toBeUndefined()
    await w.get('[data-testid="project-button"]').trigger('click')
    document.querySelector<HTMLButtonElement>('[data-testid="group-project"]')!.click()
    await flush()
    const group = w.findAll('[data-testid="project-toggle"]').find(b => b.text() === 'Main')!
    expect(group.find('[data-testid="waiting-mark"]').exists()).toBe(true)
    await group.trigger('click')
    expect(w.get('[data-testid="active-row"]').text()).toContain('title parent')
    expect(w.text()).not.toContain('title child')
    env.sock().event('sessions.live', { sessions: [] })
    await flush()
    expect(w.text()).not.toContain('title parent')
    expect(w.find('[data-testid="state-dot"]').exists()).toBe(false)
    w.unmount()
  })

  it('keeps observer work host-local and never turns a child signal into unread parent activity', async () => {
    const env = await connectTestPage(page, [])
    const { activeHosts, refreshParkedTitles, updateParked } = await import('@/stores/active')
    const { chatId, liveCounts } = await import('@/stores/daemons')
    const { shallowReactive } = await import('vue')
    const list = shallowReactive(env.sessions.parkActive(env.daemonStore.daemon.info!))
    activeHosts.set(chatId(), { url: 'ws://localhost:8765/ws', status: 'online', working: 0, waiting: 0 })
    activeHosts.set('other', { url: 'ws://localhost:1234/ws', list, status: 'online', working: 0, waiting: 1 })
    const w = await mountSidebar()
    await env.reply(Methods.SessionsList, { sessions: [row('parent')] })
    const child = { ...run('child', 2, 'waiting'), delegatedBy: 'parent' }
    const sibling = { ...run('sibling', 1), delegatedBy: 'parent' }
    expect(liveCounts([child, sibling, run('parent', 1)])).toEqual({ working: 0, waiting: 1 })
    updateParked(list, [child, sibling])
    await refreshParkedTitles(list, async ids => {
      expect(ids).toEqual(['parent'])
      return { sessions: [{ ...row('parent'), indexName: 'Remote', title: 'Remote' }] }
    }, () => true)
    await flush()
    expect(w.get('[data-testid="active-row"]').text()).toContain('Remote')
    expect(w.get('[data-testid="history-row"]').text()).toContain('title parent')
    expect(w.findAll('[data-testid="waiting-subtask"]')).toHaveLength(1)
    updateParked(list, [{ ...run('parent', 1), hidden: true }, { ...child, hidden: true }])
    await flush()
    expect(w.findAll('[data-testid="waiting-subtask"]')).toHaveLength(1)
    expect(w.text()).not.toContain('Remote')
    expect(list.rows.find(r => r.session === child.session)?.logicalId).toBe('child')
    updateParked(list, [sibling])
    await flush()
    expect(w.get('[data-testid="active-row"]').attributes('data-state')).toBe('working')
    updateParked(list, [])
    await flush()
    expect(list.rows).toEqual([])
    expect(w.findAll('.mg-sidebar-entry')).toHaveLength(1)
    w.unmount()
  })

  it('ignores old membership and uses only history and visible live work', async () => {
    const stale = JSON.stringify([{ logicalId: 'stale', at: 3 }])
    localStorage.setItem(key, stale)
    const env = await connectTestPage(page, [
      run('work', 10), run('wait', 40, 'waiting'), run('foreign', 50, 'idle'),
      { ...run('hidden', 60), hidden: true }, { ...run('start', 15, 'idle'), phase: 'starting' },
    ])
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    const w = await mountSidebar()
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: '', indexed: true, limit: 20 })
    await env.reply(Methods.SessionsList, { sessions: [row('idle', 20), row('work', 10)] })
    const rows = w.findAll('[data-testid="active-row"]')
    expect(rows.map(r => r.get('[data-testid="active-title"]').text())).toEqual(['title work', 'title wait', 'title start'])
    expect(rows.map(r => r.attributes('data-state'))).toEqual(['working', 'waiting', 'working'])
    expect(w.findAll('[data-testid="history-title"]').map(r => r.text())).toEqual(['title idle'])
    expect(w.find('[data-testid="active-close"]').exists()).toBe(false)
    expect(env.sessions.sharedDraft.value).toMatchObject({ draft: '' })
    expect(localStorage.getItem(key)).toBe(stale)
    w.unmount()
  })

  it('reopens only the current conversation and restores other drafts on demand', async () => {
    const env = await connectTestPage(page)
    const first = env.sessions.openSession(row('first', 10))!
    env.sessions.setDraft(first.id, 'for first')
    env.sessions.openSession(row('second', 20))
    await vi.advanceTimersByTimeAsync(300)
    expect(localStorage.getItem(key)).toBeNull()
    const next = await bootTestPage({}, { keepStorage: true })
    expect(next.sessions.activeTab.value?.logicalId).toBe('second')
    expect(next.sessions.tabByLogicalId('first')).toBeUndefined()
    expect(next.sock().sent.filter(f => f.method === Methods.SessionOpen).map(f => f.params)).toEqual([{ logicalId: 'second' }])
    await vi.advanceTimersByTimeAsync(300)
    const lookedUp = next.sock().sent.filter(frame => frame.method === Methods.SessionsList)
      .flatMap(frame => (frame.params as { logicalIds?: string[] }).logicalIds ?? [])
    expect(lookedUp).not.toContain('first')
    expect(next.sessions.openSession(row('first'))!.draft).toBe('for first')
  })

  it('never labels a restored session with its checkout while the owner is loading', async () => {
    const ref = { logicalId: 'linked', cwd: '/trees/checkout', file: '/private/linked' }
    localStorage.setItem(storageKey('daemon', 'ws://127.0.0.1:8765/ws', 'views:v3'), JSON.stringify({
      v: 3, logicalTabs: [ref], viewed: ref.logicalId, drafts: {},
    }))
    const env = await connectTestPage(page, [], {}, [{ name: 'Mogu', cwd: '/p' }])
    const w = await mountSidebar()
    const label = () => w.get('[data-testid="active-row-label"]').text()
    expect(label()).not.toContain('checkout/')
    const saved = sum(ref.file, { ...ref, projectCwd: '/p', indexName: 'Saved', title: 'Saved' })

    // The history page can beat both session.open and the restored tab's title lookup.
    const lists = env.sock().sent.filter(f => f.method === Methods.SessionsList)
    for (const field of ['cwd', 'logicalIds']) {
      const request = lists.find(f => field in (f.params as object))!
      env.sock().reply(request.id!, { sessions: [saved] })
      await flush()
      expect(label()).toBe('Mogu/Saved')
    }
    await env.reply(Methods.SessionOpen, { session: { ...saved, session: 'h' } })
    await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], saved))
    expect(label()).toBe('Mogu/Saved')
    expect(env.sessions.activeTab.value?.cwd).toBe(ref.cwd)
    w.unmount()
  })

  it('limits automatic subscriptions to eight, not the number of live rows', async () => {
    const work = Array.from({ length: 210 }, (_, i) => run('run' + i, i + 10))
    const env = await connectTestPage(page, work)
    const w = await mountSidebar()
    const requests = (method: string) => env.sock().sent.filter(f => f.method === method)
    expect(requests(Methods.SessionsList).filter(r => 'logicalIds' in (r.params as object))).toEqual([])
    expect(requests(Methods.SessionOpen)).toHaveLength(0)
    expect(requests(Methods.SessionSubscribe)).toHaveLength(8)
    const entries = w.findAll('[data-testid="active-entry"]')
    expect(entries.map(el => el.attributes('title'))).toEqual(work.map(s => s.file))
    expect(entries.every(entry => !entry.element.hasAttribute('disabled'))).toBe(true)
    expect(localStorage.getItem(key)).toBeNull()
    await entries.at(-1)!.trigger('click')
    expect(requests(Methods.SessionOpen)).toHaveLength(0)
    expect(requests(Methods.SessionSubscribe)).toHaveLength(9)
    expect(requests(Methods.SessionSubscribe).at(-1)?.params).toMatchObject({ session: 'handle-run209' })
    expect(env.sessions.activeTab.value?.logicalId).toBe('run209')
    w.unmount()
  })

  it('retains unread completions beyond the subscription budget until viewed', async () => {
    const work = Array.from({ length: 8 }, (_, i) => run('task' + i, i))
    const env = await connectTestPage(page, [...work, run('last', 10)])
    const last = env.sessions.tabByLogicalId('last')!
    expect(last.summary?.session).toBe('handle-last')
    env.sock().event('sessions.live', { sessions: [...work, run('last', 11, 'waiting')] })
    await flush()
    expect(last.summary?.status).toBe('waiting')
    env.sock().event('sessions.live', { sessions: work })
    await flush()
    expect(last.unread).toBe(true)
    expect(env.sessions.sharedDraft.value).toMatchObject({ draft: '' })
    expect(env.sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(8)
    env.sessions.openSession(row('last'))
    expect(last.unread).toBe(false)
    expect(env.pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'last' })
  })

  it('keeps a saved draft when a provisional handle gains its logical ID', async () => {
    localStorage.setItem(storageKey('daemon', 'ws://127.0.0.1:8765/ws', 'views:v3'), JSON.stringify({
      v: 3, drafts: { 'logical:saved': { draft: 'unsent', at: 1 } }, logicalTabs: [],
    }))
    const handle = live('fresh', '', 'working', { phase: 'starting' })
    const env = await connectTestPage(page, [handle])
    env.sock().event('sessions.live', { sessions: [{ ...handle, logicalId: 'saved', phase: 'live' }] })
    await flush()
    expect(env.sessions.sessions.tabs.map(tab => tab.logicalId)).toEqual([undefined, 'saved'])
    expect(env.sessions.tabByLogicalId('saved')!.draft).toBe('unsent')
    expect(env.sock().methods().filter(m => m === Methods.SessionSubscribe)).toHaveLength(1)
  })

  it('does not add visited idle sessions to the live list or displace the live feed order', async () => {
    const env = await connectTestPage(page, [run('a', 30), run('b', 20)])
    const w = await mountSidebar()
    await env.reply(Methods.SessionsList, { sessions: [] })
    const titles = () => w.findAll('[data-testid="active-title"]').map(el => el.text())
    expect(titles()).toEqual(['title a', 'title b'])
    env.sock().event('sessions.live', { sessions: [run('b', 60), run('c', 1), run('a', 30)] })
    await flush()
    expect(titles()).toEqual(['title b', 'title c', 'title a'])
    env.sessions.openSession(row('d', 5))
    env.sessions.openSession(row('a'))
    await flush()
    expect(titles()).toEqual(['title b', 'title c', 'title a'])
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
  await env.reply(Methods.SessionsList, { sessions: [sum(file, { logicalId, nativeDelete, indexName: 'A', title: 'A', projectCwd: '/p' })] })
  await sidebar.get('[data-testid="history-more"]').trigger('click')
  const hiding = method === Methods.SessionsHide
  const remove = document.querySelector<HTMLButtonElement>('[data-testid="menu-delete"]')!
  expect(remove.disabled).toBe(hiding)
  if (hiding) {
    remove.click()
    expect(ui.layers).toHaveLength(0)
    document.querySelector<HTMLButtonElement>('[data-testid="menu-archive"]')!.click()
  } else {
    remove.click()
    expect(env.pending(Methods.SessionsDeletePreview)?.params).toEqual(file ? { file } : { logicalId })
    await env.reply(Methods.SessionsDeletePreview, {})
  }
  const tab = env.sessions.openSession({ logicalId, file, cwd: '/p' })!
  const dialog = ui.layers[0].props
  const ordinary = mount(ui.layers[0].component, { props: dialog })
  expect(ordinary.find('input[type="checkbox"]').exists()).toBe(false)
  ordinary.unmount()
  expect([dialog.title, dialog.message, dialog.confirm]).toEqual(hiding
    ? ['Archive this session?', 'The native history is kept. Restore the session from Archived in the session picker.', 'Archive']
    : ['Delete session?', '“A” and its file are deleted permanently.', 'Delete'])
  expect(env.sock().methods()).not.toContain(method)
  const run = dialog.run as () => Promise<void>
  const done = run()
  expect(env.pending(method)?.params).toEqual(file ? { file } : { logicalId })
  const duplicate = hiding ? undefined : run()
  expect(env.sock().methods().filter(m => m === method)).toHaveLength(1)
  await env.reply(method, {})
  await Promise.all([done, duplicate])
  expect(env.sessions.getTab(tab.id)).toBeUndefined()
  sidebar.unmount()
})

async function mountDeleteDialog() {
  const { ui, closeLayer } = await import('@/stores/ui')
  const layer = ui.layers[0]
  closeLayer()
  return mount(layer.component, { props: layer.props, attachTo: document.body })
}

it('never offers the inherited checkout on delegated rows or tabs, but keeps ordinary forks eligible', async () => {
  const env = await boot()
  const { rowTarget, tabTarget } = await import('./actions')
  const { threadRows } = await import('./history')
  const ref = { logicalId: 'child', cwd: '/tree', projectCwd: '/p', parentLogicalId: 'parent' }
  const fork = sum('/log', ref)
  const child = sum('/log', { ...ref, delegatedBy: 'parent' })
  expect(rowTarget(threadRows([fork], null)[0]).worktree).toBe('/tree')
  expect(rowTarget(threadRows([child], null)[0]).worktree).toBeUndefined()
  const tab = env.sessions.openSession({ logicalId: ref.logicalId, file: '/log', cwd: ref.cwd })!
  env.daemonStore.daemon.live = [live('h', '/log', 'idle', { ...ref, delegatedBy: 'parent' })]
  expect(tabTarget(tab, 'Child', fork)?.worktree).toBeUndefined()
})

it('cancels without deleting and only deletes the confirmed worktree on explicit choice', async () => {
  vi.useFakeTimers()
  const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }])
  const { ui } = await import('@/stores/ui')
  const sidebar = await mountSidebar()
  const cwd = '/home/u/trees/linked topic'
  const logicalId = 'linked'
  await env.reply(Methods.SessionsList, { sessions: [sum('/log', { logicalId, cwd, projectCwd: '/p', indexName: 'Topic', title: 'Topic' })] })
  async function confirm() {
    await sidebar.get('[data-testid="history-more"]').trigger('click')
    document.querySelector<HTMLButtonElement>('[data-testid="menu-delete"]')!.click()
    expect(env.pending(Methods.SessionsDeletePreview)?.params).toEqual({ logicalId })
    await env.reply(Methods.SessionsDeletePreview, {})
    return mountDeleteDialog()
  }
  const first = await confirm()
  expect(first.get('[role="dialog"]').attributes('aria-label')).toContain('Topic')
  expect(first.text()).toContain('~/trees/linked topic')
  expect(first.findAll('footer button').map(b => b.text())).toEqual(['Cancel', 'Delete'])
  expect(document.activeElement).toBe(first.get('[data-testid="confirm-cancel"]').element)
  expect(first.findAll('input[type="checkbox"]')).toHaveLength(1)
  const toggle = first.get<HTMLInputElement>('input[type="checkbox"]')
  expect(toggle.element.checked).toBe(false)
  expect(toggle.attributes('aria-label') ?? toggle.element.labels?.[0]?.textContent).toContain('Delete worktree')
  expect(first.text()).not.toMatch(/uncommitted|untracked/i)
  await toggle.setValue(true)
  expect(first.text()).toMatch(/uncommitted.*untracked.*branch/i)
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  await toggle.setValue(false)
  expect(first.text()).not.toMatch(/uncommitted|untracked/i)
  const tab = env.sessions.openSession({ logicalId, file: '/log', cwd })!
  await first.get('[data-testid="confirm-cancel"]').trigger('click')
  first.unmount()
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  expect(sidebar.find('[data-testid="active-entry"]').exists()).toBe(true)
  const second = await confirm()
  await second.get('input[type="checkbox"]').setValue(true)
  await second.get('[data-testid="confirm-yes"]').trigger('click')
  second.unmount()
  expect(sidebar.find('[data-testid="history-more"]').exists()).toBe(false)
  expect(sidebar.find('[data-testid="active-entry"]').exists()).toBe(false)
  expect(ui.toasts).toHaveLength(0)
  expect(env.pending(Methods.SessionsDelete)?.params).toEqual({ logicalId, removeWorktree: cwd })
  await env.reply(Methods.SessionsDelete, {})
  expect(env.sessions.getTab(tab.id)).toBeUndefined()
  expect(ui.toasts.at(-1)).toMatchObject({ level: 'warning', text: 'Session deleted, worktree not removed' })
  sidebar.unmount()
})

it('cancels on daemon change and keeps the archived deleteAll target fixed through confirmation', async () => {
  const env = await boot()
  const { connection } = await import('@/stores/connection')
  const { askDelete, tabTarget } = await import('./actions')
  const { ui } = await import('@/stores/ui')
  const { language } = await import('@/lib/i18n')
  language.value = 'zh'
  const logicalId = 'old'
  const tab = env.sessions.openSession({ logicalId, file: '/log', cwd: '/tree' })!
  env.daemonStore.daemon.live = [live('h', '/log', 'idle', { logicalId, hidden: true, deleteAll: 'members', projectCwd: '/p', cwd: '/tree' })]
  const target = tabTarget(tab, 'A')!
  askDelete(target)
  await env.reply(Methods.SessionsDeletePreview, {})
  const stale = await mountDeleteDialog()
  await stale.get('input[type="checkbox"]').setValue(true)
  connection.generation++
  await stale.get('[data-testid="confirm-yes"]').trigger('click')
  stale.unmount()
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  expect(ui.toasts).toHaveLength(0)
  askDelete(target)
  expect(env.pending(Methods.SessionsDeletePreview)?.params).toEqual({ archivedId: logicalId, deleteAll: 'members' })
  await env.reply(Methods.SessionsDeletePreview, {})
  const dialog = await mountDeleteDialog()
  expect(dialog.get('label').text()).toBe('删除工作树')
  expect(dialog.text()).toContain('子线程')
  expect(dialog.get('[data-testid="confirm-yes"]').text()).toBe('全部删除')
  await dialog.get('input[type="checkbox"]').setValue(true)
  expect(dialog.text()).toMatch(/未提交.*未跟踪.*Git 分支保留/)
  target.logicalId = 'other'
  target.worktree = '/other'
  await dialog.get('[data-testid="confirm-yes"]').trigger('click')
  dialog.unmount()
  expect(env.pending(Methods.SessionsDelete)?.params).toEqual({ archivedId: logicalId, deleteAll: 'members', removeWorktree: '/tree' })
  await env.reply(Methods.SessionsDelete, { worktreeRemoved: true })
  await flush()
  expect(ui.toasts.at(-1)?.level).toBe('success')
  expect(env.sessions.getTab(tab.id)).toBeUndefined()
})

it.each(['hide_only', 'delete_referenced'])('confirms all histories and offers hiding separately for %s', async (reason) => {
  const env = await boot([], { })
  const { askDelete, tabTarget } = await import('./actions')
  const { ui } = await import('@/stores/ui')
  const { daemon } = await import('@/stores/daemon')
  const logicalId = 'mixed'
  const tab = env.sessions.openSession({ logicalId, file: '', cwd: '/p' })!
  daemon.live = [live('handle', '', 'idle', { logicalId, deleteAll: 'members', projectCwd: '/root' })]
  askDelete(tabTarget(tab, 'A'))
  await env.reply(Methods.SessionsDeletePreview, {})
  const dialog = await mountDeleteDialog()
  expect(dialog.text()).toContain('all native histories')
  expect(dialog.text()).toContain('subthreads')
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  await dialog.get('[data-testid="confirm-yes"]').trigger('click')
  dialog.unmount()
  const request = env.pending(Methods.SessionsDelete)!
  expect(request.params).toEqual({ logicalId, deleteAll: 'members' })
  env.sock().push({ id: request.id, error: { code: 'unavailable', reason, message: 'refused' } })
  await flush()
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
