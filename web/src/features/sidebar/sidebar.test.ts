import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { Methods } from '@/protocol/types'
import { flush, info, snapshot } from '../../../tests/helpers'
import { boot, live, mountSidebar, sum } from '../../../tests/sidebar-helpers'

afterEach(() => {
  vi.useRealTimers()
  document.body.innerHTML = ''
})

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
    const cold = { total: 3, next: 'two', titlesPending: true, sessions: [sum('/a', { logicalId: 'a', name: 'Known' }), sum('/b', { logicalId: 'b' })] }
    await env.reply(Methods.SessionsList, cold)
    expect(w.find('[data-testid="history-skeleton"]').exists()).toBe(true)
    expect(titles()).toEqual([])
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    env.sock().event('sessions.live', { sessions: [
      live('h1', '/unnamed', 'working'),
      live('h2', '/active', 'working', { title: 'In progress' }),
    ] })
    await flush()
    expect(titles()).toEqual(['In progress'])
    env.sock().event('sessions.live', { sessions: [] })
    const warm = { ...cold, titlesPending: false, sessions: [cold.sessions[0], { ...cold.sessions[1], firstMessage: 'Resolved' }] }
    await refresh()
    expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ projectCwd: '/p' })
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
    await env.reply(Methods.SessionsList, { total: 3, sessions: [{ ...last, name: 'Ready' }] })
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
    expect(count()).toBe(0)
    await vi.advanceTimersByTimeAsync(200)
    expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ projectCwd: '/other' })
    await env.reply(Methods.SessionsList, first)
    expect(count()).toBe(5)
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
    const params = { projectCwd: '/p', indexed: true, limit: 20 }
    expect(env.pending(Methods.SessionsList)?.params).toEqual(params)
    const owner = { source: status === 'waiting' ? 'other' : undefined, availability: 'available', nativeDelete }
    const running = sum(file, { ...owner, logicalId, name: status === 'waiting' ? '' : 'In progress' })
    const idle = sum(file ? '/p/last' : '', { ...owner, logicalId: 'last', name: 'Later idle' })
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
      const matches = history.findAll('li').filter(li => li.text().includes('In progress'))
      expect(matches).toHaveLength(1)
      expect(matches[0].get('[data-testid="session-entry"]').attributes('title')).toBe(file || running.logicalId)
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
    expect(w.findAll('[data-testid="history-row"]')).toHaveLength(21)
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
    expect(w.findAll('[data-testid="history-row"]')).toHaveLength(22)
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
    expect(waiting().map(row => row.get('[data-testid="active-title"] + [data-testid="waiting-mark"]').text())).toEqual(['?', '?'])
    env.sock().event('sessions.live', { sessions: [first, { ...second, status: 'idle' }, hidden] })
    await nextTick()
    expect(waiting()).toHaveLength(1)
    expect(env.sessions.activeTab.value).toBe(current)
    expect(env.sock().methods()).not.toContain(Methods.SessionDialog)
    w.unmount()
  })

  it('renders threads with live state markers and reloads after sessions.changed', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/home/u/proj', lastUsed: 1 }])
    const w = await mountSidebar()
    const list = env.pending(Methods.SessionsList)!
    expect(list.params).toMatchObject({ projectCwd: '/home/u/proj' })
    env.sock().event('sessions.live', {
      sessions: [live('h1', '/s/child.jsonl', 'working'), live('h2', '/s/root.jsonl', 'waiting'), live('h3', '', 'working', { cwd: '/home/u/proj', title: 'Fresh run' })],
    })
    await env.reply(Methods.SessionsList, {
      sessions: [sum('/s/child.jsonl', { parentFile: '/s/root.jsonl', name: 'Child' }), sum('/s/root.jsonl', { name: 'Root' }), sum('/s/idle.jsonl', { name: 'Idle' })],
    })
    await nextTick()
    const rows = w.findAll('[data-testid="history-row"]')
    expect(rows.map((r) => [r.find('[data-testid="history-title"]').text(), r.attributes('data-depth'), r.attributes('data-state')])).toEqual([
      ['Root', '0', 'waiting'],
      ['Child', '1', 'working'],
      ['Idle', '0', ''],
    ])
    expect(rows[0].text()).toContain('?')
    expect(rows[1].find('.mg-sweep').exists()).toBe(true)
    expect(rows[2].find('.mg-sweep').exists()).toBe(false)
    expect(rows[2].text()).not.toContain('?')
    expect(w.find('[data-testid="history-live"]').text()).toContain('Fresh run')
    // Live work joins ACTIVE in the background, without a separate "Open" group.
    expect(w.text()).not.toMatch(/\bOpen\b|已打开/)
    expect(w.findAll('h2').map((h) => h.get('[data-testid$="-label"]').text())).toEqual(['Active', 'Recent'])
    expect(w.findAll('[data-testid="active-row"]').map(r => r.attributes('data-state'))).toEqual(['working', 'waiting', 'working'])
    // RECENTS is paged: its heading shows no count.
    expect(w.find('[data-testid="recent-count"]').exists()).toBe(false)

    // Viewing Root adds no second row to RECENTS, and RECENTS never marks the
    // viewed session: only its ACTIVE row is highlighted.
    expect(w.get('[data-testid="open-home"]').attributes('data-active')).toBe('true')
    await w.get('[data-testid="new-session"]').trigger('click')
    expect(w.get('[data-testid="new-session"]').attributes('data-active')).toBe('true')
    env.sessions.openSession({ session: 'h2', file: '/s/root.jsonl', cwd: '/home/u/proj' })
    await nextTick()
    const merged = w.findAll('[data-testid="history-row"]')
    expect(merged).toHaveLength(3)
    expect(merged.some((r) => r.classes().includes('bg-selected'))).toBe(false)
    expect(w.get('[data-testid="history"]').find('[aria-current]').exists()).toBe(false)
    expect(merged[0].attributes('data-state')).toBe('waiting')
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
    expect(env.sessions.activeTabs.value.at(-1)?.summary?.status).toBe('waiting')
    expect(count()).toBe(env.sessions.MAX_BACKGROUND)
    await rows().at(-1)!.get('[data-testid="active-entry"]').trigger('click')
    expect(env.sessions.activeTab.value?.session).toBe('work99')
    expect(count()).toBe(env.sessions.MAX_BACKGROUND + 1)
    expect(rows()).toHaveLength(100)
    w.unmount()
  })

  it('previews five recent sessions and expands a single page without another request', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([{ name: 'P', cwd: '/home/u/proj', lastUsed: 1 }])
    const w = await mountSidebar()
    const names = Array.from({ length: 14 }, (_, i) => 'S' + (i + 1))
    env.sock().event('sessions.live', { sessions: [live('h13', '/s/S13.jsonl', 'working', { logicalId: 'id-S13', name: 'S13' })] })
    await env.reply(Methods.SessionsList, { sessions: names.map((n) => sum('/s/' + n + '.jsonl', { name: n, logicalId: 'id-' + n })) })
    await nextTick()
    const titles = () => w.findAll('[data-testid="history-title"]').map((r) => r.text())
    expect(titles()).toEqual(names.slice(0, 5))
    const button = w.get('[data-testid="recent-load-more"]')
    await button.trigger('click')
    expect(titles()).toEqual(names)
    expect(button.text()).toBe('Show less')
    expect(env.pending(Methods.SessionsList)).toBeUndefined()
    // Viewing one adds no second RECENTS row: it is in ACTIVE.
    env.sessions.openSession({ session: '', logicalId: 'id-S12', file: '/s/S12.jsonl', cwd: '/home/u/proj' })
    expect(env.pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'id-S12' })
    await nextTick()
    expect(titles()).toEqual(names)
    // Each section folds from its heading and remembers it.
    await w.get('[data-testid="recent-fold"]').trigger('click')
    expect(w.find('[data-testid="history"]').exists()).toBe(false)
    expect(w.get('[data-testid="recent-fold"]').attributes('aria-expanded')).toBe('false')
    expect(w.findAll('[data-testid="active-row"]')).toHaveLength(2)
    await w.get('[data-testid="active-fold"]').trigger('click')
    expect(w.find('[data-testid="active"]').exists()).toBe(false)
    expect(w.get('[data-testid="active-fold"]').text()).toContain('2') // the count while folded
    await w.get('[data-testid="active-fold"]').trigger('click')
    await w.get('[data-testid="recent-fold"]').trigger('click')
    expect(titles()).toEqual(names)
    // A refresh replaces the loaded rows.
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(400)
    // The active tab still opening also looks up its title by logical ID.
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ indexed: true, logicalIds: ['id-S12'] })
    await env.reply(Methods.SessionsList, { sessions: [sum('/s/S12.jsonl', { name: 'S12', logicalId: 'id-S12' })] })
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ indexed: true, projectCwd: '/home/u/proj', limit: 20 })
    await env.reply(Methods.SessionsList, { sessions: names.slice(0, 10).map((n) => sum('/s/' + n + '.jsonl', { name: n, logicalId: 'id-' + n })) })
    await nextTick()
    expect(w.findAll('[data-testid="session-entry"]')).toHaveLength(10)
    // Both the background run and the viewed session stay in ACTIVE after leaving history.
    expect(w.findAll('[data-testid="active-title"]').map((x) => x.text())).toEqual(['S12', 'S13'])
    w.unmount()
    vi.useRealTimers()
  })

  it('ACTIVE lists viewed sessions above RECENTS with temporary marks and project prefixes; × closes at once', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const env = await boot([
      { name: 'P', cwd: '/home/u/proj', lastUsed: 2 },
      { name: 'alpha', cwd: '/home/u/alpha', lastUsed: 1 },
    ], { hostname: 'devbox' })
    const w = await mountSidebar()
    expect(w.find('[data-testid="active"]').exists()).toBe(false) // empty: no section
    env.sock().event('sessions.live', { sessions: [live('h1', '/s/run.jsonl', 'working', { cwd: '/home/u/proj' }), live('h2', '/a/idle.jsonl', 'idle', { cwd: '/home/u/alpha' })] })
    await env.reply(Methods.SessionsList, { sessions: [sum('/s/run.jsonl', { name: 'Run', cwd: '/home/u/proj' })] })
    await nextTick()
    expect(w.findAll('[data-testid="active-row"]')).toHaveLength(1)
    expect(w.get('[data-testid="active-row"]').attributes('data-state')).toBe('working')
    expect(w.get('[data-testid="active-entry"]').attributes('data-active')).toBe('false')
    expect(env.pending(Methods.SessionSubscribe)?.params).toMatchObject({ session: 'h1' })
    env.sessions.openSession({ session: 'h1' })
    await env.reply(Methods.SessionSubscribe, snapshot('h1', 1, [], { file: '/s/run.jsonl', cwd: '/home/u/proj', name: 'Run', busy: true, status: 'working', working: { active: true, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 } }))
    env.sessions.openSession({ session: 'h2' })
    await env.reply(Methods.SessionSubscribe, snapshot('h2', 1, [], { file: '/a/idle.jsonl', cwd: '/home/u/alpha', name: 'Elsewhere' }))
    await nextTick()
    // ACTIVE comes first and shows the number of sessions.
    expect(w.findAll('h2').map((h) => h.get('[data-testid$="-label"]').text())).toEqual(['Active', 'Recent'])
    expect(w.get('[data-testid="active-count"]').text()).toBe('2')
    const rows = w.findAll('[data-testid="active-row"]')
    expect(rows.map((r) => r.get('[data-testid="active-title"]').text())).toEqual(['Elsewhere', 'Run'])
    expect(w.findAll('[data-testid="row-daemon"]')).toHaveLength(0)
    expect(rows.map((r) => r.get('[data-testid="active-row-label"]').attributes('title'))).toEqual(['alpha/Elsewhere', 'P/Run'])
    const [elsewhere, run] = rows
    // Only the running row has a spinner after its title.
    expect(w.findAll('[data-testid="state-dot"]')).toHaveLength(0)
    expect(run.get('[data-testid="active-title"]').classes()).not.toContain('mg-sweep')
    expect(run.find('[data-testid="active-title"] + [data-testid="active-spinner"]').exists()).toBe(true)
    expect(elsewhere.find('[data-testid="active-spinner"]').exists()).toBe(false)
    expect(elsewhere.get('[data-testid="active-title"]').classes()).not.toContain('mg-sweep')
    // A run that ends while another session is viewed gets a green check where
    // the spinner was, until it is viewed.
    env.sock().event('session.patch', { session: 'h1', revision: 2, meta: { ...snapshot('h1', 1, [], { file: '/s/run.jsonl', cwd: '/home/u/proj', name: 'Run' }).meta, busy: false, status: 'idle', working: { active: false, present: true, started: '', ended: '', turn: 1, input: 0, output: 0 } } })
    await nextTick()
    await nextTick()
    expect(run.find('[data-testid="active-spinner"]').exists()).toBe(false)
    expect(run.find('[data-testid="state-dot"]').attributes('data-dot')).toBe('done')
    expect(run.find('[data-testid="active-title"] + [data-testid="state-dot"]').exists()).toBe(true)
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
    expect(elsewhere.get('[data-testid="active-title"]').classes()).toContain('text-selected-fg')
    expect(elsewhere.get('[data-testid="active-title"]').classes()).not.toContain('font-semibold')
    // RECENTS has no dots and no other project's session.
    const recent = w.get('[data-testid="history"]')
    expect(recent.findAll('[data-testid="state-dot"]')).toHaveLength(0)
    expect(recent.text()).not.toContain('Elsewhere')
    // × closes at once: no dialog, only an unsubscribe.
    await elsewhere.get('[data-testid="active-close"]').trigger('click')
    await nextTick()
    expect(document.querySelector('[role="dialog"]')).toBeNull()
    expect(w.findAll('[data-testid="active-title"]').map((x) => x.text())).toEqual(['Run'])
    // Only this project's sessions are left: no repeated project prefix.
    expect(w.findAll('[data-testid="row-project"]')).toHaveLength(0)
    expect(w.get('[data-testid="active-row-label"]').attributes('title')).toBe('P/Run')
    const sent = env.sock().sent.map((f) => f.method)
    expect(sent).toContain(Methods.SessionUnsubscribe)
    expect(sent).not.toContain(Methods.SessionClose)
    expect(env.sessions.activeTab.value!.session).toBe('h1') // the closed one was viewed: its neighbor now
    w.unmount()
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
    expect(env.w.find('[data-testid="active-heading"]').exists()).toBe(false)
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
    await env.reply(Methods.SessionsList, { sessions: [{ file: '/s/a.jsonl', nativeId: 'na', cwd: '/home/u/proj', modified: 1, name: 'Alpha' }] })
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(200)
    expect(env.pending(Methods.SessionsList)).toBeTruthy()
    expect(env.w.find('[data-testid="history-skeleton"]').exists()).toBe(false)
    expect(env.w.get('[data-testid="history-title"]').text()).toContain('Alpha')
    env.w.unmount()
  })
})

describe('commands', () => {
  it('registers project, resume, name and delete', async () => {
    const ext = await import('@/ext')
    const { installFeatures } = await import('@/features')
    installFeatures()
    const names = ext.commands().map((c) => c.name)
    for (const n of ['project', 'resume', 'name', 'delete']) expect(names).toContain(n)
    expect(names).not.toContain('sidebar')
  })
})

