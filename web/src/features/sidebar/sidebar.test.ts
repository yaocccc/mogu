import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { Methods } from '@/protocol/types'
import { flush, info, snapshot } from '../../../tests/helpers'
import { sum, live, boot, mountSidebar, cleanupSidebar } from '../../../tests/sidebar-helpers'
import { GAUGE_WIDTH, barFillPercent, visibleBars } from './history'

afterEach(cleanupSidebar)

describe('project selection', () => {
  it('starts on the remembered project, else the first, and keeps it by identity on changes', async () => {
    const a = { name: 'A', cwd: '/a', lastUsed: 2 }
    const b = { name: 'B', cwd: '/b', lastUsed: 1 }
    let env = await boot([a, b])
    expect(env.workspace.workspace.project).toEqual({ name: 'A', cwd: '/a' })
    env.workspace.selectProject(b)
    // Another client uses A and renames nothing: the list reorders, we stay on B.
    env.sock().event('projects.changed', { projects: [{ ...a, lastUsed: 3 }, b] })
    await flush()
    expect(env.workspace.workspace.project).toEqual({ name: 'B', cwd: '/b' })
    expect(env.workspace.workspace.cwd).toBe('/b')
    // Renamed elsewhere: the same directory is followed.
    env.sock().event('projects.changed', { projects: [a, { name: 'B2', cwd: '/b' }] })
    await flush()
    expect(env.workspace.workspace.project).toEqual({ name: 'B2', cwd: '/b' })

    // A new page of the same daemon remembers the last choice of this browser.
    const remembered = JSON.parse(JSON.stringify(localStorage))
    env = await boot([a, { name: 'B2', cwd: '/b' }])
    expect(env.workspace.workspace.project).toEqual({ name: 'A', cwd: '/a' }) // storage was cleared by boot
    for (const [k, v] of Object.entries(remembered)) localStorage.setItem(k, v as string)
    env.workspace.workspace.project = null
    env.workspace.reconcileWorkspace()
    expect(env.workspace.workspace.project).toEqual({ name: 'B2', cwd: '/b' })
  })


})

describe('Sidebar component', () => {
  it('shows one row per session and exposes new drafts even in empty projects', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'Tools', cwd: '/p' }, { name: 'Docs', cwd: '/docs' }])
    const w = await mountSidebar()
    env.sock().event('sessions.live', { sessions: [live('h', '/ask', 'waiting', { logicalId: 'ask', title: 'Question' })] })
    await env.reply(Methods.SessionsList, { sessions: [sum('/ask', { logicalId: 'ask', indexName: 'Question', title: 'Question' }), sum('/old', { indexName: 'Earlier', title: 'Earlier' })] })
    await nextTick()
    const top = w.get('[data-testid="sidebar-top"]')
    expect(top.find('[data-testid="daemon-button"]').exists()).toBe(true)
    expect(top.find('[data-testid="hide-sidebar"]').exists()).toBe(false)
    expect(top.get('[data-testid="open-resume"]').attributes('aria-label')).toBe('Resume a session')
    expect(w.findAll('.mg-sidebar-entry')).toHaveLength(2)
    expect(w.get('[data-testid="active"]').text()).toContain('Question')
    expect(w.get('[data-testid="active-row"]').find('[data-testid="history-more"]').exists()).toBe(true)
    expect(w.get('[data-testid="recent-list"]').text()).toContain('Earlier')
    await w.get('[data-testid="project-button"]').trigger('click')
    document.querySelector<HTMLButtonElement>('[data-testid="group-project"]')!.click()
    await nextTick()
    const { loadPref } = await import('@/stores/prefs')
    expect(loadPref('sidebar.groupBy', '')).toBe('project')
    expect(w.get('[data-testid="projects-fold"]').find('svg').exists()).toBe(true)
    expect(w.findAll('[data-testid="project-toggle"]').map(el => el.text())).toEqual(['Tools', 'Docs'])
    expect(w.find('[data-testid="projects-add"]').exists()).toBe(true)
    env.sessions.startDraft()
    env.sessions.activeTab.value!.draft = 'keep this'
    await w.findAll('[data-testid="project-new-session"]')[1].trigger('click')
    expect(env.sessions.activeTab.value).toMatchObject({ cwd: '/docs', draft: 'keep this' })
    expect(w.findAll('[data-testid="project-toggle"]').filter(t => t.attributes('aria-expanded') === 'true')
      .map(t => t.text())).toEqual(['Docs'])
    w.unmount()
  })

  it('uses daemon title and explicit indexName without guessing placeholders or recomputing from firstMessage', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot()
    const w = await mountSidebar()
    const longName = '🌱'.repeat(101)
    const clipped = '🌱'.repeat(99) + '…'
    await env.reply(Methods.SessionsList, { total: 5, sessions: [
      sum('/a', { logicalId: 'a', indexName: 'New session', title: 'New session', firstMessage: longName }),
      sum('/b', { logicalId: 'b', indexName: longName, title: longName }),
      sum('/c', { logicalId: 'c', title: clipped, firstMessage: longName }),
      sum('/d', { logicalId: 'd', indexName: 'd', title: 'd' }),
      sum('/e', { logicalId: 'e', title: '', firstMessage: 'search only' }),
    ] })
    expect(w.findAll('[data-testid="history-title"]').map(item => item.text()))
      .toEqual(['New session', longName, clipped, 'd', 'Untitled session'])
    w.unmount()
  })

  it('prefers explicit indexName over native updates and keeps history/live caches fresh', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }])
    const w = await mountSidebar()
    const allTitles = () => w.findAll('[data-testid="active-title"], [data-testid="history-title"]').map(item => item.text())
    const s = sum('/s', { logicalId: 's', title: 'First message' })
    env.sock().event('sessions.live', { sessions: [live('h', '/s', 'working', { logicalId: 's', title: 'First message' })] })
    await env.reply(Methods.SessionsList, { sessions: [s] })
    expect(allTitles()).toEqual(['First message'])

    // Live native update beats older history title when neither has an explicit indexName.
    env.sock().event('sessions.live', { sessions: [live('h', '/s', 'working', { logicalId: 's', nativeName: 'Native', title: 'Native' })] })
    await flush()
    expect(allTitles()).toEqual(['Native'])

    // Explicit indexName from history beats a live native update without indexName.
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(200)
    await env.reply(Methods.SessionsList, { sessions: [{ ...s, indexName: 'Alias', nativeName: 'Native', title: 'Alias' }] })
    expect(allTitles()).toEqual(['Alias'])

    // A later native-only update on sessions.live must not overwrite the explicit indexName.
    env.sock().event('sessions.live', { sessions: [live('h', '/s', 'working', { logicalId: 's', nativeName: 'Native 2', title: 'Native 2' })] })
    await flush()
    expect(allTitles()).toEqual(['Alias'])

    // A newer explicit indexName on sessions.live supersedes stale history.
    env.sock().event('sessions.live', { sessions: [live('h', '/s', 'working', { logicalId: 's', indexName: 'Live Alias', title: 'Live Alias' })] })
    await flush()
    expect(allTitles()).toEqual(['Live Alias'])

    // Once parked idle, a refreshed history rename updates the cached tab title; a native-only history update does not clear indexName.
    env.sock().event('sessions.live', { sessions: [] })
    await flush()
    expect(allTitles()).toEqual(['Live Alias'])
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(200)
    await env.reply(Methods.SessionsList, { sessions: [{ ...s, nativeName: 'Native 3', title: 'Native 3' }] })
    expect(allTitles()).toEqual(['Live Alias'])
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(200)
    await env.reply(Methods.SessionsList, { sessions: [{ ...s, indexName: 'Renamed Parked', title: 'Renamed Parked' }] })
    expect(allTitles()).toEqual(['Renamed Parked'])

    // Temporary echo is used only while no daemon title/transcript exists, never recomputing from snapshot items.
    const draft = env.sessions.newDraft('/p')
    draft.pending = '🌱'.repeat(100)
    expect(env.sessions.tabTitle(draft)).toBe('🌱'.repeat(100))
    draft.pending += '🌱'
    expect(env.sessions.tabTitle(draft)).toBe('🌱'.repeat(99) + '…')
    draft.logicalId = 'empty-daemon'
    await flush()
    expect(allTitles()).toContain('🌱'.repeat(99) + '…')
    draft.snapshot = snapshot('h-empty', 1, [{ id: 'u1', role: 'user', text: 'Hidden from daemon title' }], { logicalId: 'empty-daemon', title: '' })
    expect(env.sessions.tabTitle(draft)).toBe('Untitled session')
    await flush()
    expect(allTitles()).toContain('Untitled session')
    expect(allTitles()).not.toContain('🌱'.repeat(99) + '…')
    w.unmount()
  })

  it('publishes whole recent pages, retaining known titles through a pending refresh', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { })
    const w = mount((await import('./Sidebar.vue')).default)
    const titles = () => w.findAll('[data-testid="history-title"]').map(item => item.text())
    const refresh = async () => {
      env.sock().event('sessions.changed', {})
      await vi.advanceTimersByTimeAsync(200)
    }
    await vi.advanceTimersByTimeAsync(200)
    const cold = { total: 3, next: 'two', titlesPending: true, sessions: [sum('/a', { logicalId: 'a', indexName: 'Known', title: 'Known' }), sum('/b', { logicalId: 'b' })] }
    await env.reply(Methods.SessionsList, cold)
    expect(w.find('[data-testid="history-skeleton"]').exists()).toBe(true)
    expect(titles()).toEqual([])
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    env.sock().event('sessions.live', { sessions: [
      live('h1', '/unnamed', 'working'),
      live('h2', '/active', 'working', { title: 'In progress' }),
    ] })
    await flush()
    expect(titles()).toEqual([])
    expect(w.get('[data-testid="active"]').text()).toContain('In progress')
    env.sock().event('sessions.live', { sessions: [] })
    const warm = { ...cold, titlesPending: false, sessions: [cold.sessions[0], { ...cold.sessions[1], title: 'Resolved', firstMessage: 'Resolved' }] }
    await refresh()
    expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ cwd: '' })
    await env.reply(Methods.SessionsList, warm)
    expect(titles()).toEqual(['Known', 'Resolved'])
    await refresh()
    await env.reply(Methods.SessionsList, cold)
    expect(titles()).toEqual(['Known', 'Resolved'])
    await refresh()
    await env.reply(Methods.SessionsList, warm)
    const button = w.get('[data-testid="recent-load-more"]')
    await button.trigger('click')
    const last = sum('/c', { logicalId: 'c' })
    await env.reply(Methods.SessionsList, { total: 3, titlesPending: true, sessions: [last] })
    expect(titles()).toEqual(['Known', 'Resolved'])
    expect(button.attributes('disabled')).toBeDefined()
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    await refresh()
    await env.reply(Methods.SessionsList, warm)
    expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ cursor: 'two' })
    await env.reply(Methods.SessionsList, { total: 3, sessions: [{ ...last, indexName: 'Ready', title: 'Ready' }] })
    expect(titles()).toEqual(['Known', 'Resolved', 'Ready'])
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    // A different native version cannot inherit the old title.
    await refresh()
    await env.reply(Methods.SessionsList, { total: 1, titlesPending: true, sessions: [{ ...cold.sessions[1], modified: 2 }] })
    expect(titles()).toEqual([])
    await refresh()
    await env.reply(Methods.SessionsList, { total: 1, sessions: [{ ...cold.sessions[1], modified: 2 }] })
    expect(titles()).toEqual(['Untitled session'])
    w.unmount()
  })

  it('keeps the remaining rows visible through deletion and background title resolution', async () => {
    vi.useFakeTimers()
    const env = await boot()
    const { deleteSession } = await import('./actions')
    const w = await mountSidebar()
    const titles = () => w.findAll('[data-testid="history-title"]').map(item => item.text())
    const a = sum('/a', { logicalId: 'a', indexName: 'Delete me', title: 'Delete me' })
    const b = sum('/b', { logicalId: 'b', indexName: 'Keep me', title: 'Keep me' })
    const c = sum('/c', { logicalId: 'c' })
    const before = { sessions: [a, b], next: 'two' }
    await env.reply(Methods.SessionsList, before)
    // A refresh already in flight at deletion must not put the row back.
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(200)
    expect(env.pending(Methods.SessionsList)).toBeDefined()
    const deleting = deleteSession({ ...a, title: 'Delete me' })
    await nextTick()
    expect(titles()).toEqual(['Keep me'])
    env.sock().event('sessions.changed', {})
    await env.reply(Methods.SessionsDelete, {})
    await deleting
    await vi.advanceTimersByTimeAsync(200)
    expect(titles()).toEqual(['Keep me'])
    await env.reply(Methods.SessionsList, before)
    expect(titles()).toEqual(['Keep me'])
    await env.reply(Methods.SessionsList, { sessions: [b, c], titlesPending: true })
    expect(titles()).toEqual(['Keep me'])
    expect(w.find('[data-testid="history-skeleton"]').exists()).toBe(false)
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(200)
    await env.reply(Methods.SessionsList, { sessions: [b, { ...c, indexName: 'Next', title: 'Next' }] })
    expect(titles()).toEqual(['Keep me', 'Next'])
    w.unmount()
  })

  it.each([0, 100, 151])('handles a history hint %i ms after scheduling a sidebar attach', async (delay) => {
    vi.useFakeTimers()
    const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }])
    const { connection } = await import('@/stores/connection')
    const w = await mountSidebar()
    const page = { total: 1, sessions: [sum('/p/a')] }
    await env.reply(Methods.SessionsList, page)
    const requests = () => env.sock().sent.filter(f => f.method === Methods.SessionsList).length
    const initial = requests()
    connection.generation++
    if (delay) await vi.advanceTimersByTimeAsync(delay)
    env.daemonStore.daemon.historyVersion++
    await vi.advanceTimersByTimeAsync(Math.max(150 - delay, 0))
    expect(requests() - initial).toBe(1)
    // Hold the reply beyond the hint debounce. Only a post-send hint needs another request.
    await vi.advanceTimersByTimeAsync(200)
    expect(requests() - initial).toBe(1)
    await env.reply(Methods.SessionsList, page)
    await vi.advanceTimersByTimeAsync(200)
    expect(requests() - initial).toBe(delay < 150 ? 1 : 2)
    w.unmount()
  })

  it('keeps expanded pages across chat switches and rejects replies from the previous connection', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { })
    const { connection } = await import('@/stores/connection')
    const w = mount((await import('./Sidebar.vue')).default)
    await vi.advanceTimersByTimeAsync(200)
    const first = { total: 22, sessions: Array.from({ length: 20 }, (_, i) => sum('/p/' + i)), next: 'more' }
    await env.reply(Methods.SessionsList, first)
    const button = w.get('[data-testid="recent-load-more"]')
    await button.trigger('click')
    await button.trigger('click')
    await env.reply(Methods.SessionsList, { total: 22, sessions: [sum('/p/20'), sum('/p/21')] })
    const count = () => w.findAll('[data-testid="history-row"]').length
    expect(count()).toBe(22)
    env.daemonStore.daemon.historyVersion++
    await vi.advanceTimersByTimeAsync(200)
    expect(env.pending(Methods.SessionsList)).toBeDefined()
    env.workspace.pinWorkspace(connection.url, false)
    await nextTick()
    expect(count()).toBe(22)
    await env.reply(Methods.SessionsList, { total: 1, sessions: [sum('/stale')] })
    expect(count()).toBe(22)
    let resolve!: (page: typeof first) => void
    const background = vi.fn().mockReturnValue(new Promise<typeof first>(done => { resolve = done }))
    env.workspace.pinned.value!.call = background
    await vi.advanceTimersByTimeAsync(200)
    // A guest reconnect does not replace the pinned workspace socket.
    connection.generation++
    resolve({ ...first, sessions: [sum('/p/updated'), ...first.sessions.slice(1)] })
    await vi.advanceTimersByTimeAsync(200)
    expect(background).toHaveBeenCalledTimes(1)
    expect(count()).toBe(22)
    expect(w.get('[data-testid="history"]').text()).toContain('updated')
    env.workspace.pinned.value = null
    await vi.advanceTimersByTimeAsync(200)
    await env.reply(Methods.SessionsList, first)
    expect(count()).toBe(22)
    env.workspace.setCwd('/other')
    await nextTick()
    expect(count()).toBe(22)
    await vi.advanceTimersByTimeAsync(200)
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    expect(count()).toBe(22)
    w.unmount()
  })

  it.each([
    ['/p/running', 'working', false, undefined],
    ['/p/running', 'working', false, 'saved'],
    ['', 'working', true, 'saved'],
    ['', 'waiting', false, 'saved'],
  ] as const)('paginates recents by 20 without hiding a running session on a later page (file=%s, %s, delete=%s, id=%s)', async (file, status, nativeDelete, logicalId) => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/p', lastUsed: 1 }], { })
    const w = await mountSidebar()
    const { ui, closeLayer } = await import('@/stores/ui')
    const params = { cwd: '', indexed: true, limit: 20 }
    expect(env.pending(Methods.SessionsList)?.params).toEqual(params)
    const owner = { source: status === 'waiting' ? 'other' : undefined, availability: 'available', nativeDelete }
    const running = sum(file, { ...owner, logicalId, indexName: status === 'waiting' ? '' : 'In progress', title: status === 'waiting' ? '' : 'In progress' })
    const idle = sum(file ? '/p/last' : '', { ...owner, logicalId: 'last', indexName: 'Later idle', title: 'Later idle' })
    env.sock().event('sessions.live', { sessions: [
      live('h', file, status, { ...running, title: 'In progress' }),
      live('other', idle.file, 'idle', { ...idle, title: 'Later idle' }),
    ] })
    await env.reply(Methods.SessionsList, { sessions: Array.from({ length: 20 }, (_, i) => sum('/p/' + i)), next: 'more', total: 22 })
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    expect(w.find('[data-testid="recent-count"]').exists()).toBe(false)
    expect(w.text()).toContain('In progress')
    const history = w.get('[data-testid="history"]')
    expect(history.text()).not.toContain('Later idle')
    const button = w.get('[data-testid="recent-load-more"]')
    expect(button.text()).toBe('Load more')
    expect(w.findAll('[data-testid="history-row"]')).toHaveLength(5)
    const list = w.get('[data-testid="recent-list"]')
    const el = list.element as HTMLElement
    // Reaching the bottom never fetches a page; only the button does.
    el.scrollTop = 100
    await list.trigger('scroll')
    await list.trigger('wheel', { deltaY: 40 })
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    await button.trigger('click')
    const assertRunning = async () => {
      const matches = w.findAll('[data-testid="active-row"], [data-testid="history-row"]').filter(li => li.text().includes('In progress'))
      expect(matches).toHaveLength(1)
      expect(matches[0].get('[data-testid="active-entry"]').attributes('title')).toBe(file || logicalId || running.cwd)
      expect(matches[0].attributes('data-state')).toBe(status)
      const more = matches[0].find('[data-testid="history-more"]')
      expect(more.exists()).toBe(true)
      await more.trigger('click')
      expect(document.querySelector<HTMLButtonElement>('[data-testid="menu-delete"]')!.disabled).toBe(!file && !nativeDelete)
      document.querySelector<HTMLButtonElement>('[data-testid="menu-rename"]')!.click()
      expect(ui.layers[0].props.target).toMatchObject({ logicalId, file, title: 'In progress' })
      closeLayer()
    }
    await assertRunning()
    expect(w.findAll('[data-testid="history-row"]')).toHaveLength(20)
    expect(button.text()).toBe('Load more')
    const collapse = '[data-testid="recent-collapse"]'
    expect(w.get(collapse).text()).toBe('Show less')
    expect(w.get(collapse).find('svg').exists()).toBe(false)
    await w.get(collapse).trigger('click')
    expect(el.scrollTop).toBe(0)
    expect(w.findAll('[data-testid="history-row"]')).toHaveLength(5)
    expect(w.find(collapse).exists()).toBe(false)
    await button.trigger('click')
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    await button.trigger('click')
    await button.trigger('click')
    expect(env.sock().sent.filter(f => f.method === Methods.SessionsList && (f.params as { cursor?: string } | undefined)?.cursor)).toHaveLength(1)
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...params, cursor: 'more' })
    expect(button.attributes('disabled')).toBeDefined()
    await env.reply(Methods.SessionsList, { sessions: [running, idle], total: 22 })
    await assertRunning()
    expect(history.text()).toContain('Later idle')
    expect(w.findAll('[data-testid="history-row"]')).toHaveLength(21)
    expect(w.find(collapse).exists()).toBe(false)
    expect(button.text()).toBe('Show less')
    expect(button.get('svg').classes()).toContain('rotate-180')
    await button.trigger('click')
    expect(el.scrollTop).toBe(0)
    expect(w.findAll('[data-testid="history-row"]')).toHaveLength(5)
    expect(w.text()).toContain('In progress')
    expect(button.text()).toBe('Load more')
    await list.trigger('scroll')
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    // Reveal the first page again, then request the next page.
    await button.trigger('click')
    await button.trigger('click')
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...params, cursor: 'more' })
    await env.reply(Methods.SessionsList, { sessions: [running, idle], total: 22 })
    expect(button.text()).toBe('Show less')
    w.unmount()
  })

  it('shows incoming questions directly in Active and drops their markers when answered elsewhere', async () => {
    const env = await boot([{ name: 'Platform', cwd: '/p', lastUsed: 1 }])
    const Sidebar = (await import('./Sidebar.vue')).default
    const w = mount(Sidebar, { attachTo: document.body })
    const first = live('one', '/p/a', 'waiting', { title: 'First question' })
    const second = live('two', '/q/b', 'waiting', { title: 'Second approval', cwd: '/q' })
    const hidden = live('hidden', '/p/c', 'waiting', { hidden: true, title: 'Archived question' })
    const current = env.sessions.activeTab.value
    env.sock().event('sessions.live', { sessions: [first, second, hidden] })
    await nextTick()
    const waiting = () => w.findAll('[data-testid="active-row"][data-state="waiting"]')
    expect(waiting().map(row => row.get('[data-testid="active-title"]').text())).toEqual(['First question', 'Second approval'])
    expect(waiting().every(row => !row.find('[data-testid="history-time"]').exists())).toBe(true)
    expect(waiting().map(row => row.get('span + [data-testid="row-status"] [data-testid="waiting-mark"]').attributes('title'))).toEqual(['Waiting for an answer', 'Waiting for an answer'])
    env.sock().event('sessions.live', { sessions: [first, { ...second, status: 'idle' }, hidden] })
    await nextTick()
    expect(waiting()).toHaveLength(1)
    expect(env.sessions.activeTab.value).toBe(current)
    expect(env.sock().methods()).not.toContain(Methods.SessionDialog)
    w.unmount()
  })

  it('shows only the parent with the most urgent child state and keeps ordinary forks flat', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot()
    const w = await mountSidebar()
    await env.reply(Methods.SessionsList, { sessions: [
      sum('/root', { logicalId: 'root', indexName: 'Parent', title: 'Parent' }),
      sum('/a', { logicalId: 'a', delegatedBy: 'root', indexName: 'Child', title: 'Child' }),
      sum('/fork', { logicalId: 'fork', parentLogicalId: 'root', indexName: 'Fork', title: 'Fork' }),
    ] })
    const running = live('a', '/a', 'working', { logicalId: 'a', delegatedBy: 'root' })
    const waiting = live('b', '', 'waiting', { logicalId: 'b', delegatedBy: 'root' })
    env.sock().event('sessions.live', { sessions: [waiting, running] })
    await flush()
    const rows = () => w.findAll('.mg-sidebar-entry')
    expect(rows().map(row => row.get('[data-testid="history-title"]').text())).toEqual(['Parent', 'Fork'])
    expect(rows()[0].attributes('data-state')).toBe('waiting')
    env.sock().event('sessions.live', { sessions: [running] })
    await flush()
    expect(rows()[0].attributes('data-state')).toBe('working')
    env.sock().event('sessions.live', { sessions: [] })
    await flush()
    expect(w.find('[data-testid="row-status"]').exists()).toBe(false)
    w.unmount()
  })

  it('renders threads with live state markers and reloads after sessions.changed', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/home/u/proj', lastUsed: 1 }])
    const w = await mountSidebar()
    const list = env.pending(Methods.SessionsList)!
    expect(list.params).toMatchObject({ cwd: '' })
    env.sock().event('sessions.live', {
      sessions: [live('h1', '/s/child.jsonl', 'working'), live('h2', '/s/root.jsonl', 'waiting'), live('h3', '', 'working', { cwd: '/home/u/proj', title: 'Fresh run' })],
    })
    await env.reply(Methods.SessionsList, {
      sessions: [sum('/s/child.jsonl', { parentFile: '/s/root.jsonl', indexName: 'Child', title: 'Child' }), sum('/s/root.jsonl', { indexName: 'Root', title: 'Root' }), sum('/s/idle.jsonl', { indexName: 'Idle', title: 'Idle' })],
    })
    await nextTick()
    const rows = w.findAll('[data-testid="active-row"]')
    expect(rows.map(r => [r.get('[data-testid="active-title"]').text(), r.attributes('data-state')])).toEqual([
      ['Child', 'working'],
      ['Root', 'waiting'],
      ['Fresh run', 'working'],
    ])
    expect(rows[1].get('[data-testid="waiting-mark"]').attributes('title')).toBe('Waiting for an answer')
    expect(rows[0].find('[data-testid="active-spinner"]').exists()).toBe(true)
    const idle = w.get('[data-testid="history-row"]')
    expect(idle.get('[data-testid="history-title"]').text()).toBe('Idle')
    expect(idle.attributes('data-depth')).toBeUndefined()
    expect(idle.find('.mg-sweep').exists()).toBe(false)
    expect(idle.find('[data-testid="active-spinner"], [data-testid="waiting-mark"]').exists()).toBe(false)
    // Live work joins ACTIVE in the background, without a separate "Open" group.
    expect(w.text()).not.toMatch(/\bOpen\b|已打开/)
    expect(w.findAll('h2').map((h) => h.get('[data-testid$="-label"]').text())).toEqual(['In progress', 'Idle'])
    expect(w.findAll('[data-testid="active-row"]').map(r => r.attributes('data-state'))).toEqual(['working', 'waiting', 'working'])
    // RECENTS is paged: its heading shows no count.
    expect(w.find('[data-testid="recent-count"]').exists()).toBe(false)

    // Viewing Root adds no second row to RECENTS, and RECENTS never marks the
    // viewed session: only its ACTIVE row is highlighted.
    expect(w.get('[data-testid="new-session"]').attributes('data-active')).toBe('true')
    await w.get('[data-testid="new-session"]').trigger('click')
    expect(w.get('[data-testid="new-session"]').attributes('data-active')).toBe('true')
    env.sessions.openSession({ session: 'h2', file: '/s/root.jsonl', cwd: '/home/u/proj' })
    await nextTick()
    const merged = w.findAll('[data-testid="history-row"]')
    expect(merged).toHaveLength(1)
    expect(merged.some((r) => r.classes().includes('bg-selected'))).toBe(false)
    expect(w.get('[data-testid="history"]').find('[aria-current]').exists()).toBe(false)
    expect(merged[0].attributes('data-state')).toBe('')
    const active = w.findAll('[data-testid="active-row"]')
    expect(active.map(r => r.classes().includes('bg-selected'))).toEqual([false, true, false])
    const selected = active[1].get('[data-testid="active-entry"]')
    expect(selected.attributes('title')).toBe('/s/root.jsonl')
    expect(selected.attributes('data-active')).toBe('true')
    expect(w.get('[data-testid="new-session"]').attributes('data-active')).toBe('false')
    // The New session draft is not a row; nothing can be opened or closed.
    expect(w.findAll('[data-testid="pinned-row"]')).toHaveLength(0)
    expect(w.findAll('[data-testid="tab-close"], [data-testid="open-dot"], [data-testid="open-tab"]')).toHaveLength(0)
    expect(w.text()).not.toMatch(/\btabs?\b|标签/i)

    // sessions.changed reloads once, debounced.
    env.sock().event('sessions.changed', {})
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(200)
    expect(env.sock().sent.filter((f) => f.method === Methods.SessionsList)).toHaveLength(2)
    w.unmount()
  })

  it('does not promote an older running session when its view is reopened', async () => {
    const env = await boot()
    vi.useFakeTimers()
    const w = await mountSidebar()
    const sessions = ['Newer', 'Older'].map(title => live(title + '-handle', '/' + title, 'working', { indexName: title, title }))
    env.sock().event('sessions.live', { sessions })
    await env.reply(Methods.SessionsList, { sessions: sessions.map(s => sum(s.file, { indexName: s.indexName, title: s.title })) })
    const order = () => w.findAll('[data-testid="active"] .mg-sidebar-entry').map(el => el.attributes('title'))
    expect(order()).toEqual(['/Newer', '/Older'])
    for (const index of [1, 0, 1]) {
      await w.findAll('[data-testid="active"] .mg-sidebar-entry')[index].trigger('click')
      expect(order()).toEqual(['/Newer', '/Older'])
    }
    expect(w.get('[data-testid="active"] [aria-current="page"]').attributes('title')).toBe('/Older')
    expect(order()).toEqual(['/Newer', '/Older'])
    w.unmount()
  })

  it('follows many live sessions with bounded subscriptions and opens an overflow question on demand', async () => {
    const env = await boot()
    vi.useFakeTimers()
    const w = await mountSidebar()
    const sessions = Array.from({ length: 100 }, (_, i) => live('work' + i, '/work/' + i, 'working'))
    const publish = async () => { env.sock().event('sessions.live', { sessions }); await flush() }
    const count = () => env.sock().methods().filter(m => m === Methods.SessionSubscribe).length
    const rows = () => w.findAll('[data-testid="active-row"]')
    await publish()
    expect(count()).toBe(env.sessions.MAX_BACKGROUND)
    expect(rows()).toHaveLength(100)
    sessions[99].status = 'waiting'
    await publish()
    expect(rows().at(-1)!.find('[data-testid="waiting-mark"]').exists()).toBe(true)
    expect(count()).toBe(env.sessions.MAX_BACKGROUND)
    await rows().at(-1)!.get('[data-testid="active-entry"]').trigger('click')
    expect(env.sessions.activeTab.value?.session).toBe('work99')
    expect(count()).toBe(env.sessions.MAX_BACKGROUND + 1)
    expect(rows()).toHaveLength(100)
    w.unmount()
  })

  it('keeps the newest current-session age across history, live and snapshot refreshes', async () => {
    vi.useFakeTimers()
    const env = await boot()
    const w = await mountSidebar()
    const ago = (minutes: number) => Date.now() - minutes * 60_000 - 15_000
    const saved = sum('/saved', { logicalId: 'saved', indexName: 'Saved', title: 'Saved', modified: ago(180) })
    const publish = async (minutes: number) => {
      env.sock().event('sessions.live', { sessions: [live('h', saved.file, 'idle', { ...saved, modified: ago(minutes) })] })
      await flush()
    }
    const age = () => w.get('[aria-current="page"] [data-testid="history-time"]').text()
    await env.reply(Methods.SessionsList, { sessions: [saved] })
    await w.get('[data-testid="session-entry"]').trigger('click')
    await env.reply(Methods.SessionOpen, { session: { ...saved, session: 'h' } })
    await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], saved))
    await publish(180)
    expect(age()).toBe('3h')
    env.daemonStore.daemon.historyVersion++
    await vi.advanceTimersByTimeAsync(300)
    await env.reply(Methods.SessionsList, { sessions: [{ ...saved, modified: ago(45) }] })
    expect(age()).toBe('45m')
    env.daemonStore.daemon.historyVersion++
    await vi.advanceTimersByTimeAsync(300)
    await env.reply(Methods.SessionsList, { sessions: [saved] })
    expect(age()).toBe('45m')
    env.sock().event('session.patch', { session: 'h', revision: 2, meta: snapshot('h', 2, [], { ...saved, modified: ago(28) }).meta })
    await flush()
    expect(age()).toBe('28m')
    await publish(16)
    expect(age()).toBe('16m')
    await publish(180)
    expect(age()).toBe('16m')
    w.unmount()
  })

  it('keeps the history backend icon when a tab opened by logical ID is parked', async () => {
    vi.useFakeTimers()
    const env = await boot([{ name: 'Tools', cwd: '/p' }], {
      backends: { work: { name: 'Work', short: 'W', logo: 'block-monogram' } },
    })
    const w = await mountSidebar()
    const saved = sum('/saved', { logicalId: 'saved', source: 'work', title: 'Saved' })
    await env.reply(Methods.SessionsList, { sessions: [saved] })
    const tab = env.sessions.openSession({ logicalId: 'saved', session: 'h' })!
    await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], saved))
    const brand = () => w.get('[data-testid="active-row"] [data-testid="session-brand"]')
    expect(brand().get('svg').attributes('data-logo')).toBe('block-monogram')

    env.sessions.newDraft('/p')
    env.sessions.sweep(Date.now() + env.sessions.IDLE_KEEP_MS + 1)
    await nextTick()
    expect(tab.phase).toBe('parked')
    expect(brand().get('svg').attributes('data-logo')).toBe('block-monogram')
    expect(brand().attributes('title')).toBe('Work (W)')

    await w.get('[data-testid="project-button"]').trigger('click')
    document.querySelector<HTMLButtonElement>('[data-testid="group-project"]')!.click()
    await flush()
    await env.reply(Methods.SessionsList, { sessions: [saved] })
    await w.get('[data-testid="project-toggle"]').trigger('click')
    expect(brand().get('svg').attributes('data-logo')).toBe('block-monogram')
    w.unmount()
  })

  it('dates a completed reply before indexing, not a start, failed empty run or line-only work', async () => {
    vi.useFakeTimers()
    const env = await boot()
    const w = await mountSidebar()
    const saved = sum('/saved', { logicalId: 'saved', indexName: 'Saved', title: 'Saved', modified: Date.now() - 7_215_000 })
    const iso = (minutes: number) => new Date(Date.now() - minutes * 60_000 - 15_000).toISOString()
    const working = { present: true, active: false, started: iso(10), ended: iso(8), turn: 1, input: 0, output: 0 }
    const age = () => w.get('[aria-current="page"] [data-testid="history-time"]').text()
    await env.reply(Methods.SessionsList, { sessions: [saved] })
    await w.get('[data-testid="session-entry"]').trigger('click')
    await env.reply(Methods.SessionOpen, { session: { ...saved, session: 'h' } })
    await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { ...saved, working }))
    expect(age()).toBe('2h')
    const patch = async (revision: number, run: typeof working & { lineOnly?: boolean }) => {
      const meta = snapshot('h', revision, [], { ...saved, working: run }).meta
      const items = [{ id: 'u', role: 'user', text: 'Question' }, { id: 'a', role: 'assistant', text: 'Answer' }]
      env.sock().event('session.patch', { session: 'h', revision, meta, items: { start: 0, items } })
      await flush()
    }
    await patch(2, { ...working, ended: '' })
    expect(age()).toBe('2h')
    await patch(3, working)
    expect(age()).toBe('8m')
    await patch(4, { ...working, lineOnly: true, ended: iso(2) })
    expect(age()).toBe('8m')
    const failed = snapshot('h', 5, [], { ...saved, status: 'error', working: { ...working, ended: iso(1) } })
    env.sock().event('session.patch', { session: 'h', revision: 5, meta: failed.meta })
    await flush()
    expect(age()).toBe('8m')
    // A failed final item can still arrive in an idle snapshot after progress text.
    const settled = snapshot('h', 6, [], { ...saved, working: { ...working, ended: iso(1) } })
    env.sock().event('session.patch', { session: 'h', revision: 6, meta: settled.meta,
      items: { start: 2, items: [{ id: 'error', role: 'assistant', error: true, text: 'Failed' }] } })
    await flush()
    expect(age()).toBe('8m')
    const tab = env.sessions.activeTab.value!
    env.sessions.newDraft()
    env.sessions.sweep(Date.now() + env.sessions.IDLE_KEEP_MS + 1)
    await nextTick()
    expect(tab.phase).toBe('parked')
    await w.get('[data-testid="active-entry"]').trigger('click')
    await env.reply(Methods.SessionOpen, { session: { ...saved, session: 'reopened' } })
    await env.reply(Methods.SessionSubscribe, snapshot('reopened', 1, [], saved))
    expect(age()).toBe('8m')
    w.unmount()
  })

  it('keeps an idle session’s time without showing a spinner while opening or subscribing', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot()
    const w = await mountSidebar()
    const header = mount((await import('@/shell/MainHeader.vue')).default)
    const saved = sum('/saved', { indexName: 'Saved', title: 'Saved', logicalId: 'saved' })
    await env.reply(Methods.SessionsList, { sessions: [saved] })
    const time = w.get('[data-testid="history-time"]').text()
    await w.get('[data-testid="session-entry"]').trigger('click')
    const checkIdle = () => {
      const row = w.get('[data-testid="active-entry"][aria-current="page"]')
      expect(row.find('[data-testid="active-spinner"]').exists()).toBe(false)
      expect(row.get('[data-testid="history-time"]').text()).toBe(time)
      expect(header.find('[data-testid="tab-state"]').exists()).toBe(false)
    }
    expect(env.pending(Methods.SessionOpen)).toBeDefined()
    checkIdle()
    await env.reply(Methods.SessionOpen, { session: { ...saved, session: 'h' } })
    expect(env.pending(Methods.SessionSubscribe)).toBeDefined()
    checkIdle()
    await env.reply(Methods.SessionSubscribe, snapshot('h', 1, [], { ...saved, readOnly: true }))
    expect(header.get('[data-testid="tab-state"]').text()).toBe('Read-only')
    header.unmount()
    w.unmount()
  })

  it('keeps five idle previews after visits, with no close control or saved membership', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot()
    const w = await mountSidebar()
    const saved = Array.from({ length: 8 }, (_, i) => sum('/s/' + i, { indexName: 'Visit ' + i, title: 'Visit ' + i, logicalId: 'visit' + i }))
    await env.reply(Methods.SessionsList, { sessions: saved })
    const entries = () => w.get('[data-testid="history"]').findAll('.mg-sidebar-entry')
    for (const s of saved) {
      env.sessions.openSession(s)
      await nextTick()
      expect.soft(w.find('[data-testid="active-close"]').exists()).toBe(false)
    }
    expect(entries().map(e => e.text().match(/Visit \d/)?.[0])).toEqual(['Visit 0', 'Visit 1', 'Visit 2', 'Visit 3', 'Visit 4', 'Visit 7'])
    env.sessions.newDraft()
    await nextTick()
    expect(entries()).toHaveLength(5)
    const { prefKey } = await import('@/stores/prefs')
    expect(localStorage.getItem(prefKey('active', 'daemon'))).toBeNull()
    w.unmount()
  })

  it('previews five recent sessions and expands a single page without another request', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/home/u/proj', lastUsed: 1 }])
    const w = await mountSidebar()
    const names = Array.from({ length: 14 }, (_, i) => 'S' + (i + 1))
    env.sock().event('sessions.live', { sessions: [live('h13', '/s/S13.jsonl', 'working', { logicalId: 'id-S13', indexName: 'S13', title: 'S13' })] })
    await env.reply(Methods.SessionsList, { sessions: names.map((n) => sum('/s/' + n + '.jsonl', { indexName: n, title: n, logicalId: 'id-' + n })) })
    await nextTick()
    const titles = () => w.findAll('[data-testid="history-title"]').map((r) => r.text())
    expect(titles()).toEqual(names.slice(0, 5))
    const button = w.get('[data-testid="recent-load-more"]')
    await button.trigger('click')
    expect(titles()).toEqual(names.filter(n => n !== 'S13'))
    expect(button.text()).toBe('Show less')
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    // Viewing one adds no second RECENTS row: it is in ACTIVE.
    env.sessions.openSession({ session: '', logicalId: 'id-S12', file: '/s/S12.jsonl', cwd: '/home/u/proj' })
    expect(env.pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'id-S12' })
    await nextTick()
    expect(titles()).toEqual(names.filter(n => n !== 'S12' && n !== 'S13'))
    expect(w.get('[data-testid="history"]').get('[data-testid="active-title"]').text()).toBe('S12')
    expect(env.sessions.tabTitle(env.sessions.activeTab.value!)).toBe('S12')
    expect(w.findAll('.mg-sidebar-entry')).toHaveLength(names.length)
    // Status headings remain interactive without a chevron, even when folded.
    const chevrons = () => w.findAll('[data-testid="active-fold"] svg, [data-testid="recent-fold"] svg')
    expect(chevrons()).toHaveLength(0)
    await w.get('[data-testid="recent-fold"]').trigger('click')
    expect(w.find('[data-testid="history"]').exists()).toBe(false)
    expect(w.get('[data-testid="recent-fold"]').attributes('aria-expanded')).toBe('false')
    expect(w.findAll('[data-testid="active-row"]')).toHaveLength(1)
    await w.get('[data-testid="active-fold"]').trigger('click')
    expect(w.find('[data-testid="active"]').exists()).toBe(false)
    expect(w.get('[data-testid="active-fold"]').text()).toContain('1') // the count while folded
    expect(chevrons()).toHaveLength(0)
    await w.get('[data-testid="active-fold"]').trigger('click')
    await w.get('[data-testid="recent-fold"]').trigger('click')
    expect(titles()).toEqual(names.filter(n => n !== 'S12' && n !== 'S13'))
    // A refresh replaces the loaded rows.
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(400)
    // The active tab still opening also looks up its title by logical ID.
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ indexed: true, logicalIds: ['id-S12'] })
    await env.reply(Methods.SessionsList, { sessions: [sum('/s/S12.jsonl', { indexName: 'S12', title: 'S12', logicalId: 'id-S12' })] })
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ indexed: true, cwd: '', limit: 20 })
    await env.reply(Methods.SessionsList, { sessions: names.slice(0, 10).map((n) => sum('/s/' + n + '.jsonl', { indexName: n, title: n, logicalId: 'id-' + n })) })
    await nextTick()
    expect(w.findAll('[data-testid="session-entry"]')).toHaveLength(10)
    // Both the background run and the viewed session stay in ACTIVE after leaving history.
    expect(w.findAll('[data-testid="active-title"]').map((x) => x.text())).toEqual(['S13', 'S12'])
    w.unmount()
    vi.useRealTimers()
  })

  it('groups sessions by status with temporary marks and project prefixes, without manual close', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([
      { name: 'P', cwd: '/home/u/proj', lastUsed: 2 },
      { name: 'alpha', cwd: '/home/u/alpha', lastUsed: 1 },
    ], { hostname: 'devbox' })
    const w = await mountSidebar()
    expect(w.find('[data-testid="active"]').exists()).toBe(false) // empty: no rows
    env.sock().event('sessions.live', { sessions: [live('h1', '/s/run.jsonl', 'working', { cwd: '/home/u/proj' }), live('h2', '/a/idle.jsonl', 'idle', { cwd: '/home/u/alpha' })] })
    await env.reply(Methods.SessionsList, { sessions: [
      sum('/s/run.jsonl', { indexName: 'Run', title: 'Run', cwd: '/home/u/proj' }),
      sum('/a/idle.jsonl', { indexName: 'Elsewhere', title: 'Elsewhere', cwd: '/home/u/alpha' }),
    ] })
    await nextTick()
    expect(w.findAll('[data-testid="active-row"]')).toHaveLength(1)
    expect(w.get('[data-testid="active-row"]').attributes('data-state')).toBe('working')
    expect(w.get('[data-testid="active-entry"]').attributes('data-active')).toBe('false')
    expect(env.pending(Methods.SessionSubscribe)?.params).toMatchObject({ session: 'h1' })
    env.sessions.openSession({ session: 'h1' })
    await env.reply(Methods.SessionSubscribe, snapshot('h1', 1, [], { file: '/s/run.jsonl', cwd: '/home/u/proj', indexName: 'Run', title: 'Run', busy: true, status: 'working', working: { active: true, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 } }))
    env.sessions.openSession({ session: 'h2' })
    await env.reply(Methods.SessionSubscribe, snapshot('h2', 1, [], { file: '/a/idle.jsonl', cwd: '/home/u/alpha', indexName: 'Elsewhere', title: 'Elsewhere' }))
    await nextTick()
    // Status headings omit counts by default.
    expect(w.findAll('h2').map((h) => h.get('[data-testid$="-label"]').text())).toEqual(['In progress', 'Idle'])
    expect(w.find('[data-testid="active-count"]').exists()).toBe(false)
    const rows = w.findAll('[data-testid="active-row"]')
    expect(rows.map((r) => r.get('[data-testid="active-title"]').text())).toEqual(['Run', 'Elsewhere'])
    expect(w.findAll('[data-testid="row-daemon"]')).toHaveLength(0)
    expect(rows.map((r) => r.get('[data-testid="active-row-label"]').attributes('title'))).toEqual(['P/Run', 'alpha/Elsewhere'])
    let [run, elsewhere] = rows
    // Only the running row has a spinner, on the right instead of a timestamp.
    expect(w.findAll('[data-testid="state-dot"]')).toHaveLength(0)
    expect(run.get('[data-testid="active-title"]').classes()).toContain('mg-sweep')
    expect(run.find('[data-testid="active-row-label"] + [data-testid="row-status"] [data-testid="active-spinner"]').exists()).toBe(true)
    expect(run.find('[data-testid="history-time"]').exists()).toBe(false)
    expect(elsewhere.find('[data-testid="row-status"]').exists()).toBe(false)
    expect(elsewhere.get('[data-testid="active-title"]').classes()).not.toContain('mg-sweep')
    // A run that ends while another session is viewed gets a green check where
    // the spinner was, until it is viewed.
    env.sock().event('session.patch', { session: 'h1', revision: 2, meta: { ...snapshot('h1', 1, [], { file: '/s/run.jsonl', cwd: '/home/u/proj', indexName: 'Run', title: 'Run' }).meta, busy: false, status: 'idle', working: { active: false, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 } } })
    await nextTick()
    await nextTick()
    run = w.findAll('[data-testid="active-row"]').find(r => r.text().includes('Run'))!
    expect(run.find('[data-testid="active-spinner"]').exists()).toBe(false)
    expect(run.find('[data-testid="state-dot"]').attributes('data-dot')).toBe('done')
    expect(run.find('[data-testid="row-status"] [data-testid="state-dot"]').exists()).toBe(true)
    expect(run.get('[data-testid="row-meta"] [data-testid="history-time"]').text()).not.toBe('')
    expect(run.find('[data-testid="state-dot"]').classes()).toContain('text-status-done')
    expect(run.find('[data-testid="state-dot"] svg').exists()).toBe(true)
    expect(elsewhere.find('[data-testid="state-dot"]').exists()).toBe(false)
    await run.get('[data-testid="active-entry"]').trigger('click')
    await nextTick()
    expect(w.findAll('[data-testid="state-dot"]')).toHaveLength(0)
    await elsewhere.get('[data-testid="active-entry"]').trigger('click')
    await nextTick()
    expect(run.get('[data-testid="row-project"]').text()).toBe('P')
    expect(elsewhere.get('[data-testid="row-project"]').text()).toBe('alpha')
    expect(elsewhere.get('[data-testid="active-entry"]').attributes('data-active')).toBe('true')
    expect(elsewhere.get('[data-testid="active-title"]').classes()).toEqual(expect.arrayContaining(['text-fg', 'font-medium']))
    expect(elsewhere.get('[data-testid="active-title"]').classes()).not.toContain('font-semibold')
    expect(w.findAll('.mg-sidebar-entry')).toHaveLength(2)
    expect(w.findAll('[data-testid="state-dot"]')).toHaveLength(0)
    expect(w.find('[data-testid="active-close"]').exists()).toBe(false)
    expect(elsewhere.find('[data-testid="history-more"]').exists()).toBe(true)
    expect(env.sock().methods()).not.toContain(Methods.SessionUnsubscribe)
    expect(env.sock().methods()).not.toContain(Methods.SessionClose)
    expect(env.sessions.activeTab.value!.session).toBe('h2')
    w.unmount()
  })

  it('renders icon-above-percentage footer meters and opens the structured detail popover on tap', async () => {
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }], { })
    const PluginFooter = (await import('./PluginFooter.vue')).default
    // No plugin contribution, no meters. The client never subscribes to raw usage.
    expect(env.sock().sent.some((f) => f.method === 'usage.plans')).toBe(false)
    const w = mount(PluginFooter, { attachTo: document.body })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(false)
    // Custom plugin meters follow supplied tones strictly, whatever the percentage.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', titleZh: '套餐用量', meters: [
      { label: 'Codex', short: 'Cx', percent: 8, tone: 'danger', resetAt: env.daemonStore.daemonNow() + 3 * 3_600_000 },
      { label: 'Opus', short: 'Op', percent: 20, tone: 'warning' },
      { label: 'Fable', percent: 60 },
      { label: 'Empty', short: 'Em', percent: 0, tone: 'danger' },
      { label: 'Calm', short: 'Ca', percent: 5 },
      { label: 'Idle', percent: 0 },
    ] } })
    await nextTick()
    const meters = w.findAll('[data-testid="plugin-meter"]')
    expect(meters.map((r) => r.attributes('data-tone'))).toEqual(['danger', 'warning', 'ok', 'danger', 'ok', 'ok'])
    expect(meters.every((r) => r.attributes('data-style') === 'gauge')).toBe(true)
    const value = (i: number) => meters[i].find('[data-testid="plugin-meter-value"]')
    expect(value(0).text()).toBe('8%')
    expect(value(0).classes()).toContain('text-danger')
    expect(value(1).text()).toBe('20%')
    expect(value(1).classes()).toContain('text-warning')
    expect(value(2).text()).toBe('60%')
    expect(value(2).classes()).toContain('text-muted')
    expect(w.html()).not.toContain('bg-accent')
    expect(value(3).text()).toBe('0%')
    expect(value(3).classes()).toContain('text-danger')
    expect(value(4).text()).toBe('5%')
    expect(value(4).classes()).toContain('text-muted')
    expect(value(5).text()).toBe('0%')
    expect(value(5).classes()).toContain('text-muted')
    expect(w.find('button').attributes('aria-label')).toContain('Codex 8%')

    await w.find('button').trigger('click')
    await nextTick()
    // The detail is a Popover teleported to <body>.
    const detail = () => document.querySelector('[data-testid="plugin-footer-detail"]')!
    expect(detail().textContent).toMatch(/Plan usage|套餐用量/)
    expect(detail().textContent).toContain('Codex')
    expect(detail().textContent).toContain('8%')
    expect(detail().textContent).toMatch(/Resets in (?:3h|2h 59m)|(?:3h|2h 59m) 后重置/)
    expect(detail().querySelector('.bg-danger')).not.toBeNull()
    // Only the meter with a reset time carries a reset countdown tooltip.
    expect(detail().querySelectorAll('[title^="Resets in"], [title$="后重置"]')).toHaveLength(1)
    // A hot update replaces the meters and the title.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Budget', meters: [{ label: 'Team', percent: 42 }] } })
    await nextTick()
    expect(w.findAll('[data-testid="plugin-meter"]')).toHaveLength(1)
    expect(w.find('[data-testid="plugin-meter-value"]').text()).toBe('42%')
    expect(detail().textContent).toContain('Budget')
    expect(detail().textContent).toContain('42%')
    // The browsed daemon's footer, not the chat daemon's.
    env.workspace.pinned.value = { ...env.workspace.browsing.value, url: 'ws://other/ws', hasDraft: false, info: { ...env.daemonStore.daemon.info!, pluginFooter: { title: 'O', meters: [{ label: 'Other', short: 'Ot', percent: 10 }] } } }
    await nextTick()
    expect(w.find('[data-testid="plugin-meter-value"]').text()).toBe('10%')
    expect(w.find('button').attributes('aria-label')).toContain('Other 10%')
    env.workspace.pinned.value = null
    await nextTick()
    // Unloading (no footer in the replacement) hides the block.
    env.sock().event('plugins.sidebarChanged', { items: [] })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(false)
    w.unmount()
  })

  it('keeps minimal meters compact and supports delayed hover, pin, keyboard, and disabled details', async () => {
    const env = await boot([], { })
    const PluginFooter = (await import('./PluginFooter.vue')).default
    const w = mount(PluginFooter, { props: { max: 0 }, attachTo: document.body })
    vi.useFakeTimers()
    const publish = (popover?: string) => env.sock().event('plugins.sidebarChanged', { items: [], footer: {
      variant: 'minimal', title: 'Build', popover,
      meters: [{ label: 'First', percent: 24.6 }, { label: 'Second', percent: 60 }, { label: 'Third', percent: 70 }],
      details: [{ label: 'Cost', value: '<b>', spans: [{ text: '<b>', code: true, tone: 'success' }] }],
    } })
    const detail = () => document.querySelector<HTMLElement>('[data-testid="plugin-footer-detail"]')
    try {
      publish()
      await nextTick()
      const root = w.get('[data-testid="plugin-footer"]')
      const trigger = w.get<HTMLButtonElement>('button')
      expect(root.get('[data-testid="plugin-meter"]').text()).toBe('25%')
      expect(root.get('[data-testid="plugin-meter-more"]').text()).toBe('+2')
      await root.trigger('mouseenter')
      await vi.advanceTimersByTimeAsync(199)
      expect(detail()).toBeNull()
      await vi.advanceTimersByTimeAsync(1)
      expect(detail()!.querySelectorAll('.bg-meter-track')).toHaveLength(3)
      expect(detail()!.querySelector('code.text-success')!.textContent).toBe('<b>')
      expect(detail()!.querySelector('b')).toBeNull()
      await root.trigger('mouseleave')
      detail()!.dispatchEvent(new MouseEvent('mouseenter'))
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).not.toBeNull()
      detail()!.dispatchEvent(new MouseEvent('mouseleave'))
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).toBeNull()
      await root.trigger('mouseenter')
      await vi.advanceTimersByTimeAsync(200)
      await trigger.trigger('click', { detail: 1 })
      await root.trigger('mouseleave')
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).not.toBeNull()
      document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }))
      await nextTick()
      expect(detail()).toBeNull()
      trigger.element.focus()
      await trigger.trigger('click', { detail: 0 })
      await nextTick()
      expect(document.activeElement).toBe(detail())
      expect(trigger.attributes('aria-controls')).toBe(detail()!.id)
      expect(detail()!.classList.contains('overflow-y-auto')).toBe(true)
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
      await nextTick()
      expect(document.activeElement).toBe(trigger.element)
      expect(trigger.attributes('aria-expanded')).toBe('false')
      await root.trigger('mouseenter')
      publish('click')
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).toBeNull()
      await root.trigger('mouseenter')
      await vi.advanceTimersByTimeAsync(300)
      expect(detail()).toBeNull()
      await trigger.trigger('click', { detail: 1 })
      expect(detail()).not.toBeNull()
      publish('none')
      await nextTick()
      expect(w.find('button').exists()).toBe(false)
      expect(detail()).toBeNull()
      expect(w.text()).toContain('25%')
    } finally {
      w.unmount()
    }
  })

  it('shows plugin footer details only in the hover detail, one row each', async () => {
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }], { })
    const PluginFooter = (await import('./PluginFooter.vue')).default
    const w = mount(PluginFooter, { attachTo: document.body })
    const reset = env.daemonStore.daemonNow() + 2 * 3_600_000
    // Meters plus details: the footer bars are the meters only.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', meters: [
      { label: 'Codex 7d', short: '7d', percent: 40 },
    ], details: [
      { label: 'Codex 5h', value: '12%', tone: 'warning', resetAt: reset },
      { label: 'Codex credits', value: '0' },
      { label: '\x1b[31mEvil\nrow', value: 'unlimited' },
      { label: '', value: 'dropped' },
    ] } })
    await nextTick()
    expect(w.findAll('[data-testid="plugin-meter"]')).toHaveLength(1)
    expect(w.find('[data-testid="plugin-footer-details-entry"]').exists()).toBe(false)
    expect(w.text()).not.toContain('12%')
    expect(w.find('button').attributes('aria-label')).toContain('Codex 5h 12%')
    await w.find('button').trigger('click')
    await nextTick()
    const detail = () => document.querySelector('[data-testid="plugin-footer-detail"]')!
    const rows = () => Array.from(detail().querySelectorAll('[data-testid="plugin-footer-detail-row"]'))
    expect(rows()).toHaveLength(3)
    expect(rows()[0].textContent).toContain('Codex')
    expect(rows()[0].textContent).toContain('5h')
    expect(rows()[0].textContent).toContain('12%')
    expect(rows()[0].textContent).toMatch(/Resets in (?:2h|1h 59m)|(?:2h|1h 59m) 后重置/)
    expect(rows()[1].textContent).toContain('Codex credits')
    expect(rows()[1].textContent).toContain('0')
    expect(rows()[2].textContent).toContain('Evil row')
    expect(rows()[2].textContent).toContain('unlimited')
    expect(rows()[0].querySelector('[title^="Resets in"], [title$="后重置"]')).not.toBeNull()
    expect(rows()[1].querySelector('[title^="Resets in"], [title$="后重置"]')).toBeNull()
    expect(rows()[0].getAttribute('data-tone')).toBe('warning')
    expect(rows()[0].querySelector('.text-warning')).not.toBeNull()
    // Percentage detail rows share the bar layout; balance/text details have no bar.
    expect(detail().querySelectorAll('.bg-meter-track')).toHaveLength(2)
    expect(detail().innerHTML).not.toContain('\x1b')

    // Details only: a neutral gauge icon entry, no percentage, no bar.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', meters: [], details: [{ label: 'Codex credits', value: '3000' }] } })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(true)
    expect(w.findAll('[data-testid="plugin-meter"]')).toHaveLength(0)
    expect(w.find('[data-testid="plugin-footer-details-entry"] svg').exists()).toBe(true)
    expect(w.find('button').text()).not.toMatch(/%|3,000/)
    expect(rows()).toHaveLength(1)
    expect(rows()[0].textContent).toContain('Codex credits')
    expect(rows()[0].textContent).toContain('3,000')
    expect(detail().querySelectorAll('.bg-meter-track')).toHaveLength(0)
    // Nothing at all hides the block; details never subscribe to raw usage.
    env.sock().event('plugins.sidebarChanged', { items: [], footer: { title: 'Plan usage', meters: [], details: [] } })
    await nextTick()
    expect(w.find('[data-testid="plugin-footer"]').exists()).toBe(false)
    expect(env.sock().sent.some((f) => f.method === 'usage.plans')).toBe(false)
    w.unmount()
  })


  it('clamps the remaining share for vertical quota bars', () => {
    expect(barFillPercent(100)).toBe(100)
    expect(barFillPercent(25)).toBe(25)
    expect(barFillPercent(0)).toBe(0)
    expect(barFillPercent(140)).toBe(100)
    expect(barFillPercent(-5)).toBe(0)
    expect(barFillPercent(Number.NaN)).toBe(0)
  })

  it('keeps composer rows free of todos extension views', async () => {
    const env = await boot()
    const { loadPref, savePref } = await import('@/stores/prefs')
    const { loadUIPrefs } = await import('@/stores/ui')
    savePref('todosPosition', 'sidebar')
    loadUIPrefs()

    const ExtensionStrip = (await import('@/features/notices/ExtensionStrip.vue')).default
    const tab = env.sessions.openSession({ session: 'a', cwd: '/home/u/proj' })!
    const steps = [{ id: '1', goal: 'Hidden task', status: 'in_progress' }]
    await env.reply(Methods.SessionSubscribe, snapshot('a', 1, []))
    const strip = mount(ExtensionStrip, { props: { tab } })
    expect(strip.text()).toBe('')

    tab.snapshot = snapshot('a', 2, [], {
      extensions: [{ key: 'tasks', renderer: 'todos', revision: 1, data: { steps } }],
    })
    await nextTick()
    expect(strip.text()).toBe('')
    expect(loadPref('todosPosition', '')).toBe('sidebar')
    strip.unmount()
  })

  it('appends new sidebar registrations after the divider and keeps offline positions', async () => {
    const widget = (id: string) => ({ kind: 'sidebar' as const, id, title: id })
    const env = await boot([], { pluginWidgets: [widget('notes.z')] })
    const { sections, moveSection, normalizeOrder } = await import('./sections')
    const ids = () => sections.value.map(row => row.id)
    expect(ids()).toEqual(['active', 'recent', 'divider', 'sidebar:notes.z'])
    moveSection('sidebar:notes.z', 'active')
    const info = env.daemonStore.daemon.info!
    info.pluginWidgets = [widget('notes.a'), widget('notes.z')]
    await nextTick()
    expect(ids()).toEqual(['sidebar:notes.z', 'active', 'recent', 'divider', 'sidebar:notes.a'])
    info.pluginWidgets = [widget('notes.b'), widget('notes.a')]
    await nextTick()
    expect(ids()).toEqual(['active', 'recent', 'divider', 'sidebar:notes.a', 'sidebar:notes.b'])
    moveSection('divider', 'recent')
    info.pluginWidgets.push(widget('notes.z'))
    await nextTick()
    expect(ids()).toEqual(['sidebar:notes.z', 'active', 'divider', 'recent', 'sidebar:notes.a', 'sidebar:notes.b'])
    const { loadPref } = await import('@/stores/prefs')
    expect(loadPref('sidebar.sectionOrder', [])).toEqual(ids())
    expect(normalizeOrder(['recent', 'todo', 'active', 'recent'])).toEqual(['recent', 'divider', 'active'])
    expect(normalizeOrder(['recent', 'sidebar:todo.tasks', 'active'])).toEqual(['recent', 'divider', 'sidebar:todo.tasks', 'active'])
    expect(normalizeOrder(null)).toEqual(['active', 'recent', 'divider'])
  })

  it('shows plugin sidebar items as plain text and follows full replacements', async () => {
    const env = await boot([], { pluginSidebar: [{ id: 'notes.note', title: 'Pinned\nnote', text: 'buy milk' }] })
    const PluginPanel = (await import('./PluginPanel.vue')).default
    const w = mount(PluginPanel, { attachTo: document.body })
    await nextTick()
    const titles = () => w.findAll('[data-testid="plugin-sidebar-title"]').map((e) => e.text())
    const lines = () => w.findAll('[data-testid="plugin-sidebar-text"] span').map((e) => e.text())
    expect(titles()).toEqual(['Pinned note'])
    expect(lines()).toEqual(['buy milk'])

    // Markup stays text; escapes are stripped; at most four lines show.
    env.sock().event('plugins.sidebarChanged', { items: [
      { id: 'a.x', title: 'A', text: '<b>bold</b>\n\x1b[31mred\n3\n4\n5' },
      { id: 'b.hidden', title: 'B', text: '' },
    ] })
    await nextTick()
    expect(titles()).toEqual(['A'])
    expect(lines()).toEqual(['<b>bold</b>', 'red', '3', '4'])
    expect(w.find('b').exists()).toBe(false)

    env.sock().event('plugins.sidebarChanged', { items: [] })
    await nextTick()
    expect(w.find('[data-testid="plugin-sidebar"]').exists()).toBe(false)

    // The sidebar shows the browsed daemon's items, not the chat daemon's.
    env.workspace.pinned.value = { ...env.workspace.browsing.value, url: 'ws://other/ws', hasDraft: false, info: { ...env.daemonStore.daemon.info!, pluginSidebar: [{ id: 'o.x', title: 'Other', text: 'there' }] } }
    await nextTick()
    expect(titles()).toEqual(['Other'])
    env.workspace.pinned.value = null
    await nextTick()
    expect(w.find('[data-testid="plugin-sidebar"]').exists()).toBe(false)

    // A reconnect takes the new daemon.info; a disconnect clears everything.
    env.sock().event('plugins.sidebarChanged', { items: [{ id: 'a.x', title: 'A', text: 'x' }] })
    await nextTick()
    expect(titles()).toEqual(['A'])
    env.sock().drop()
    await flush()
    const connection = await import('@/stores/connection')
    connection.retryNow()
    env.sock().open()
    env.sock().reply(env.sock().request(Methods.DaemonInfo)!.id!, info({ pluginSidebar: [{ id: 'c.y', title: 'C', text: 'fresh' }] }))
    await flush()
    expect(titles()).toEqual(['C'])
    connection.disconnect()
    await flush()
    expect(w.find('[data-testid="plugin-sidebar"]').exists()).toBe(false)
    w.unmount()
  })


})

async function bootLoading(holdLive = false) {
  const env = await boot([{ name: 'P', cwd: '/home/u/proj', lastUsed: 1 }], {}, holdLive)
  return { ...env, w: await mountSidebar() }
}

describe('Sidebar history loading', () => {
  it('shows an inert skeleton instead of loading or empty text until the first list arrives', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await bootLoading()
    expect(env.pending(Methods.SessionsList)).toBeTruthy()
    const skeleton = env.w.get('[data-testid="history-skeleton"]')
    expect(skeleton.attributes('role')).toBe('status')
    const rows = skeleton.findAll('[aria-hidden="true"]')
    expect(rows).toHaveLength(6)
    expect(rows.slice(0, 5).every(row => row.element.children.length === 2)).toBe(true)
    expect(rows[5].element.children).toHaveLength(1) // Load more
    expect(skeleton.findAll('button, a, [tabindex]')).toHaveLength(0)
    expect(env.w.text()).not.toMatch(/No sessions found|暂未找到会话/)

    await env.reply(Methods.SessionsList, { sessions: [] })
    expect(env.w.find('[data-testid="history-skeleton"]').exists()).toBe(false)
    expect(env.w.text()).toMatch(/No sessions found|暂未找到会话/)
    env.w.unmount()
  })

  it.each([true, false])('reserves active rows only until the first live request settles (success: %s)', async success => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await bootLoading(true)
    const active = '[data-testid="active-skeleton"]'
    expect(env.w.get(active).findAll('[aria-hidden="true"]')).toHaveLength(2)
    await env.w.get('[data-testid="active-fold"]').trigger('click')
    expect(env.w.find(active).exists()).toBe(false)
    await env.w.get('[data-testid="active-fold"]').trigger('click')
    expect(env.w.find(active).exists()).toBe(true)
    if (success) await env.reply(Methods.SessionsLive, { sessions: [] })
    else await env.fail(Methods.SessionsLive, 'unavailable')
    expect(env.w.find(active).exists()).toBe(false)
    expect(env.w.get('[data-testid="active-heading"]').find('[data-testid="project-button"], [data-testid="project-setup"]').exists()).toBe(true)
    env.w.unmount()
  })

  it('replaces the skeleton with the failure notice', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await bootLoading()
    await env.fail(Methods.SessionsList, 'backend')
    expect(env.w.find('[data-testid="history-skeleton"]').exists()).toBe(false)
    expect(env.w.text()).toMatch(/History unavailable|历史不可用/)
    env.w.unmount()
  })

  it('keeps loaded rows while a background refresh is in flight', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await bootLoading()
    await env.reply(Methods.SessionsList, { sessions: [{ file: '/s/a.jsonl', nativeId: 'na', cwd: '/home/u/proj', modified: 1, indexName: 'Alpha', nativeName: '', title: 'Alpha' }] })
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(200)
    expect(env.pending(Methods.SessionsList)).toBeTruthy()
    expect(env.w.find('[data-testid="history-skeleton"]').exists()).toBe(false)
    expect(env.w.get('[data-testid="history-title"]').text()).toContain('Alpha')
    env.w.unmount()
  })
})

describe('sidebar footer', () => {
  it('fits inline (<3) and stacked (3+) footer quota items beside the daemon name and folds overflow into +N', () => {
    expect(visibleBars(0, 288)).toBe(0)
    expect(visibleBars(1, 211)).toBe(1) // inline: 1 item fits narrow sidebar
    expect(visibleBars(2, 211)).toBe(2) // inline: 2 items fit 220px sidebar
    expect(visibleBars(2, 288)).toBe(2) // inline: 2 items fit 288px sidebar
    expect(visibleBars(2, 100)).toBe(0) // ultra-narrow: only "+2"
    expect(visibleBars(3, 211)).toBe(3) // 220px sidebar fits 3 stacked items
    expect(visibleBars(4, 211)).toBe(2) // narrow sidebar folds to 2 + "+2"
    expect(visibleBars(3, 240)).toBe(3) // 320px phone drawer fits 3 items
    expect(visibleBars(5, 288)).toBe(5) // 288px sidebar fits 5 items
    expect(visibleBars(8, 288)).toBe(4) // 4 items plus "+4"
    expect(visibleBars(8, 279)).toBe(3) // default 288px sidebar (279px inner footer) shows 3 items plus "+5" to keep daemon name legible
    expect(visibleBars(8, 411)).toBe(8) // wide sidebar shows all 8 items
    expect(visibleBars(4, 100)).toBe(0) // only "+4"
  })

  it('uses horizontal inline layout for <3 meters and stacked layout for 3+ meters with +N overflow', async () => {
    const env = await boot([{ name: 'P', cwd: '/home/u/proj' }])
    const PluginFooter = (await import('./PluginFooter.vue')).default
    env.daemonStore.daemon.info = { ...env.daemonStore.daemon.info!, pluginFooter: { title: 'QUOTA', meters: [
      { label: 'Codex', logo: 'hex-knot', percent: 62 },
      { label: 'Claude', logo: 'starburst', percent: 12 },
    ] } }
    const w = mount(PluginFooter, { attachTo: document.body })
    await nextTick()
    const pair = w.findAll('[data-testid="plugin-meter"]')
    expect(pair).toHaveLength(2)
    expect(pair.map((el) => el.attributes('data-style'))).toEqual(['inline', 'inline'])
    expect(pair.every((el) => el.classes().includes('flex-row'))).toBe(true)
    expect(pair.map((el) => el.find('[data-testid="plugin-meter-value"]').text())).toEqual(['62%', '12%'])
    w.unmount()

    env.daemonStore.daemon.info = { ...env.daemonStore.daemon.info!, pluginFooter: { title: 'Plan usage', meters: [
      { label: 'Codex', short: 'Cx', percent: 50 },
      { label: 'Claude', short: 'Cl', percent: 40 },
      { label: 'Opus', short: 'Op', percent: 30 },
    ] } }
    const w2 = mount(PluginFooter, { attachTo: document.body, props: { max: 1 } })
    await nextTick()
    const items = w2.findAll('[data-testid="plugin-meter"]')
    expect(items).toHaveLength(1)
    expect(items[0].attributes('data-style')).toBe('gauge')
    expect(items[0].classes()).toContain('flex-col')
    expect(items[0].attributes('style')).toContain(`min-width: ${GAUGE_WIDTH}px`)
    expect(items[0].find('[data-testid="plugin-meter-value"]').text()).toBe('50%')
    expect(w2.find('[data-testid="plugin-meter-more"]').text()).toBe('+2')
    expect(w2.find('button').text().replace(/\s+/g, '')).toBe('50%+2')
    await w2.find('button').trigger('click')
    await nextTick()
    const detail = document.querySelector('[data-testid="plugin-footer-detail"]')!
    for (const l of ['Codex', 'Claude', 'Opus']) expect(detail.textContent).toContain(l)
    w2.unmount()
  })
})

describe('commands', () => {
  it('registers project, resume, name and delete', async () => {
    vi.resetModules()
    const ext = await import('@/ext')
    const { installFeatures } = await import('@/features')
    installFeatures()
    const names = ext.commands().map((c) => c.name)
    for (const n of ['project', 'resume', 'name', 'delete']) expect(names).toContain(n)
    expect(names).not.toContain('sidebar')
  })
})
