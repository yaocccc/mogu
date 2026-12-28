import { afterEach, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { Methods } from '@/protocol/types'
import { flush } from '../../../tests/helpers'
import { sum, boot, cleanupSidebar } from '../../../tests/sidebar-helpers'

afterEach(cleanupSidebar)

/** Boots a logical-sessions daemon and opens the resume dialog for /p. */
async function bootResume() {
  const env = await boot([], { })
  return { ...env, picker: mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } }) }
}

it('keeps delegates together and aligns forks and orphans with the root', async () => {
  const { picker, ...env } = await bootResume()
  await env.reply(Methods.SessionsList, { sessions: [
    sum('/root', { logicalId: 'root' }),
    sum('/a', { logicalId: 'a', delegatedBy: 'root', name: 'First' }),
    sum('/fork', { parentLogicalId: 'a', name: 'Fork' }),
    sum('/b', { delegatedBy: 'root', name: 'Second' }),
    sum('/orphan', { delegatedBy: 'missing' }),
  ] })
  const rows = picker.findAll('[role="option"]')
  expect(rows.map(row => row.get<HTMLElement>('.group').element.style.paddingLeft))
    .toEqual(['', '16px', '16px', '', ''])
  expect(rows[2].text()).toContain('Second')
  expect(rows[3].text()).toContain('Fork')
  expect(picker.text()).not.toMatch(/[├└]─|↳/)
  picker.unmount()
})

it('shows the linked checkout in current project history and opens by identity', async () => {
  const { picker, ...env } = await bootResume()
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ projectCwd: '/p', indexed: true, limit: 20 })
  await env.reply(Methods.SessionsList, { sessions: [
    sum('/a', { logicalId: 'linked', cwd: '/tree', projectCwd: '/p', name: 'Topic' }),
  ] })
  const row = picker.get('[role="option"]')
  expect(row.text()).toContain('/tree')
  await row.trigger('mousedown')
  expect(env.pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'linked' })
  expect(env.sock().methods()).not.toContain(Methods.WorktreesList)
  picker.unmount()
})

it('debounces indexed search, scopes it on the daemon and refreshes title matches in place', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const { picker, ...env } = await bootResume()
  const input = picker.get('[data-testid="resume-filter"]')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ projectCwd: '/p', indexed: true, limit: 20 })
  await env.reply(Methods.SessionsList, { total: 601, sessions: [sum('/a')], next: 'more', discovery: [{ instance: 'pi' }, { instance: 'cx' }] })
  // Neither a loaded/total count nor a load button: scrolling fetches more.
  expect(picker.find('[data-testid="resume-count"]').exists()).toBe(false)
  expect(picker.find('[data-testid="resume-load-more"]').exists()).toBe(false)
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  await input.setValue('need')
  await input.setValue(' needle ')
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  await vi.advanceTimersByTimeAsync(220)
  const stale = env.pending(Methods.SessionsList)!
  expect(stale.params).toEqual({ projectCwd: '/p', indexed: true, limit: 20, query: 'needle' })
  await picker.get('[data-backend="pi"]').trigger('click')
  const last = env.sock().sent.at(-1)!
  const params = { cwd: '', indexed: true, limit: 20, query: 'needle', source: 'pi' }
  expect(last.params).toEqual(params)
  env.sock().reply(last.id!, { total: 0, sessions: [], titlesPending: true })
  env.sock().reply(stale.id!, { total: 1, sessions: [sum('/stale')] })
  await flush()
  expect(picker.text()).toContain('Searching')
  expect(picker.findAll('[role="option"]')).toHaveLength(0)
  const before = env.sock().sent.length
  env.sock().event('sessions.changed', {})
  await flush()
  env.sock().event('sessions.changed', {})
  await vi.advanceTimersByTimeAsync(200)
  expect(env.sock().sent.slice(before).filter(f => f.method === Methods.SessionsList).map(f => f.params)).toEqual([params])
  // A server match on ID/first prompt need not have the query in its title.
  env.sock().reply(env.sock().sent.at(-1)!.id!, { total: 1, sessions: [sum('/other', { logicalId: 'needle', source: 'pi', name: 'A result' })] })
  await flush()
  expect(picker.get('[role="option"]').text()).toContain('A result')
  expect(picker.text()).not.toContain('Searching')
  picker.unmount()
})

it('keeps the resume selection until a complete title page arrives and releases a truly untitled row', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const { picker, ...env } = await bootResume()
  const change = async () => {
    env.sock().event('sessions.changed', {})
    await vi.advanceTimersByTimeAsync(200)
  }
  const a = sum('', { logicalId: 'a', name: 'First' })
  const b = sum('', { logicalId: 'b' })
  await env.reply(Methods.SessionsList, { total: 4, next: 'two', titlesPending: true, sessions: [a, b] })
  expect(picker.find('[data-testid="resume-skeleton"]').exists()).toBe(true)
  expect(picker.findAll('[role="option"]')).toHaveLength(0)
  await change()
  const head = { total: 4, next: 'two', sessions: [a, { ...b, firstMessage: 'Second' }] }
  await env.reply(Methods.SessionsList, head)
  const input = picker.get('[data-testid="resume-filter"]')
  await input.trigger('keydown', { key: 'ArrowDown' })
  expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ cursor: 'two' })
  const tail = { total: 4, sessions: [sum('', { logicalId: 'c', name: 'Third' }), sum('', { logicalId: 'd' })] }
  await env.reply(Methods.SessionsList, { ...tail, titlesPending: true })
  expect(picker.findAll('[role="option"]')).toHaveLength(2)
  expect(picker.get('[aria-selected="true"]').text()).toContain('Second')
  await input.trigger('keydown', { key: 'ArrowDown' })
  await picker.get('[role="listbox"]').trigger('scroll')
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  await change()
  await env.reply(Methods.SessionsList, head)
  expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ cursor: 'two' })
  await env.reply(Methods.SessionsList, tail)
  expect(picker.get('[aria-selected="true"]').text()).toContain('Second')
  expect(picker.findAll('[role="option"]')).toHaveLength(4)
  expect(picker.text()).toContain('Untitled session')
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  picker.unmount()
})

it('appends pages on demand, preserves them on background refresh and restarts a stale cursor once', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const { picker, ...env } = await bootResume()
  const params = { projectCwd: '/p', indexed: true, limit: 20 }
  const first = { total: 3, next: 'page2', sessions: [sum('/a')] }
  await env.reply(Methods.SessionsList, first)
  // Opening the dialog fetches one page only. Scrolling to the end appends
  // the next one, once, however many scroll events arrive meanwhile.
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  const box = picker.get('[role="listbox"]')
  await box.trigger('wheel', { deltaY: -40 })
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  const before = env.sock().sent.length
  await box.trigger('scroll')
  await box.trigger('scroll')
  await box.trigger('wheel', { deltaY: 40 })
  expect(env.sock().sent.slice(before).filter(f => f.method === Methods.SessionsList)).toHaveLength(1)
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...params, cursor: 'page2' })
  env.sock().event('sessions.changed', {})
  await vi.advanceTimersByTimeAsync(200)
  await env.reply(Methods.SessionsList, { total: 3, sessions: [sum('/b')], next: 'page3' })
  expect(env.pending(Methods.SessionsList)?.params).toEqual(params)
  await env.reply(Methods.SessionsList, first)
  expect(picker.findAll('[role="option"]')).toHaveLength(2)
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  // Down at the last row fetches the next page rather than wrapping to the top.
  const input = picker.get('[data-testid="resume-filter"]')
  await input.trigger('keydown', { key: 'ArrowDown' })
  await input.trigger('keydown', { key: 'ArrowDown' })
  expect(picker.get('[aria-selected="true"]').attributes('data-index')).toBe('1')
  const third = env.pending(Methods.SessionsList)!
  expect(third.params).toEqual({ ...params, cursor: 'page3' })
  await env.fail(Methods.SessionsList, 'unavailable', 'list_changed')
  expect(env.pending(Methods.SessionsList)?.params).toEqual(params)
  await env.reply(Methods.SessionsList, { total: 1, sessions: [sum('/latest')] })
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  expect(picker.get('[role="option"]').text()).toContain('latest')
  await picker.get('[role="listbox"]').trigger('scroll')
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  picker.unmount()
})

it('keeps the selected session when loading an older parent moves a fork', async () => {
  const { picker, ...env } = await bootResume()
  const input = picker.get('[data-testid="resume-filter"]')
  const sessions = Array.from({ length: 20 }, (_, i) => sum('', {
    logicalId: 's' + i, name: 'Session ' + i, parentLogicalId: i === 0 ? 'parent' : undefined,
  }))
  await env.reply(Methods.SessionsList, { total: 21, sessions, next: 'page2' })
  for (let i = 0; i < 17; i++) await input.trigger('keydown', { key: 'ArrowDown' })
  const selected = () => picker.get('[aria-selected="true"]').text()
  expect(selected()).toContain('Session 17')
  expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ cursor: 'page2' })
  await env.reply(Methods.SessionsList, { total: 21, sessions: [sum('', { logicalId: 'parent', name: 'Parent' })] })
  expect(selected()).toContain('Session 17')
  await input.trigger('keydown', { key: 'Enter' })
  expect(env.pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 's17' })
  picker.unmount()
})

it('only enumerates the full archive for explicit clear, never confirming a partial or filtered set', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([], { })
  const { ui, closeLayer } = await import('@/stores/ui')
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  await env.reply(Methods.SessionsList, { total: 0, sessions: [] })
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  const a = sum('/a', { logicalId: 'a' })
  const b = sum('/b', { logicalId: 'b' })
  const head = { total: 2, sessions: [a], next: 'archive2' }
  await env.reply(Methods.SessionsList, head)
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  await picker.get('[data-testid="resume-filter"]').setValue('unmatched')
  await vi.advanceTimersByTimeAsync(220)
  const scope = { cwd: '', indexed: true, limit: 20, hidden: true }
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, query: 'unmatched' })
  await env.reply(Methods.SessionsList, { total: 0, sessions: [] })
  const clear = picker.get('[data-testid="resume-clear"]')
  await clear.trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual(scope)
  await env.reply(Methods.SessionsList, head)
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, cursor: 'archive2' })
  await env.reply(Methods.SessionsList, { total: 2, sessions: [] })
  expect(ui.layers).toHaveLength(0)
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  await clear.trigger('click')
  await env.reply(Methods.SessionsList, head)
  await env.reply(Methods.SessionsList, { total: 2, sessions: [b] })
  expect(ui.layers[0].props.message).toMatch(/2 archived sessions/)
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  closeLayer()
  picker.unmount()
})

it('preserves the query and ignores late results when switching resume scopes', async () => {
  const { picker, ...env } = await bootResume()
  const input = picker.get('[data-testid="resume-filter"]')
  await input.setValue('find')
  await input.trigger('keydown', { key: 'Tab' })
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  const requests = env.sock().sent.filter(f => f.method === Methods.SessionsList)
  expect(requests.map(f => f.params)).toEqual([
    { projectCwd: '/p', limit: 20, indexed: true }, { cwd: '', limit: 20, indexed: true, query: 'find' },
    { cwd: '', hidden: true, limit: 20, indexed: true, query: 'find' },
  ])
  env.sock().reply(requests[2].id!, { total: 1, sessions: [
    sum('', { logicalId: 'wanted', cwd: '/other', name: 'Find this' }),
  ] })
  for (const req of requests.slice(0, 2)) env.sock().reply(req.id!, { sessions: [
    sum('', { logicalId: 'unrelated', name: 'Find stale' }),
  ] })
  await flush(10)
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  expect(picker.get('[role="option"]').text()).toContain('/other')
  await input.trigger('keydown', { key: 'Enter' })
  expect(env.pending(Methods.SessionsRestore)?.params).toEqual({ logicalId: 'wanted' })
  expect(env.pending(Methods.SessionOpen)).toBeUndefined()
  await env.reply(Methods.SessionsRestore, {})
  expect(env.pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'wanted' })
  expect(env.sessions.activeTab.value?.cwd).toBe('/other')
  picker.unmount()
})

it('groups by exact source across pages and projects, retaining search and isolating cursor chains', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([], { })
  const { loadPreview } = await import('@/stores/modelPreviews')
  const loaded = loadPreview(env.sessions.newDraft('/p'))
  await env.reply(Methods.ModelsPreview, { routes: [
    { backendId: 'archived', backendName: 'Pi', routeId: 'r1' },
    { backendId: 'archived', backendName: 'Pi', routeId: 'r2' },
    { backendId: 'pi', backendName: 'Pi', routeId: 'r3' },
  ] })
  await loaded
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  await env.reply(Methods.SessionsList, {
    discovery: [{ instance: 'pi' }, { instance: 'cx' }],
    sessions: [sum('/legacy', { source: 'mixed' }), sum('/old', { source: 'inactive' }), sum('/empty')],
  })
  const backends = () => picker.findAll('[data-testid="resume-backend"]')
  expect(backends().map(b => b.text())).toEqual(['Pi (archived)', 'Pi (pi)', 'cx', 'inactive'])
  // One inert divider sits between Archived and the first backend.
  const separators = picker.findAll('[data-testid="resume-scope-separator"]')
  expect(separators).toHaveLength(1)
  expect(separators[0].attributes('aria-hidden')).toBe('true')
  expect(separators[0].element.tagName).toBe('SPAN')
  expect((separators[0].element.previousElementSibling as HTMLElement).dataset.testid).toBe('resume-archived')
  expect(separators[0].element.nextElementSibling).toBe(backends()[0].element)
  expect(env.sock().methods().filter(m => m === Methods.ModelsPreview)).toHaveLength(1)
  const input = picker.get('[data-testid="resume-filter"]')
  await input.setValue('find')
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  await env.reply(Methods.SessionsList, { sessions: [sum('/archive', { name: 'Find deleted', source: 'archived' })] })
  await input.trigger('keydown', { key: 'Tab' })
  expect(backends()[0].attributes('aria-pressed')).toBe('true')
  expect(picker.find('[data-testid="resume-clear"]').exists()).toBe(false)
  const scope = { cwd: '', limit: 20, indexed: true, query: 'find' }
  const pi = sum('/pi', { logicalId: 'one', source: 'pi', name: 'Find Pi' })
  const pi2 = sum('/pi2', { logicalId: 'two', cwd: '/r', source: 'pi', name: 'Find Pi 2' })
  const cross = sum('/elsewhere', { logicalId: 'three', cwd: '/q', source: 'archived', name: 'Find cross-project' })
  const prefix = sum('/prefix', { logicalId: 'four', source: 'pi-secondary', name: 'Find prefix' })
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, source: 'archived' })
  await env.reply(Methods.SessionsList, { next: 'more', sessions: [cross] })
  await picker.get('[role="listbox"]').trigger('scroll')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, source: 'archived', cursor: 'more' })
  // Each source has its own chain. A late page cannot replace the new results.
  await input.trigger('keydown', { key: 'Tab' })
  await env.reply(Methods.SessionsList, { sessions: [sum('/stale', { source: 'archived', name: 'Find stale' })] })
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, source: 'pi' })
  await env.reply(Methods.SessionsList, { next: 'pi-more', sessions: [pi, prefix] })
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  expect(picker.get('[role="option"]').text()).toContain('Find Pi')
  await picker.get('[role="listbox"]').trigger('scroll')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, source: 'pi', cursor: 'pi-more' })
  await env.reply(Methods.SessionsList, { sessions: [pi2] })
  expect(picker.findAll('[role="option"]')).toHaveLength(2)
  expect(picker.text()).toContain('Find Pi 2')
  await input.trigger('keydown', { key: 'Tab', shiftKey: true })
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, source: 'archived' })
  await env.reply(Methods.SessionsList, { sessions: [cross] })
  expect(picker.get('[role="option"]').text()).toContain('Find cross-project')
  expect(picker.get('[role="option"]').text()).toContain('/q')
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  expect((input.element as HTMLInputElement).value).toBe('find')
  await picker.get('[data-testid="resume-all"]').trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual(scope)
  await env.reply(Methods.SessionsList, { sessions: [pi, pi2, cross, prefix] })
  expect(picker.findAll('[role="option"]')).toHaveLength(4)
  await backends()[1].trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, source: 'pi' })
  await env.reply(Methods.SessionsList, { sessions: [pi, pi2] })
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  env.daemonStore.daemon.historyVersion++
  await vi.advanceTimersByTimeAsync(200)
  await env.reply(Methods.SessionsList, { sessions: [sum('/updated', { name: 'Find updated', source: 'pi' })] })
  expect(picker.get('[role="option"]').text()).toContain('Find updated')
  expect(backends().map(b => b.text())).toEqual(['Pi (archived)', 'Pi (pi)', 'cx', 'inactive', 'pi-secondary'])
  picker.unmount()
})

it('shows no backend filter for a single instance, however many routes or sources name it', async () => {
  const env = await boot([], { })
  const { loadPreview } = await import('@/stores/modelPreviews')
  const loaded = loadPreview(env.sessions.newDraft('/p'))
  await env.reply(Methods.ModelsPreview, { routes: [
    { backendId: 'pi', backendName: 'Pi', routeId: 'r1' },
    { backendId: 'pi', backendName: 'Pi', routeId: 'r2' },
  ] })
  await loaded
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  await env.reply(Methods.SessionsList, {
    discovery: [{ instance: 'pi' }, { instance: '' }],
    sessions: [sum('/a', { source: 'pi' }), sum('/b', { source: 'mixed' }), sum('/c')],
  })
  const backends = () => picker.findAll('[data-testid="resume-backend"]')
  expect(backends()).toHaveLength(0)
  expect(picker.find('[data-testid="resume-scope-separator"]').exists()).toBe(false)
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  await env.reply(Methods.SessionsList, { sessions: [] })
  const input = picker.get('[data-testid="resume-filter"]')
  await input.trigger('keydown', { key: 'Tab' })
  expect(picker.get('[data-testid="resume-current"]').attributes('aria-pressed')).toBe('true')
  await env.reply(Methods.SessionsList, { sessions: [sum('/d', { source: 'codex' })] })
  expect(backends().map(b => b.attributes('data-backend'))).toEqual(['pi', 'codex'])
  expect(picker.findAll('[data-testid="resume-scope-separator"]')).toHaveLength(1)
  picker.unmount()
})

it('forgets the old backend selection and results on reconnect', async () => {
  const { picker, ...env } = await bootResume()
  await env.reply(Methods.SessionsList, { discovery: [{ instance: 'all' }, { instance: 'second' }], sessions: [] })
  await picker.get('[data-backend="all"]').trigger('click')
  await env.reply(Methods.SessionsList, { sessions: [sum('/old', { name: 'Old row', source: 'all' })] })
  expect(picker.text()).toContain('Old row')
  const { connection } = await import('@/stores/connection')
  connection.generation++
  await nextTick()
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ projectCwd: '/p', limit: 20, indexed: true })
  await env.reply(Methods.SessionsList, { discovery: [{ instance: 'current' }, { instance: 'other' }], sessions: [] })
  expect(picker.find('[data-backend="all"]').exists()).toBe(false)
  await picker.get('[data-backend="current"]').trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: '', limit: 20, indexed: true, source: 'current' })
  await env.reply(Methods.SessionsList, { sessions: [] })
  expect(picker.text()).not.toContain('Old row')
  picker.unmount()
})

it('clears the confirmed archive snapshot across pages, not just matches, and refreshes once', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([], { })
  const { ui, closeLayer } = await import('@/stores/ui')
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  const skeleton = '[data-testid="resume-skeleton"]'
  expect(picker.find(skeleton).exists()).toBe(true)
  await env.reply(Methods.SessionsList, { sessions: [sum('/active', { logicalId: 'active' })] })
  expect(picker.find('[data-testid="resume-clear"]').exists()).toBe(false)
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  const clear = picker.get('[data-testid="resume-clear"]')
  const filter = picker.get('[data-testid="resume-filter"]')
  const scope = { cwd: '', limit: 20, indexed: true, hidden: true }
  const search = { ...scope, query: 'Alpha' }
  const first = sum('/a', { logicalId: 'A', name: 'Alpha' })
  const second = sum('', { logicalId: 'B', name: 'Beta', cwd: '/other', deleteAll: 'members' })
  const unsupported = sum('', { logicalId: 'C', name: 'Gamma' })
  await env.reply(Methods.SessionsList, { sessions: [first], next: 'page2' })
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  expect(picker.find(skeleton).exists()).toBe(false)
  await picker.get('[role="listbox"]').trigger('scroll')
  expect(clear.attributes('disabled')).toBeDefined()
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: '', limit: 20, indexed: true, hidden: true, cursor: 'page2' })
  await env.reply(Methods.SessionsList, { sessions: [first, second, unsupported] })
  expect(picker.find(skeleton).exists()).toBe(false)
  expect(picker.findAll('[role="option"]')).toHaveLength(3)
  await filter.setValue('Alpha')
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual(search)
  await env.reply(Methods.SessionsList, { sessions: [first] })
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  async function prepareClear() {
    await clear.trigger('click')
    expect(env.pending(Methods.SessionsList)?.params).toEqual(scope)
    await env.reply(Methods.SessionsList, { total: 3, sessions: [first], next: 'all2' })
    expect(ui.layers).toHaveLength(0)
    expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, cursor: 'all2' })
    await env.reply(Methods.SessionsList, { total: 3, sessions: [second, unsupported] })
  }
  await prepareClear()
  expect(ui.layers[0].props.message).toMatch(/3 archived sessions across all projects.*outside the current search.*native histories and all spawned subthreads.*Unsupported sessions are skipped.*cannot be undone/)
  closeLayer() // Cancel
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()

  await prepareClear()
  const confirm = ui.layers[0].props.run as () => Promise<void>
  const added = sum('/added', { logicalId: 'new', name: 'Alpha added' })
  env.daemonStore.daemon.historyVersion++
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual(search)
  await env.reply(Methods.SessionsList, { sessions: [first, added] })
  const listCount = () => env.sock().methods().filter(m => m === Methods.SessionsList).length
  const beforeClear = listCount()
  expect(beforeClear).toBe(9)
  closeLayer()
  const done = confirm()
  await nextTick()
  expect(clear.attributes('disabled')).toBeDefined()
  expect(env.pending(Methods.SessionsDelete)?.params).toEqual({ archivedId: 'A' })
  env.daemonStore.daemon.historyVersion++
  await env.reply(Methods.SessionsDelete, {})
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  const req = env.pending(Methods.SessionsDelete)!
  expect(req.params).toEqual({ archivedId: 'B', deleteAll: 'members' })
  env.sock().push({ id: req.id, error: { code: 'unavailable', reason: 'delete_changed', message: 'restored elsewhere' } })
  await done
  await nextTick()
  expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(2)
  expect(listCount()).toBe(beforeClear + 1)
  expect(env.pending(Methods.SessionsList)?.params).toEqual(search)
  await env.reply(Methods.SessionsList, { sessions: [] })
  expect((filter.element as HTMLInputElement).value).toBe('Alpha')
  expect(picker.findAll('[role="option"]')).toHaveLength(0)
  expect(ui.layers).toHaveLength(0)
  expect(ui.toasts.at(-1)?.text).toMatch(/1 of 3.*1 skipped \(unsupported\).*1 refused.*restored or changed/)
  picker.unmount()
})

it('reports all refused archive deletions without exposing native errors or identifiers', async () => {
  const env = await boot([], { })
  const { clearArchive } = await import('./actions')
  const { connection } = await import('@/stores/connection')
  const { ui } = await import('@/stores/ui')
  const { language } = await import('@/lib/i18n')
  language.value = 'zh'
  const targets = Array.from({ length: 34 }, (_, i) => ({ archived: true, logicalId: `private-${i}`, file: '/private/file', title: 'private' }))
  const done = clearArchive(targets, connection.generation)
  for (const target of targets) {
    const req = env.sock().request(Methods.SessionsDelete)!
    expect(req.params).toEqual({ archivedId: target.logicalId })
    env.sock().push({ id: req.id, error: { code: 'unavailable', reason: 'unverified_identity', message: 'private /private/file' } })
    await flush()
  }
  await done
  const summary = ui.toasts.at(-1)!
  expect(summary.level).toBe('warning')
  expect(summary.text).toMatch(/共 34 个归档会话，已确认删除 0 个.*被拒绝 34 个.*无法核验会话身份/)
  expect(summary.text).not.toMatch(/private|未尝试|跳过|结果未知|部分删除/)
})

it.each([
  ['bad_request', '', /1 refused; 1 not attempted.*daemon may not support safe clearing/],
  ['unknown', '', /1 outcome unknown; 1 not attempted.*No definitive reply.*Check native history/],
  ['unavailable', 'delete_unknown', /1 outcome unknown; 1 not attempted.*Check native history before retrying.*may need to restart mogud after active tasks finish/],
])('distinguishes a partial deletion from a stop on %s/%s, without retrying', async (code, reason, summary) => {
  const env = await boot([], { })
  const { clearArchive } = await import('./actions')
  const { connection } = await import('@/stores/connection')
  const { ui } = await import('@/stores/ui')
  const targets = ['A', 'B', 'C'].map(logicalId => ({ archived: true, logicalId, file: '', title: '', deleteAll: 'members' }))
  const done = clearArchive(targets, connection.generation)
  const socket = env.sock()
  socket.push({ id: socket.request(Methods.SessionsDelete)!.id, error: { code: 'unavailable', reason: 'delete_partial', message: 'private' } })
  await flush()
  socket.push({ id: socket.request(Methods.SessionsDelete)!.id, error: { code, reason, message: 'private' } })
  await done
  expect(socket.sent.filter(f => f.method === Methods.SessionsDelete).map(f => f.params)).toEqual([
    { archivedId: 'A', deleteAll: 'members' }, { archivedId: 'B', deleteAll: 'members' },
  ])
  const text = ui.toasts.at(-1)?.text
  expect(text).toMatch(/0 of 3.*1 partially deleted/)
  expect(text).toMatch(summary)
  expect(text).not.toContain('private')
})

it('stops clearing archives on a connection generation change', async () => {
  const env = await boot([], { })
  const { connection } = await import('@/stores/connection')
  const { ui, closeLayer } = await import('@/stores/ui')
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  await env.reply(Methods.SessionsList, { sessions: [] })
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  await env.reply(Methods.SessionsList, { sessions: [
    sum('', { logicalId: 'A', nativeDelete: true }),
    sum('/b', { logicalId: 'B' }),
  ] })
  await picker.get('[data-testid="resume-clear"]').trigger('click')
  const confirm = ui.layers[0].props.run as () => Promise<void>
  closeLayer()
  const done = confirm()
  expect(env.pending(Methods.SessionsDelete)?.params).toEqual({ archivedId: 'A' })
  connection.generation++
  await env.reply(Methods.SessionsDelete, {})
  await done
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  picker.unmount()
})

it('restores only the targeted archived result without opening it or leaving search', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([], { })
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' }, attachTo: document.body })
  await env.reply(Methods.SessionsList, { sessions: [] })
  const input = picker.get('[data-testid="resume-filter"]')
  await input.setValue('Test')
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  const first = sum('/p/a', { logicalId: 'A', name: 'Test one' })
  await env.reply(Methods.SessionsList, { sessions: [first, sum('', { logicalId: 'B', name: 'Test two', cwd: '/elsewhere' })] })
  const more = picker.findAll('[data-testid="resume-more"]')[1]
  await more.trigger('mousedown')
  await more.trigger('click')
  expect(env.pending(Methods.SessionsRestore)).toBeUndefined()
  const menu = [...document.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')]
  expect(menu.map(item => item.dataset.testid)).toEqual(['menu-rename', 'menu-restore', 'menu-delete'])
  expect(menu[2].disabled).toBe(true)
  menu[1].click()
  expect(env.pending(Methods.SessionsRestore)?.params).toEqual({ logicalId: 'B' })
  await env.reply(Methods.SessionsRestore, {})
  env.daemonStore.daemon.historyVersion++
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ cwd: '', hidden: true, limit: 20, indexed: true, query: 'Test' })
  await env.reply(Methods.SessionsList, { sessions: [first] })
  expect((input.element as HTMLInputElement).value).toBe('Test')
  expect(picker.findAll('[role="option"]')).toHaveLength(1)
  expect(picker.emitted('close')).toBeUndefined()
  expect(env.pending(Methods.SessionOpen)).toBeUndefined()
  picker.unmount()
})

it.each(['logical_session_required', 'hide_only', 'delete_referenced', 'delete_unknown'])('never re-archives an archived row on delete refusal: %s', async reason => {
  const env = await boot([], { })
  const { ui, closeLayer } = await import('@/stores/ui')
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  await env.reply(Methods.SessionsList, { sessions: [] })
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  const pi = reason === 'logical_session_required'
  const logicalId = 'archived'
  await env.reply(Methods.SessionsList, { sessions: [
    sum(pi ? '/file' : '', { logicalId, name: 'Test', deleteAll: pi ? undefined : 'members' }),
  ] })
  await picker.get('[data-testid="resume-more"]').trigger('click')
  document.querySelector<HTMLButtonElement>('[data-testid="menu-delete"]')!.click()
  const dialog = ui.layers[0].props
  expect(dialog.confirm).toBe(pi ? 'Delete' : 'Delete all')
  closeLayer()
  const done = (dialog.run as () => Promise<void>)()
  await nextTick()
  expect(picker.find('[data-testid="resume-more"]').exists()).toBe(false)
  const req = env.pending(Methods.SessionsDelete)!
  expect(req.params).toEqual(pi ? { archivedId: logicalId } : { archivedId: logicalId, deleteAll: 'members' })
  env.sock().push({ id: req.id, error: { code: 'unavailable', reason, message: 'refused' } })
  await done
  await nextTick()
  expect(picker.find('[data-testid="resume-more"]').exists()).toBe(true)
  expect(ui.layers).toHaveLength(0)
  expect(ui.toasts.at(-1)?.text).toContain(reason === 'delete_unknown' ? 'writes to this session remain blocked' : 'still archived')
  expect(env.sock().methods()).not.toContain(Methods.SessionsHide)
  expect(env.sock().methods()).not.toContain(Methods.SessionsRestore)
  picker.unmount()
})

it('keeps the logical draft through archive and restore; permanent deletion clears it', async () => {
  const env = await boot([], {})
  const { askDelete, deleteSession } = await import('./actions')
  const { ui, closeLayer } = await import('@/stores/ui')
  const { installComposerState, updateImages, attachmentsOf } = await import('@/features/composer/state')
  installComposerState()
  const logicalId = 'logical-A'
  const target = {logicalId, cwd:'/p', file:'', title:'A'}
  const tab = env.sessions.openSession(target)!
  tab.draft = 'unsent edit'
  const images = [{id:'img',name:'sample',size:3,mimeType:'image/png',data:'AAAA'}]
  updateImages(tab, images)
  askDelete(target)
  const confirm = ui.layers[0].props.run as () => Promise<void>
  closeLayer()
  const hiding = confirm()
  await env.reply(Methods.SessionsHide, {})
  await hiding
  expect(env.sessions.getTab(tab.id)).toBeUndefined()

  const picker = mount((await import('./ResumeDialog.vue')).default, { props:{cwd:'/p'} })
  await env.reply(Methods.SessionsList, {sessions:[]})
  expect(picker.find('[role="option"]').exists()).toBe(false)
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toMatchObject({hidden:true})
  await env.reply(Methods.SessionsList, {sessions:[sum('', {logicalId, name:'A'})]})
  await picker.get('[role="option"]').trigger('mousedown')
  expect(env.pending(Methods.SessionsRestore)?.params).toEqual({logicalId})
  await env.reply(Methods.SessionsRestore, {})
  const reopened = env.sessions.activeTab.value!
  expect(reopened.logicalId).toBe(logicalId)
  expect(reopened.draft).toBe('unsent edit')
  expect(attachmentsOf(reopened.id)).toEqual(images)
  picker.unmount()

  env.sessions.closeSession(reopened.id)
  const deleting = deleteSession({...target, nativeDelete:true})
  await env.reply(Methods.SessionsDelete, {})
  await deleting
  const fresh = env.sessions.openSession(target)!
  await nextTick()
  expect(fresh.draft).toBe('')
  expect(attachmentsOf(fresh.id)).toEqual([])
})

it.each([
  ['en', false], ['zh', false], ['en', true], ['zh', true],
] as const)('confirms direct subagent histories independently of worktree removal (%s, incomplete: %s)', async (locale, incomplete) => {
  const env = await boot([], {})
  const { language } = await import('@/lib/i18n')
  language.value = locale
  const { deleteSession } = await import('./actions')
  const { ui, closeLayer } = await import('@/stores/ui')
  const parent = locale === 'en' ? '/tree' : undefined
  const target = { logicalId: 'a', file: '/parent', title: 'Parent', archived: false, worktree: parent }
  const address = parent ? { logicalId: 'a', removeWorktree: parent } : { file: '/parent' }

  const latest = () => env.sock().sent.filter(f => f.method === Methods.SessionsDelete).at(-1)!
  async function prompt() {
    const pending = deleteSession(target, undefined, parent)
    const req = latest()
    expect(req.params).toEqual(address)
    env.sock().push({ id: req.id, error: {
      code: 'conflict', reason: 'confirm_subagents', message: 'confirm',
      deleteSubagents: 'group', subagentCount: 3, subagentWorktreeCount: incomplete ? 2 : undefined,
    } })
    await pending
    const dialog = ui.layers[0]
    closeLayer()
    return dialog
  }

  const first = await prompt()
  const view = mount(first.component, { props: first.props, attachTo: document.body })
  expect(document.activeElement).toBe(view.get('[data-testid="confirm-cancel"]').element)
  const boxes = view.findAll<HTMLInputElement>('input[type="checkbox"]')
  expect(boxes.map(box => box.element.checked)).toEqual(parent ? [true, true] : [true])
  expect(boxes[0].element.labels?.[0].textContent).toContain(parent ? 'Delete all subagents (3)' : '删除所有子会话（3）')
  expect(view.text()).toMatch(locale === 'en'
    ? /Parent.*Delete all subagents \(3\).*direct subagents.*history.*archived.*native subthreads/i
    : /Parent.*删除所有子会话（3）.*直属子会话.*历史.*已归档.*原生子线程/s)
  expect(view.find('[role="alert"]').exists()).toBe(!!parent || incomplete)
  const childWarning = parent
    ? /2 subagent worktrees.*uncommitted changes and untracked files.*permanently lost.*Git branches.*kept/i
    : /2 个子会话工作树.*未提交的修改和未跟踪文件.*永久丢失.*Git 分支保留/
  if (incomplete) expect(view.get('[role="alert"]').text()).toMatch(childWarning)
  await boxes[0].setValue(false)
  expect(view.text()).not.toMatch(/2 subagent worktrees|2 个子会话工作树/i)
  expect(view.text()).toContain(parent ? 'Subagents will be kept' : '保留子会话')
  if (parent) {
    expect(view.get('[role="alert"]').text()).toMatch(/uncommitted changes and untracked files.*permanently lost.*Git branches.*kept/)
    await boxes[1].setValue(false)
  }
  expect(view.find('[role="alert"]').exists()).toBe(false)
  if (parent) await view.get('[data-testid="confirm-cancel"]').trigger('click')
  else window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
  expect(view.emitted('close')).toHaveLength(1)
  view.unmount()
  expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(1)

  const dialog = await prompt()
  const retryView = mount(dialog.component, { props: dialog.props })
  await retryView.get('[data-testid="confirm-yes"]').trigger('click')
  retryView.unmount()
  const retry = latest()
  expect(retry.params).toEqual({ ...address, deleteSubagents: 'group' })
  env.sock().push({ id: retry.id, result: { worktreeRemoved: false, subagentWorktreesIncomplete: incomplete } })
  await flush()
  const warnings = ui.toasts.filter(t => t.level === 'warning').map(t => t.text).join(' ')
  if (incomplete) {
    expect(warnings).toContain(parent ? 'not all subagent worktrees were removed' : '子会话工作树未全部删除')
    expect(ui.toasts.some(t => t.level === 'success')).toBe(false)
  } else if (!parent) expect(warnings).toBe('')
  if (parent) expect(warnings).toContain('Session deleted, worktree not removed')
})

it('rejects a different parent path and ignores a second confirmation after reconnect', async () => {
  const env = await boot([], {})
  const { deleteSession, deletionPending } = await import('./actions')
  const { ui, closeLayer } = await import('@/stores/ui')
  const { connection } = await import('@/stores/connection')
  const target = { logicalId: 'a', file: '/parent', title: 'Parent', worktree: '/original' }
  await deleteSession(target, undefined, '/other')
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  const pending = deleteSession(target)
  expect(deletionPending(target)).toBe(true)
  await deleteSession(target)
  env.sock().push({ id: env.pending(Methods.SessionsDelete)!.id, error: {
    code: 'conflict', reason: 'confirm_subagents', message: 'confirm', deleteSubagents: 'group', subagentCount: 1,
  } })
  await pending
  expect(deletionPending(target)).toBe(false)
  const dialog = ui.layers[0]
  closeLayer()
  const view = mount(dialog.component, { props: dialog.props })
  connection.generation++
  await view.get('[data-testid="confirm-yes"]').trigger('click')
  view.unmount()
  expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(1)
})

it.each([false, true])('keeps subagents and changes only parent worktree consent (initial: %s)', async initial => {
  const env = await boot([], {})
  const { deleteSession } = await import('./actions')
  const { ui, closeLayer } = await import('@/stores/ui')
  const target = { logicalId: 'a', file: '/parent', title: 'Parent', worktree: '/original' }
  const pending = deleteSession(target, undefined, initial ? target.worktree : undefined)
  const req = env.pending(Methods.SessionsDelete)!
  const address = initial ? { logicalId: 'a' } : { file: '/parent' }
  expect(req.params).toEqual(initial ? { ...address, removeWorktree: '/original' } : address)
  target.worktree = '/changed'
  env.sock().push({ id: req.id, error: {
    code: 'conflict', reason: 'confirm_subagents', message: 'confirm',
    deleteSubagents: 'exact-token', subagentCount: 2, subagentWorktreeCount: 1,
  } })
  await pending
  const dialog = ui.layers[0]
  closeLayer()
  const view = mount(dialog.component, { props: dialog.props, attachTo: document.body })
  expect(document.activeElement).toBe(view.get('[data-testid="confirm-cancel"]').element)
  expect(view.text()).toContain('/original')
  const [children, parent] = view.findAll<HTMLInputElement>('input[type="checkbox"]')
  expect(parent.element.checked).toBe(initial)
  expect(parent.element.labels?.[0].textContent).toContain('Delete worktree')
  expect(view.text()).toContain('1 subagent worktree')
  await children.setValue(false)
  expect(view.text()).not.toContain('1 subagent worktree')
  await parent.setValue(!initial)
  expect(view.find('[role="alert"]').exists()).toBe(!initial)
  expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(1)
  await view.get('[data-testid="confirm-yes"]').trigger('click')
  view.unmount()
  const retry = env.sock().sent.filter(f => f.method === Methods.SessionsDelete)[1]
  expect(retry.params).toEqual({
    ...address, keepSubagents: 'exact-token', ...(initial ? {} : { removeWorktree: '/original' }),
  })
  env.sock().push({ id: retry.id, error: {
    code: 'conflict', reason: 'confirm_subagents', message: 'changed', deleteSubagents: 'new', subagentCount: 3,
  } })
  await flush()
  expect(ui.layers).toHaveLength(0)
  expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(2)
})

it('only includes delegated sessions after confirmation and preserves the exact archive request', async () => {
  const env = await boot([], {})
  const { deleteSession } = await import('./actions')
  const { ui, closeLayer } = await import('@/stores/ui')
  const target = { logicalId: 'a', file: '', title: 'Parent', archived: true, deleteAll: 'threads', worktree: '/tree' }
  const pending = deleteSession(target, undefined, '/tree')
  const req = env.pending(Methods.SessionsDelete)!
  const address = { archivedId: 'a', deleteAll: 'threads', removeWorktree: '/tree' }
  expect(req.params).toEqual(address)
  env.sock().push({ id: req.id, error: {
    code: 'conflict', reason: 'confirm_subagents', message: 'confirm', deleteSubagents: 'group', subagentCount: 2,
  } })
  await pending
  expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(1)
  const dialog = ui.layers[0]
  closeLayer()
  const view = mount(dialog.component, { props: dialog.props })
  expect(view.text()).toMatch(/Parent.*Delete all subagents \(2\).*archived.*subthreads/)
  const [children, parent] = view.findAll<HTMLInputElement>('input[type="checkbox"]')
  expect(children.element.checked).toBe(true)
  expect(parent.element.checked).toBe(true)
  await parent.setValue(false)
  expect(view.find('[role="alert"]').exists()).toBe(false)
  await view.get('[data-testid="confirm-yes"]').trigger('click')
  view.unmount()
  const retry = env.sock().sent.filter(f => f.method === Methods.SessionsDelete)[1]
  expect(retry.params).toEqual({ archivedId: 'a', deleteAll: 'threads', deleteSubagents: 'group' })
  env.sock().push({ id: retry.id, error: { code: 'conflict', reason: 'subagents_changed', message: 'changed' } })
  await flush()
  expect(ui.layers).toHaveLength(0)
  expect(ui.toasts.at(-1)?.text).toContain('Review')
  expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(2)
})

it.each(['', '/p/file'])('busy deletion never offers a retry or stops the session (%s)', async file => {
  const env = await boot([], {})
  const { deleteSession } = await import('./actions')
  const { ui } = await import('@/stores/ui')
  const target = { logicalId: 'logical-A', file, nativeDelete: true, title: 'A' }
  const deleting = deleteSession(target)
  const req = env.pending(Methods.SessionsDelete)!
  expect(req.params).toEqual(file ? { file } : { logicalId: target.logicalId })
  env.sock().push({ id: req.id, error: { code: 'busy', message: 'writer busy' } })
  await deleting
  expect(ui.layers).toHaveLength(0)
  expect(ui.toasts.at(-1)?.text).toMatch(/writer busy.*stop it separately.*retry deletion/)
  expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(1)
  expect(env.sock().methods()).not.toContain(Methods.SessionClose)
})

it('reports hide_only in the current language without hiding or closing the tab', async () => {
  const env = await boot([], { })
  const { deleteSession } = await import('./actions')
  const { ui } = await import('@/stores/ui')
  const { language } = await import('@/lib/i18n')
  language.value = 'zh'
  const target = { logicalId: 'logical-A', file: '', nativeDelete: true, title: 'A' }
  const tab = env.sessions.openSession(target)!
  const done = deleteSession(target)
  env.sock().push({ id: env.pending(Methods.SessionsDelete)!.id, error: { code: 'unavailable', reason: 'hide_only', message: 'refused' } })
  await done
  expect(ui.toasts.at(-1)?.text).toBe('该会话只能归档。')
  expect(env.sessions.getTab(tab.id)).toBeDefined()
  expect(env.sock().methods()).not.toContain(Methods.SessionsHide)
})


it('cancels a pending historyVersion refresh timer when switching resume scope and retries archiveSnapshot once on list_changed', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const env = await boot([], {})
  const { ui, closeLayer } = await import('@/stores/ui')
  const picker = mount((await import('./ResumeDialog.vue')).default, { props: { cwd: '/p' } })
  await env.reply(Methods.SessionsList, { sessions: [sum('/a', { logicalId: 'a' })] })
  // Bump historyVersion on the previous scope (arming the 150ms debounce timer),
  // then switch directly to Archived before the timer fires.
  env.daemonStore.daemon.historyVersion++
  await picker.get('[data-testid="resume-archived"]').trigger('click')
  const scope = { cwd: '', limit: 20, indexed: true, hidden: true }
  const first = sum('/a', { logicalId: 'A', name: 'Alpha' })
  const second = sum('/b', { logicalId: 'B', name: 'Beta' })
  expect(env.pending(Methods.SessionsList)?.params).toEqual(scope)
  await env.reply(Methods.SessionsList, { total: 2, sessions: [first], next: 'p2' })

  // Advancing past 150ms must NOT fire a stale refresh from before the scope switch.
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)).toBeUndefined()

  // Clicking Clear fetches archiveSnapshot; if page 2 fails with list_changed, it restarts cleanly once.
  const clear = picker.get('[data-testid="resume-clear"]')
  expect(clear.attributes('disabled')).toBeUndefined()
  await clear.trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual(scope)
  await env.reply(Methods.SessionsList, { total: 2, sessions: [first], next: 'stale-cursor' })
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, cursor: 'stale-cursor' })
  await env.fail(Methods.SessionsList, 'conflict', 'list_changed', 'snapshot rotated')
  // Retried from page 1 cleanly.
  expect(env.pending(Methods.SessionsList)?.params).toEqual(scope)
  await env.reply(Methods.SessionsList, { total: 2, sessions: [first], next: 'fresh-cursor' })
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, cursor: 'fresh-cursor' })
  await env.reply(Methods.SessionsList, { total: 2, sessions: [second] })
  expect(ui.layers).toHaveLength(1)
  expect(ui.layers[0].props.message).toMatch(/2 archived sessions/)
  closeLayer()
  picker.unmount()
})
