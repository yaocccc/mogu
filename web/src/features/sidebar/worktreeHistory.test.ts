import { afterEach, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { Events, Methods } from '@/protocol/types'
import { bootTestPage, flush, snapshot } from '../../../tests/helpers'

enableAutoUnmount(afterEach)
afterEach(() => { vi.useRealTimers() })

const project = { name: 'P', cwd: '/p' }
const plain = { cwd: '', indexed: true, limit: 20 }
const linked = { cwd: '/trees/linked', projectCwd: '/p' }

async function boot(projects = [project]) {
  vi.useFakeTimers()
  const env = await bootTestPage({}, { projects })
  const { ui } = await import('@/stores/ui')
  ui.sidebarHidden = true
  mount((await import('@/shell/AppShell.vue')).default, { shallow: true })
  return env
}

it('renders project history and unpublished activity by recorded ownership without Git discovery', async () => {
  const env = await boot()
  expect(env.pending(Methods.WorktreesList)).toBeUndefined()
  const cwd = '/trees/\x1b[31mfeature\x1b[0m\u202e'
  const w = mount((await import('./Sidebar.vue')).default)
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual(plain)
  const live = { cwd, projectCwd: '/p', status: 'working', phase: 'live', file: '', nativeId: '', indexName: '', nativeName: '', title: '', modified: 1 }
  env.sock().event(Events.SessionsLive, { sessions: [
    { ...live, session: 'a', indexName: 'Unpublished', title: 'Unpublished' },
    { ...live, session: 'b', indexName: 'Later page', title: 'Later page', logicalId: 'busy', availability: 'available' },
    { ...live, session: 'c', indexName: 'Nested', title: 'Nested', projectCwd: '/other' },
    { ...live, session: 'd', indexName: 'Hidden', title: 'Hidden', hidden: true },
  ] })
  const saved = { cwd, projectCwd: '/p', modified: 1, file: '', nativeId: '', indexName: 'Saved', nativeName: '', title: 'Saved', logicalId: 'linked-id' }
  await env.reply(Methods.SessionsList, {
    sessions: [{ ...saved, cwd: '/p', indexName: 'Root', title: 'Root', logicalId: 'project-id' }, saved], next: 'more',
  })
  const entries = w.findAll('.mg-sidebar-entry')
  expect(entries.map(e => e.get('[data-testid$="-title"]').text())).toEqual(['Unpublished', 'Later page', 'Nested', 'Root', 'Saved'])
  expect(entries.map(e => e.get('.row-label').text())).toEqual(['P/Unpublished', 'P/Later page', 'other/Nested', 'P/Root', 'P/Saved'])
  await entries[4].trigger('click')
  expect(env.pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'linked-id' })
  expect(env.workspace.workspace.cwd).toBe('/p')
})

it('retains the workspace cursor on refresh and accepts pages across draft target changes', async () => {
  const env = await boot()
  const w = mount((await import('./Sidebar.vue')).default)
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual(plain)
  const row = { ...linked, logicalId: 'a', file: '', indexName: 'Old', nativeName: '', title: 'Old', modified: 1 }
  await env.reply(Methods.SessionsList, { sessions: [row], next: 'second' })
  env.sock().event(Events.SessionsChanged, {})
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual(plain)
  await env.reply(Methods.SessionsList, { sessions: [row], next: 'second' })
  await w.get('[data-testid="recent-load-more"]').trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...plain, cursor: 'second' })
  env.workspace.selectProject({ name: 'Next', cwd: '/next' })
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...plain, cursor: 'second' })
  await env.reply(Methods.SessionsList, { sessions: [{ ...row, cwd: '/next', projectCwd: '/next', logicalId: 'b', indexName: 'Next page', title: 'Next page' }] })
  expect(w.findAll('[data-testid="history-title"]').map(el => el.text())).toEqual(['Old', 'Next page'])
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  expect(env.sock().methods()).not.toContain(Methods.WorktreesList)
})

function saved(title: string, cwd: string, projectCwd?: string) {
  return { indexName: title, nativeName: '', title, logicalId: 'id-' + title, cwd, projectCwd, modified: 1, file: '', nativeId: '' }
}

it('remembers only open project groups and drops removed projects on the next toggle', async () => {
  const q = { name: 'Q', cwd: '/q' }
  const env = await boot([project, q])
  const { loadPref, savePref } = await import('@/stores/prefs')
  savePref('sidebar.groupBy', 'project')
  const w = mount((await import('./Sidebar.vue')).default)
  const toggles = () => w.findAll('[data-testid="project-toggle"]')
  const open = () => toggles().filter(t => t.attributes('aria-expanded') === 'true').map(t => t.text())
  const cached = () => loadPref<string[]>('sidebar.openProjects', [])
  expect(open()).toEqual([])
  await toggles()[0].trigger('click')
  expect(open()).toEqual(['P'])
  expect(cached()).toHaveLength(1)
  const [removed] = cached()
  env.sock().event(Events.ProjectsChanged, { projects: [q, { name: 'Alias', cwd: project.cwd }] })
  await vi.advanceTimersByTimeAsync(200)
  expect(toggles().map(t => t.text())).toEqual(['Q', 'Alias'])
  expect(open()).toEqual([])
  await toggles()[0].trigger('click')
  expect(open()).toEqual(['Q'])
  expect(cached()).toHaveLength(1)
  expect(cached()).not.toContain(removed)
  await toggles()[0].trigger('click')
  expect(cached()).toEqual([])
})

async function grouped(global: ReturnType<typeof saved>[], roots: Record<string, ReturnType<typeof saved>[]>, paged = true) {
  const env = await boot(Object.keys(roots).map(cwd => ({ cwd, name: cwd.slice(1).toUpperCase() })))
  const w = mount((await import('./Sidebar.vue')).default)
  const requests = () => env.sock().sent.filter(f => f.method === Methods.SessionsList).map(f => f.params)
  await vi.advanceTimersByTimeAsync(200)
  expect(requests()).toEqual([plain])
  await env.reply(Methods.SessionsList, { sessions: global, next: paged ? 'global-next' : undefined })
  await w.get('[data-testid="project-button"]').trigger('click')
  document.querySelector<HTMLButtonElement>('[data-testid="group-project"]')!.click()
  await vi.advanceTimersByTimeAsync(200)
  for (const _ of Object.keys(roots)) {
    const params = env.pending(Methods.SessionsList)?.params as { projectCwd?: string } | undefined
    if (!params?.projectCwd) break
    await env.reply(Methods.SessionsList, { sessions: roots[params.projectCwd], next: paged ? params.projectCwd + '-next' : undefined })
  }
  for (const toggle of w.findAll('[data-testid="project-toggle"]')) await toggle.trigger('click')
  const section = (name: string) => w.findAll('section').find(s => s.find('[data-testid="project-toggle"]').text() === name)!
  const titles = (name: string) => section(name).findAll('[data-testid="history-title"]').map(el => el.text())
  const more = async (name: string) => {
    await section(name).get('[data-testid="recent-load-more"]').trigger('click')
    await vi.advanceTimersByTimeAsync(200)
  }
  return { env, w, requests, section, titles, more }
}

async function firstSend(paged: boolean) {
  const past = { ...saved('Past', '/p'), modified: 20 }
  const { env, section } = await grouped([past], { '/p': [past] }, paged)
  const titles = () => section('P').findAll('[data-testid$="-title"]').map(el => el.text())
  const first = { ...saved('First', '/p'), modified: 30, session: 'new', phase: 'live', status: 'working' }
  const { loadPreview } = await import('@/stores/modelPreviews')
  const draft = env.sessions.newDraft('/p')
  const loading = loadPreview(draft)
  await env.reply(Methods.ModelsPreview, { routes: [{ backendId: 'test', routeId: 'r', available: true, model: 'm' }] })
  await loading
  const sending = env.sessions.send(draft.id, 'First')
  await flush()
  await env.reply(Methods.SessionNew, { session: { ...first, status: 'idle' } })
  expect(titles()).toEqual(['First', 'Past'])
  await env.reply(Methods.SessionSubscribe, snapshot('new', 1, [], { cwd: '/p', logicalId: first.logicalId, activeRoute: 'r' }))
  expect(titles()).toEqual(['First', 'Past'])
  const op = { operationId: draft.receipt!.operationId, logicalId: first.logicalId }
  await env.reply(Methods.SessionSubmit, { ...op, state: 'send_attempting' })
  expect(await sending).toBe(true)
  expect(titles()).toEqual(['First', 'Past'])
  return { env, section, titles, first, past, op }
}

it('stops showing a first send as working when its turn ends without a known result', async () => {
  const { env, section, op } = await firstSend(false)
  const state = () => section('P').get('[data-testid="active-entry"]').attributes('data-state')
  env.sock().event(Events.SessionOperationChanged, { ...op, state: 'accepted', seq: 1 })
  await flush()
  expect(state()).toBe('working')
  env.sock().event(Events.SessionOperationChanged, { ...op, state: 'accepted', reason: 'terminal_unknown', seq: 2 })
  await flush()
  expect(state()).toBe('')
})

it.each([true, false])('keeps a first send at the top as it gains a native identity (paged: %s)', async paged => {
  const { env, titles, first, past } = await firstSend(paged)
  const running = { ...first, availability: 'available' }
  const older = { ...running, ...saved('Older work', '/p'), session: 'older', modified: 10 }
  for (const row of [first, running]) {
    env.sock().event(Events.SessionsLive, { sessions: [older, row] })
    await vi.advanceTimersByTimeAsync(0)
    expect(titles()).toEqual(['First', 'Past', 'Older work'])
  }
  env.sock().event(Events.SessionsChanged, {})
  await vi.advanceTimersByTimeAsync(200)
  for (const _ of [1, 2]) await env.reply(Methods.SessionsList, { sessions: [running, past], next: paged ? 'more' : undefined })
  expect(titles()).toEqual(['First', 'Past', 'Older work'])
  // A later live update must not move a published session or add a second row.
  env.sock().event(Events.SessionsLive, { sessions: [older, { ...running, modified: 5 }] })
  await vi.advanceTimersByTimeAsync(0)
  expect(titles()).toEqual(['First', 'Past', 'Older work'])
})

it('keeps the first response in place during a deletion refresh with a pending title', async () => {
  const first = { ...saved('First', '/p'), modified: 30, availability: 'available' }
  const past = { ...saved('Past', '/p'), modified: 20 }
  const removed = { ...saved('Delete', '/p'), file: '/p/delete' }
  const page = [first, past, removed]
  const { env, section } = await grouped(page, { '/p': page })
  const titles = () => section('P').findAll('[data-testid$="-title"]').map(el => el.text())
  // Live activity can lag the indexed page. The page still owns the position.
  env.sock().event(Events.SessionsLive, { sessions: [{ ...first, modified: 10, session: 'new', phase: 'live', status: 'working' }] })
  await vi.advanceTimersByTimeAsync(0)
  expect(titles()).toEqual(['First', 'Past', 'Delete'])
  const { deleteSession } = await import('./actions')
  const deleting = deleteSession(removed)
  await env.reply(Methods.SessionsDelete, {})
  await deleting
  expect(titles()).toEqual(['First', 'Past'])
  const updated = { ...first, modified: 31 }
  const cold = saved('Cold', '/p')
  for (const pending of [true, false]) {
    env.sock().event(Events.SessionsChanged, {})
    await vi.advanceTimersByTimeAsync(200)
    const sessions = [updated, past, pending ? { ...cold, title: '', indexName: '' } : cold]
    for (const _ of [1, 2]) await env.reply(Methods.SessionsList, { sessions, titlesPending: pending })
    expect(titles()).toEqual(pending ? ['First', 'Past'] : ['First', 'Past', 'Cold'])
  }
})

it('previews and pages each project independently even when absent from global page one', async () => {
  const rows = (root: string) => Array.from({ length: 6 }, (_, i) => saved(root + i, root, root))
  const p = rows('/p'), q = rows('/q')
  const { env, requests, titles, more } = await grouped(p, { '/p': p, '/q': q })
  expect(titles('Q')).toHaveLength(5)
  expect(titles('P')).toHaveLength(5)
  const scope = (projectCwd: string) => ({ projectCwd, indexed: true, limit: 20 })
  expect(requests().slice(1)).toHaveLength(2)
  expect(requests()).toEqual(expect.arrayContaining([scope('/p'), scope('/q')]))
  await more('Q')
  expect(titles('Q').sort()).toEqual(q.map(row => row.title))
  expect(titles('P')).toHaveLength(5)
  expect(requests()).toHaveLength(3)
  await more('Q')
  expect(requests().slice(3)).toEqual([{ ...scope('/q'), cursor: '/q-next' }])
  await env.reply(Methods.SessionsList, { sessions: [saved('Older Q', '/q', '/q')] })
  expect(titles('Q')).toContain('Older Q')
  expect(titles('P')).not.toContain('Older Q')
})

it('keeps legacy worktrees in one actionless No project section across global pages', async () => {
  const child = saved('Linked', linked.cwd, linked.projectCwd)
  const loose = [saved('Old', '/trees/old'), saved('Self', '/trees/self', '/trees/self')]
  const { env, w, section, titles, more, requests } = await grouped([child, ...loose], { '/p': [child] })
  const check = (names: string[]) => {
    expect(w.findAll('[data-testid="project-toggle"]').map(el => el.text()).sort()).toEqual(['No project', 'P'])
    expect(titles('P')).toEqual(['Linked'])
    expect(section('P').get('.row-label').text()).toBe('Linked')
    expect(titles('No project').sort()).toEqual(names)
    expect(section('No project').find('[data-testid="project-actions"]').exists()).toBe(false)
    expect(section('No project').find('[data-testid="project-new-session"]').exists()).toBe(false)
    expect(env.sock().methods()).not.toContain(Methods.WorktreesList)
  }
  check(['Old', 'Self'])
  expect(requests()).toHaveLength(2)
  await more('No project')
  expect(requests().slice(2)).toEqual([{ ...plain, cursor: 'global-next' }])
  await env.reply(Methods.SessionsList, { sessions: [saved('Older', '/trees/older', '/trees/older')] })
  check(['Old', 'Older', 'Self'])
})

it('looks past registered-only pages for No project without advancing the status list', async () => {
  const first = saved('Recent', '/p')
  const { env, w, titles, more } = await grouped([first], { '/p': [first] })
  await more('No project')
  await env.reply(Methods.SessionsList, { sessions: [saved('Another', '/p')], next: 'older' })
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...plain, cursor: 'older' })
  await env.reply(Methods.SessionsList, { sessions: [saved('Legacy', '/trees/topic')] })
  expect(titles('No project')).toEqual(['Legacy'])
  expect(titles('P')).toEqual(['Recent'])
  await w.get('[data-testid="project-button"]').trigger('click')
  document.querySelector<HTMLButtonElement>('[data-testid="group-status"]')!.click()
  await vi.advanceTimersByTimeAsync(200)
  expect(w.findAll('[data-testid="history-title"]').map(el => el.text())).toEqual(['Recent'])
  await w.get('[data-testid="recent-load-more"]').trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...plain, cursor: 'global-next' })
})

it('uses recorded ownership when a saved checkout also matches the project query', async () => {
  const child = saved('Child', '/tree', '/p')
  const { env, titles, requests } = await grouped([child], { '/p': [child], '/tree': [child, saved('Root', '/tree')] })
  expect(titles('P')).toEqual(['Child'])
  expect(titles('TREE')).toEqual(['Root'])
  env.sock().event(Events.ProjectsChanged, { projects: [{ name: 'TREE', cwd: '/tree' }] })
  await vi.advanceTimersByTimeAsync(200)
  expect(titles('No project')).toEqual(['Child'])
  expect(titles('TREE')).toEqual(['Root'])
  expect(requests()).toHaveLength(3)
})

it('keeps separate controls for aliases of one saved directory without duplicating history', async () => {
  const row = saved('Only once', '/p')
  const { env, w, section, titles, requests } = await grouped([row], { '/p': [row] })
  env.sock().event(Events.ProjectsChanged, { projects: [project, { name: 'Alias', cwd: '/p' }] })
  await vi.advanceTimersByTimeAsync(200)
  expect(titles('P')).toEqual(['Only once'])
  const alias = section('Alias').get('[data-testid="project-toggle"]')
  expect(alias.attributes('aria-expanded')).toBe('false')
  await alias.trigger('click')
  expect(titles('Alias')).toEqual([])
  expect(w.findAll('[data-testid="project-actions"]')).toHaveLength(2)
  expect(requests()).toHaveLength(2)
  await section('Alias').get('[data-testid="project-new-session"]').trigger('click')
  expect(env.pending(Methods.ProjectsUse)?.params).toEqual({ name: 'Alias', cwd: '/p' })
})

it('shows linked activity while titles are pending', async () => {
  const env = await boot()
  const w = mount((await import('./Sidebar.vue')).default)
  await vi.advanceTimersByTimeAsync(200)
  const running = { ...linked, logicalId: 'run', file: '', nativeId: '', indexName: '', nativeName: '', title: '', availability: 'available', modified: 1 }
  env.sock().event(Events.SessionsLive, { sessions: [
    { ...running, session: 'a', status: 'working', phase: 'live', indexName: 'In progress', title: 'In progress' },
  ] })
  await env.reply(Methods.SessionsList, { titlesPending: true, sessions: [running] })
  expect(w.get('[data-testid="active-title"]').text()).toBe('In progress')
  expect(w.get('.mg-sidebar-entry .row-label').text()).toBe('P/In progress')
})

it('refreshes an idle parked title from the workspace, not a guest with the same ID', async () => {
  const env = await boot()
  const { daemon } = await import('@/stores/daemon')
  const { activeHosts } = await import('@/stores/active')
  const { daemons, chatId } = await import('@/stores/daemons')
  const { connection } = env.connection
  daemons.current = 'workspace'
  env.workspace.pinWorkspace(connection.url, false)
  connection.url = 'ws://guest/ws'
  const row = saved('Old', '/p')
  const native = { ...saved('Latest', '/p'), indexName: '', nativeName: 'Latest' }
  const host = { url: connection.url, status: 'online' as const, working: 0, waiting: 0 }
  activeHosts.set(chatId(), host)
  const list = { info: daemon.info!, projects: [project], viewed: 'logical:' + row.logicalId,
    rows: [{ ...row, title: 'Old', session: '', unread: false }, { ...native, session: '', unread: true }] }
  activeHosts.set(daemons.current, { ...host, list })
  activeHosts.set('other', { ...host, list: { ...list, rows: [{ ...list.rows[0], indexName: 'Other', title: 'Other' }] } })
  const pinned = env.workspace.pinned.value!
  const background = vi.fn().mockResolvedValue({ sessions: [row, { ...native, nativeName: 'Stale', title: 'Stale' }] })
  pinned.call = background
  const w = mount((await import('./Sidebar.vue')).default)
  const titles = () => w.findAll('[data-testid="active-title"]').map(title => title.text())
  await vi.advanceTimersByTimeAsync(200)
  expect(titles()).toEqual(['Old', 'Latest', 'Other'])
  background.mockResolvedValue({ sessions: [{ ...row, indexName: 'Renamed', title: 'Renamed' }] })
  pinned.historyVersion++
  await vi.advanceTimersByTimeAsync(200)
  expect(titles()).toEqual(['Renamed', 'Latest', 'Other'])
})

it('keeps a remote group expanded when its daemon becomes the workspace, without remote actions', async () => {
  const env = await boot()
  const { daemon } = await import('@/stores/daemon')
  const { activeHosts } = await import('@/stores/active')
  const { daemons, chatId } = await import('@/stores/daemons')
  const { savePref } = await import('@/stores/prefs')
  savePref('sidebar.groupBy', 'project')
  const host = { status: 'online' as const, working: 0, waiting: 0 }
  activeHosts.set(chatId(), { ...host, url: env.connection.connection.url })
  activeHosts.set('remote', { ...host, url: 'ws://remote/ws', list: {
    info: daemon.info!, projects: [project], viewed: 'logical:remote-session',
    rows: [{ logicalId: 'remote-session', title: 'Remote', session: '', file: '', cwd: '/p', unread: false }],
  } })
  const w = mount((await import('./Sidebar.vue')).default)
  const headings = () => w.findAll('[data-testid="project-heading"]')
  const remote = headings()[1]
  expect(remote.find('[data-testid="project-actions"]').exists()).toBe(false)
  await remote.get('[data-testid="project-toggle"]').trigger('click')
  expect(remote.get('[data-testid="project-toggle"]').attributes('aria-expanded')).toBe('true')
  expect(headings()[0].get('[data-testid="project-toggle"]').attributes('aria-expanded')).toBe('false')
  daemons.current = 'remote'
  await vi.advanceTimersByTimeAsync(200)
  expect(headings()[0].get('[data-testid="project-toggle"]').attributes('aria-expanded')).toBe('true')
})

it('uses only the pinned socket for history, ignoring guest reconnects', async () => {
  const env = await boot()
  const { connection } = env.connection
  env.workspace.pinWorkspace(connection.url, false)
  connection.url = 'ws://guest/ws'
  const background = vi.fn().mockResolvedValue({ sessions: [] })
  env.workspace.pinned.value!.call = background
  const w = mount((await import('./Sidebar.vue')).default)
  await vi.advanceTimersByTimeAsync(200)
  connection.generation++
  await vi.advanceTimersByTimeAsync(200)
  expect(background.mock.calls).toEqual([[Methods.SessionsList, plain]])
  expect(env.pending(Methods.WorktreesList)).toBeUndefined()
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  w.unmount()
  env.workspace.pinned.value!.historyVersion++
  await vi.advanceTimersByTimeAsync(200)
  expect(background).toHaveBeenCalledTimes(1)
})
