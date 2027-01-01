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

it('opens a retained child returned by the daemon after permanent parent deletion', async () => {
  const { picker, ...env } = await bootResume()
  await env.reply(Methods.SessionsList, { sessions: [
    sum('/orphan', { logicalId: 'child', delegatedBy: 'deleted', indexName: 'Retained review', title: 'Retained review' }),
    sum('/fork', { parentLogicalId: 'child', indexName: 'Fork', title: 'Fork' }),
  ] })
  const rows = picker.findAll('[role="option"]')
  expect(rows).toHaveLength(2)
  expect(rows[0].text()).toContain('Retained review')
  expect(rows[1].text()).toContain('Fork')
  expect(picker.text()).not.toMatch(/[├└]─|↳/)
  await rows[0].trigger('mousedown')
  expect(env.pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'child' })
  expect(env.sock().methods()).not.toContain(Methods.SessionsRestore)
  picker.unmount()
})

it('shows the linked checkout in current project history and opens by identity', async () => {
  const { picker, ...env } = await bootResume()
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ projectCwd: '/p', indexed: true, limit: 20 })
  await env.reply(Methods.SessionsList, { sessions: [
    sum('/a', { logicalId: 'linked', cwd: '/tree', projectCwd: '/p', indexName: 'Topic', title: 'Topic' }),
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
  env.sock().reply(env.sock().sent.at(-1)!.id!, { total: 1, sessions: [sum('/other', { logicalId: 'needle', source: 'pi', indexName: 'A result', title: 'A result' })] })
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
  const a = sum('', { logicalId: 'a', indexName: 'First', title: 'First' })
  const b = sum('', { logicalId: 'b' })
  await env.reply(Methods.SessionsList, { total: 4, next: 'two', titlesPending: true, sessions: [a, b] })
  expect(picker.find('[data-testid="resume-skeleton"]').exists()).toBe(true)
  expect(picker.findAll('[role="option"]')).toHaveLength(0)
  await change()
  const head = { total: 4, next: 'two', sessions: [a, { ...b, title: 'Second', firstMessage: 'Second' }] }
  await env.reply(Methods.SessionsList, head)
  const input = picker.get('[data-testid="resume-filter"]')
  await input.trigger('keydown', { key: 'ArrowDown' })
  expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ cursor: 'two' })
  const tail = { total: 4, sessions: [sum('', { logicalId: 'c', indexName: 'Third', title: 'Third' }), sum('', { logicalId: 'd' })] }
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
    logicalId: 's' + i, indexName: 'Session ' + i, title: 'Session ' + i, parentLogicalId: i === 0 ? 'parent' : undefined,
  }))
  await env.reply(Methods.SessionsList, { total: 21, sessions, next: 'page2' })
  for (let i = 0; i < 17; i++) await input.trigger('keydown', { key: 'ArrowDown' })
  const selected = () => picker.get('[aria-selected="true"]').text()
  expect(selected()).toContain('Session 17')
  expect(env.pending(Methods.SessionsList)?.params).toMatchObject({ cursor: 'page2' })
  await env.reply(Methods.SessionsList, { total: 21, sessions: [sum('', { logicalId: 'parent', indexName: 'Parent', title: 'Parent' })] })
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
    sum('', { logicalId: 'wanted', cwd: '/other', indexName: 'Find this', title: 'Find this' }),
  ] })
  for (const req of requests.slice(0, 2)) env.sock().reply(req.id!, { sessions: [
    sum('', { logicalId: 'unrelated', indexName: 'Find stale', title: 'Find stale' }),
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
  await env.reply(Methods.SessionsList, { sessions: [sum('/archive', { indexName: 'Find deleted', title: 'Find deleted', source: 'archived' })] })
  await input.trigger('keydown', { key: 'Tab' })
  expect(backends()[0].attributes('aria-pressed')).toBe('true')
  expect(picker.find('[data-testid="resume-clear"]').exists()).toBe(false)
  const scope = { cwd: '', limit: 20, indexed: true, query: 'find' }
  const pi = sum('/pi', { logicalId: 'one', source: 'pi', indexName: 'Find Pi', title: 'Find Pi' })
  const pi2 = sum('/pi2', { logicalId: 'two', cwd: '/r', source: 'pi', indexName: 'Find Pi 2', title: 'Find Pi 2' })
  const cross = sum('/elsewhere', { logicalId: 'three', cwd: '/q', source: 'archived', indexName: 'Find cross-project', title: 'Find cross-project' })
  const prefix = sum('/prefix', { logicalId: 'four', source: 'pi-secondary', indexName: 'Find prefix', title: 'Find prefix' })
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, source: 'archived' })
  await env.reply(Methods.SessionsList, { next: 'more', sessions: [cross] })
  await picker.get('[role="listbox"]').trigger('scroll')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...scope, source: 'archived', cursor: 'more' })
  // Each source has its own chain. A late page cannot replace the new results.
  await input.trigger('keydown', { key: 'Tab' })
  await env.reply(Methods.SessionsList, { sessions: [sum('/stale', { source: 'archived', indexName: 'Find stale', title: 'Find stale' })] })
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
  await env.reply(Methods.SessionsList, { sessions: [sum('/updated', { indexName: 'Find updated', title: 'Find updated', source: 'pi' })] })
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
  await env.reply(Methods.SessionsList, { sessions: [sum('/old', { indexName: 'Old row', title: 'Old row', source: 'all' })] })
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
  const first = sum('/a', { logicalId: 'A', indexName: 'Alpha', title: 'Alpha' })
  const second = sum('', { logicalId: 'B', indexName: 'Beta', title: 'Beta', cwd: '/other', deleteAll: 'members' })
  const unsupported = sum('', { logicalId: 'C', indexName: 'Gamma', title: 'Gamma' })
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
  const added = sum('/added', { logicalId: 'new', indexName: 'Alpha added', title: 'Alpha added' })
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
  const first = sum('/p/a', { logicalId: 'A', indexName: 'Test one', title: 'Test one' })
  await env.reply(Methods.SessionsList, { sessions: [first, sum('', { logicalId: 'B', indexName: 'Test two', title: 'Test two', cwd: '/elsewhere' })] })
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
    sum(pi ? '/file' : '', { logicalId, indexName: 'Test', title: 'Test', deleteAll: pi ? undefined : 'members' }),
  ] })
  await picker.get('[data-testid="resume-more"]').trigger('click')
  document.querySelector<HTMLButtonElement>('[data-testid="menu-delete"]')!.click()
  expect(env.pending(Methods.SessionsDeletePreview)?.params).toEqual(pi ? { archivedId: logicalId } : { archivedId: logicalId, deleteAll: 'members' })
  await env.reply(Methods.SessionsDeletePreview, {})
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
  await env.reply(Methods.SessionsList, {sessions:[sum('', {logicalId, indexName:'A', title:'A'})]})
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
  const { askDelete } = await import('./actions')
  const { ui, closeLayer } = await import('@/stores/ui')
  const worktree = locale === 'en' ? '/tree' : undefined
  const target = { logicalId: 'a', file: '/parent', title: 'Parent', worktree }
  const address = worktree ? { logicalId: 'a' } : { file: '/parent' }
  const parent = env.sessions.openSession(target)!
  const child = env.sessions.openSession({ logicalId: 'child', delegatedBy: 'a' })!
  const fork = env.sessions.openSession({ logicalId: 'fork' })!
  const other = env.sessions.openSession({ logicalId: 'other', delegatedBy: 'fork' })!

  async function prompt() {
    askDelete(target)
    expect(env.pending(Methods.SessionsDeletePreview)?.params).toEqual(address)
    await env.reply(Methods.SessionsDeletePreview, {
      deleteSubagents: 'group', subagentCount: 3, subagentWorktreeCount: incomplete ? 2 : undefined,
    })
    const dialog = ui.layers[0]
    closeLayer()
    return mount(dialog.component, { props: dialog.props, attachTo: document.body })
  }

  const view = await prompt()
  expect(document.activeElement).toBe(view.get('[data-testid="confirm-cancel"]').element)
  const boxes = view.findAll<HTMLInputElement>('input[type="checkbox"]')
  expect(boxes.map(box => box.element.checked)).toEqual(worktree ? [false] : [])
  expect(view.text()).toMatch(worktree
    ? /Parent.*history of 3 direct subagents.*archived.*native subthreads/i
    : /Parent.*3 个直属子会话.*历史.*已归档.*原生子线程/s)
  expect(view.find('[role="alert"]').exists()).toBe(incomplete)
  if (incomplete) expect(view.get('[role="alert"]').text()).toMatch(worktree
    ? /2 exclusive subagent worktrees.*uncommitted changes and untracked files.*permanently lost.*Git branches.*kept/i
    : /2 个子会话独占工作树.*未提交的修改和未跟踪文件.*永久丢失.*Git 分支保留/)
  if (worktree) {
    await boxes[0].setValue(true)
    expect(view.get('[role="alert"]').text()).toMatch(/session worktree.*uncommitted changes and untracked files.*permanently lost.*Git branches.*kept/i)
    await boxes[0].setValue(false)
    expect(view.find('[role="alert"]').exists()).toBe(incomplete)
    await view.get('[data-testid="confirm-cancel"]').trigger('click')
  } else window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
  expect(view.emitted('close')).toHaveLength(1)
  view.unmount()
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()

  const dialog = await prompt()
  if (worktree) await dialog.get('input[type="checkbox"]').setValue(true)
  target.worktree = '/changed'
  await dialog.get('[data-testid="confirm-yes"]').trigger('click')
  dialog.unmount()
  expect(env.pending(Methods.SessionsDelete)?.params).toEqual({ ...address, ...(worktree && { removeWorktree: worktree }), deleteSubagents: 'group' })
  expect(env.sessions.getTab(child.id)).toBeDefined()
  await env.reply(Methods.SessionsDelete, { worktreeRemoved: false, subagentWorktreesIncomplete: incomplete })
  expect(env.sessions.getTab(parent.id)).toBeUndefined()
  expect(env.sessions.getTab(child.id)).toBeUndefined()
  expect(env.sessions.getTab(fork.id)).toBeDefined()
  expect(env.sessions.getTab(other.id)).toBeDefined()
  const warnings = ui.toasts.filter(t => t.level === 'warning').map(t => t.text).join(' ')
  if (incomplete) {
    expect(warnings).toContain(worktree ? 'not all subagent worktrees were removed' : '子会话工作树未全部删除')
    expect(ui.toasts.some(t => t.level === 'success')).toBe(false)
  } else if (!worktree) expect(warnings).toBe('')
  if (worktree) expect(warnings).toContain('Session deleted, worktree not removed')
})

it('previews the exact archive selector and confirms a cascade once, without a child checkbox', async () => {
  const env = await boot()
  const { askDelete } = await import('./actions')
  const { ui, closeLayer } = await import('@/stores/ui')
  const address = { archivedId: 'parent', deleteAll: 'threads' }
  askDelete({ logicalId: 'parent', file: '', title: 'Parent', archived: true, deleteAll: 'threads' })
  expect(env.pending(Methods.SessionsDeletePreview)?.params).toEqual(address)
  expect(ui.layers).toHaveLength(0)
  await env.reply(Methods.SessionsDeletePreview, { deleteSubagents: 'group', subagentCount: 2, subagentWorktreeCount: 1 })
  expect(ui.layers).toHaveLength(1)
  const dialog = ui.layers[0]
  closeLayer()
  const view = mount(dialog.component, { props: dialog.props })
  expect(view.text()).toMatch(/Parent.*2 direct subagents.*archived.*1 exclusive subagent worktree.*uncommitted.*untracked/is)
  expect(view.find('input[type="checkbox"]').exists()).toBe(false)
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  await view.get('[data-testid="confirm-yes"]').trigger('click')
  view.unmount()
  expect(env.pending(Methods.SessionsDelete)?.params).toEqual({ ...address, deleteSubagents: 'group' })
  await env.fail(Methods.SessionsDelete, 'conflict', 'subagents_changed')
  expect(ui.layers).toHaveLength(0)
  expect(ui.toasts.at(-1)?.text).toContain('Review')
  expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(1)
})

it('rejects a stale preview and never resubmits when an empty preview gains a child', async () => {
  const env = await boot()
  const { askDelete, deleteSession, deletionPending } = await import('./actions')
  const { ui, closeLayer } = await import('@/stores/ui')
  const { connection } = await import('@/stores/connection')
  const target = { logicalId: 'a', file: '/parent', title: 'Parent' }
  await deleteSession(target, undefined, '/other')
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
  askDelete(target)
  connection.generation++
  await env.reply(Methods.SessionsDeletePreview, { deleteSubagents: 'old', subagentCount: 1 })
  expect(ui.layers).toHaveLength(0)
  askDelete(target)
  await env.reply(Methods.SessionsDeletePreview, {})
  const run = ui.layers[0].props.run as () => Promise<void>
  closeLayer()
  const pending = run()
  expect(deletionPending(target)).toBe(true)
  await run()
  expect(env.pending(Methods.SessionsDelete)?.params).toEqual({ file: '/parent' })
  await env.fail(Methods.SessionsDelete, 'conflict', 'subagents_changed')
  await pending
  expect(deletionPending(target)).toBe(false)
  expect(ui.layers).toHaveLength(0)
  expect(ui.toasts.at(-1)?.text).toContain('Review')
  expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(1)
})

it('explains a native deletion refusal without retrying or showing the daemon message', async () => {
  const env = await boot()
  const { deleteSession } = await import('./actions')
  const { ui } = await import('@/stores/ui')
  const pending = deleteSession({ logicalId: 'a', file: '/history', title: 'A' })
  await env.fail(Methods.SessionsDelete, 'unavailable', 'native_mutation_unavailable', 'private path')
  await pending
  expect(ui.toasts.at(-1)?.text).toMatch(/running tasks.*unresolved sends.*native history/)
  expect(ui.toasts.at(-1)?.text).not.toContain('private path')
  expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(1)
  expect(ui.layers).toHaveLength(0)
})

it('stops before confirmation when the preview fails or lacks the cascade credential', async () => {
  const env = await boot()
  const { askDelete } = await import('./actions')
  const { ui } = await import('@/stores/ui')
  const target = { logicalId: 'parent', title: 'Parent', file: '/history' }
  askDelete(target)
  await env.fail(Methods.SessionsDeletePreview, 'unavailable', 'delete_changed')
  expect(ui.layers).toHaveLength(0)
  askDelete(target)
  await env.reply(Methods.SessionsDeletePreview, { subagentCount: 1 })
  expect(ui.layers).toHaveLength(0)
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
})

it('never cascades a clear-archive request or automatically confirms changed groups', async () => {
  const env = await boot()
  const { clearArchive } = await import('./actions')
  const { ui } = await import('@/stores/ui')
  const pending = clearArchive([{ logicalId: 'a', title: 'A', file: '/a', archived: true }], env.connection.connection.generation)
  expect(env.pending(Methods.SessionsDelete)?.params).toEqual({ archivedId: 'a' })
  await env.fail(Methods.SessionsDelete, 'conflict', 'subagents_changed')
  expect(await pending).toBe(false)
  expect(ui.layers).toHaveLength(0)
  expect(ui.toasts.at(-1)?.text).toContain('individually')
  expect(env.sock().methods().filter(m => m === Methods.SessionsDelete)).toHaveLength(1)
  expect(env.pending(Methods.SessionsDeletePreview)).toBeUndefined()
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
  const first = sum('/a', { logicalId: 'A', indexName: 'Alpha', title: 'Alpha' })
  const second = sum('/b', { logicalId: 'B', indexName: 'Beta', title: 'Beta' })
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
