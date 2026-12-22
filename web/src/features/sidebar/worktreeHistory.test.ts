import { afterEach, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { Events, Methods } from '@/protocol/types'
import { bootTestPage } from '../../../tests/helpers'

enableAutoUnmount(afterEach)
afterEach(() => { vi.useRealTimers() })

const project = { name: 'P', cwd: '/p' }
const plain = { cwd: '/p', indexed: true, limit: 20 }
const linked = { cwd: '/trees/linked' }
const discovery = { worktrees: [project, linked], defaultDir: '/trees' }

async function boot() {
  vi.useFakeTimers()
  const env = await bootTestPage({}, { projects: [project] })
  const { ui } = await import('@/stores/ui')
  ui.sidebarHidden = true
  mount((await import('@/shell/AppShell.vue')).default, { shallow: true })
  return env
}

it.each([false, true])('applies first-send discovery to history unless superseded (newer checkout: %s)', async newer => {
  const env = await boot()
  const { worktrees, rememberWorktree } = await import('@/stores/worktrees')
  await env.reply(Methods.WorktreesList, discovery)
  const w = mount((await import('./Sidebar.vue')).default)
  await vi.advanceTimersByTimeAsync(200)
  await env.reply(Methods.SessionsList, {
    sessions: [{ ...linked, logicalId: 'w', name: 'Removed checkout', modified: 1 }], next: 'more',
  })
  expect(w.text()).toContain('Removed checkout')
  const draft = env.sessions.newDraft('/p')
  env.sessions.setDraftWorktree(draft, linked.cwd)
  draft.draft = 'keep'
  const result = env.sessions.send(draft.id, draft.draft)
  await env.reply(Methods.ModelsPreview, { routes: [{ routeId: 'r', available: true }], defaultRoute: 'r' })
  if (newer) rememberWorktree('/p', { cwd: '/trees/new' })
  await env.reply(Methods.WorktreesList, { worktrees: [project] })
  expect(await result).toBe(false)
  expect(env.pending(Methods.SessionNew)).toBeUndefined()
  expect(draft.draft).toBe('keep')
  await vi.advanceTimersByTimeAsync(200)
  const expected = newer ? [linked.cwd, '/trees/new'] : []
  expect(worktrees.value.worktrees.map(t => t.cwd)).toEqual(['/p', ...expected])
  expect(env.pending(Methods.SessionsList)?.params).toEqual(newer ? { ...plain, additionalCwds: expected } : plain)
  await env.reply(Methods.SessionsList, { sessions: [] })
  expect(w.text()).not.toContain('Removed checkout')
})

it('discovers worktrees with the sidebar hidden and lists their history together when shown', async () => {
  const env = await boot()
  expect(env.pending(Methods.WorktreesList)?.params).toEqual({ cwd: '/p' })
  const cwd = '/trees/\x1b[31mfeature\x1b[0m\u202e'
  await env.reply(Methods.WorktreesList, { worktrees: [project, { cwd }] })
  const w = mount((await import('./Sidebar.vue')).default)
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...plain, additionalCwds: [cwd] })
  const live = { cwd, status: 'working', phase: 'live', file: '', nativeId: '', modified: 1 }
  env.sock().event(Events.SessionsLive, { sessions: [
    { ...live, session: 'a', name: 'Unpublished' },
    { ...live, session: 'b', name: 'Later page', logicalId: 'busy', availability: 'available' },
    { ...live, session: 'c', name: 'Nested', cwd: cwd + '/nested' },
    { ...live, session: 'd', name: 'Hidden', hidden: true },
  ] })
  const saved = { cwd, modified: 1, file: '', nativeId: '', name: 'Saved', logicalId: 'linked-id' }
  await env.reply(Methods.SessionsList, {
    sessions: [{ ...saved, cwd: '/p', name: 'Root', logicalId: 'project-id' }, saved], next: 'more',
  })
  const entries = w.get('[data-testid="history"]').findAll('[data-testid="session-entry"]')
  expect(entries.map(e => e.get('[data-testid$="-title"]').text())).toEqual(['Unpublished', 'Root', 'Saved', 'Later page'])
  expect(entries[1].find('[data-testid="recent-worktree"]').exists()).toBe(false)
  const tags = w.findAll('[data-testid="recent-worktree"]')
  expect(tags.map(t => [t.text(), t.attributes('title')])).toEqual(Array(3).fill(['feature', '/trees/feature']))
  await entries[2].trigger('click')
  expect(env.pending(Methods.SessionOpen)?.params).toEqual({ logicalId: 'linked-id' })
  expect(env.workspace.workspace.cwd).toBe('/p')
})

it('debounces browsing history hints without a sidebar and ignores obsolete discoveries', async () => {
  const env = await boot()
  const { worktrees } = await import('@/stores/worktrees')
  await env.reply(Methods.WorktreesList, { worktrees: [project] })
  const hint = () => env.sock().event(Events.SessionsChanged, {})
  hint()
  await vi.advanceTimersByTimeAsync(100)
  hint()
  await vi.advanceTimersByTimeAsync(100)
  expect(env.pending(Methods.WorktreesList)).toBeUndefined()
  await vi.advanceTimersByTimeAsync(100)
  expect(env.pending(Methods.WorktreesList)?.params).toEqual({ cwd: '/p' })
  hint()
  await vi.advanceTimersByTimeAsync(200)
  await env.reply(Methods.WorktreesList, { worktrees: [project, { cwd: '/stale' }] })
  expect(worktrees.value.worktrees).toEqual([project])
  await env.reply(Methods.WorktreesList, discovery)
  expect(worktrees.value).toEqual(discovery)
  await vi.advanceTimersByTimeAsync(5000)
  expect(env.pending(Methods.WorktreesList)).toBeUndefined()
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
})

it('keeps worktree cursors across metadata refreshes and discards replies for replaced paths', async () => {
  const env = await boot()
  const { refreshWorktrees } = await import('@/stores/worktrees')
  const other = { cwd: '/trees/other' }
  await env.reply(Methods.WorktreesList, { worktrees: [project, linked, other] })
  const w = mount((await import('./Sidebar.vue')).default)
  await vi.advanceTimersByTimeAsync(200)
  const params = { ...plain, additionalCwds: [linked.cwd, other.cwd] }
  expect(env.pending(Methods.SessionsList)?.params).toEqual(params)
  const row = { cwd: other.cwd, logicalId: 'a', file: '', name: 'Old', modified: 1 }
  await env.reply(Methods.SessionsList, { sessions: [row], next: 'second' })
  const refresh = refreshWorktrees()
  await env.reply(Methods.WorktreesList, { worktrees: [project, other, { ...linked, branch: 'changed' }] })
  await refresh
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  env.sock().event(Events.SessionsChanged, {})
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual(params)
  await env.reply(Methods.WorktreesList, { worktrees: [project, linked, other] })
  await env.reply(Methods.SessionsList, { sessions: [row], next: 'second' })
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  await w.get('[data-testid="recent-load-more"]').trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...params, cursor: 'second' })
  void refreshWorktrees()
  await env.reply(Methods.WorktreesList, discovery)
  await env.reply(Methods.SessionsList, { sessions: [{ ...row, logicalId: 'b' }] })
  expect(w.get('[data-testid="history"]').text()).not.toContain('Old')
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...plain, additionalCwds: [linked.cwd] })
})

it('does not block plain Recents or reattach for empty or project-only worktree results', async () => {
  const env = await boot()
  const { refreshWorktrees } = await import('@/stores/worktrees')
  mount((await import('./Sidebar.vue')).default)
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual(plain)
  await env.reply(Methods.SessionsList, { sessions: [] })
  await env.reply(Methods.WorktreesList, { worktrees: [] })
  void refreshWorktrees()
  await env.reply(Methods.WorktreesList, { worktrees: [project] })
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  expect(env.pending(Methods.WorktreesList)).toBeUndefined()
})

it('limits worktree Recents to 256 distinct sibling paths without truncating discovery', async () => {
  const env = await boot()
  const { worktrees } = await import('@/stores/worktrees')
  const siblings = Array.from({ length: 257 }, (_, i) => ({ cwd: `/trees/${1000 + i}` }))
  const result = { worktrees: [project, project, siblings[0], ...siblings] }
  await env.reply(Methods.WorktreesList, result)
  mount((await import('./Sidebar.vue')).default)
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...plain, additionalCwds: siblings.slice(0, 256).map(t => t.cwd) })
  expect(worktrees.value).toEqual(result)
})

it('scopes worktree replies to the current project and protects a newly remembered checkout', async () => {
  const env = await boot()
  const { worktrees, rememberWorktree, refreshWorktrees } = await import('@/stores/worktrees')
  const next = { name: 'Next', cwd: '/next' }
  env.workspace.selectProject(next)
  await nextTick()
  await env.reply(Methods.WorktreesList, discovery)
  rememberWorktree('/p', linked)
  expect(worktrees.value).toEqual({ worktrees: [] })
  expect(env.pending(Methods.WorktreesList)?.params).toEqual({ cwd: '/next' })
  const result = { worktrees: [next], defaultDir: '/trees' }
  await env.reply(Methods.WorktreesList, result)
  const stale = refreshWorktrees()
  rememberWorktree('/next', linked)
  rememberWorktree('/next', linked)
  const created = { ...result, worktrees: [next, linked] }
  expect(worktrees.value).toEqual(created)
  await env.reply(Methods.WorktreesList, result)
  await stale
  const failed = refreshWorktrees()
  await env.fail(Methods.WorktreesList, 'backend')
  await expect(failed).resolves.toBeUndefined()
  expect(worktrees.value).toEqual(created)
})

it('rediscovers worktrees on reconnect and shows linked activity while titles are pending', async () => {
  const env = await boot()
  const { worktrees } = await import('@/stores/worktrees')
  env.connection.connection.generation++
  await nextTick()
  await env.reply(Methods.WorktreesList, { worktrees: [project, { cwd: '/stale' }] })
  expect(worktrees.value.worktrees).toEqual([])
  await env.reply(Methods.WorktreesList, discovery)
  const w = mount((await import('./Sidebar.vue')).default)
  await vi.advanceTimersByTimeAsync(200)
  const running = { ...linked, logicalId: 'run', file: '', nativeId: '', availability: 'available', modified: 1 }
  env.sock().event(Events.SessionsLive, { sessions: [
    { ...running, session: 'a', status: 'working', phase: 'live', name: 'In progress' },
  ] })
  await env.reply(Methods.SessionsList, { titlesPending: true, sessions: [running] })
  expect(w.get('[data-testid="history-title"]').text()).toBe('In progress')
  expect(w.get('[data-testid="recent-worktree"]').text()).toBe('linked')
})

it('uses the pinned socket for worktree discovery and history, ignoring guest reconnects', async () => {
  const env = await boot()
  const { worktrees, refreshWorktrees } = await import('@/stores/worktrees')
  const { connection } = env.connection
  env.workspace.pinWorkspace(connection.url, false)
  connection.url = 'ws://guest/ws'
  await nextTick()
  await refreshWorktrees()
  await env.reply(Methods.WorktreesList, { worktrees: [project, { cwd: '/stale' }] })
  expect(worktrees.value.worktrees).toEqual([])
  const background = vi.fn().mockResolvedValueOnce(discovery).mockResolvedValue({ sessions: [] })
  env.workspace.pinned.value!.call = background
  const w = mount((await import('./Sidebar.vue')).default)
  await vi.advanceTimersByTimeAsync(200)
  connection.generation++
  await vi.advanceTimersByTimeAsync(200)
  expect(background.mock.calls).toEqual([
    [Methods.WorktreesList, { cwd: '/p' }],
    [Methods.SessionsList, { ...plain, additionalCwds: [linked.cwd] }],
  ])
  expect(env.pending(Methods.WorktreesList)).toBeUndefined()
  expect(env.pending(Methods.SessionsList)).toBeUndefined()
  expect(worktrees.value).toEqual(discovery)
  w.unmount()
  env.sock().event(Events.SessionsChanged, {})
  await vi.advanceTimersByTimeAsync(200)
  expect(background).toHaveBeenCalledTimes(2)
  background.mockResolvedValueOnce({ worktrees: [project] })
  env.workspace.pinned.value!.historyVersion++
  await vi.advanceTimersByTimeAsync(200)
  expect(background).toHaveBeenLastCalledWith(Methods.WorktreesList, { cwd: '/p' })
  expect(worktrees.value.worktrees).toEqual([project])
  env.workspace.pinned.value = null
  expect(worktrees.value.worktrees).toEqual([])
  await nextTick()
  expect(env.pending(Methods.WorktreesList)?.params).toEqual({ cwd: '/p' })
})
