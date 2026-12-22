import { afterEach, expect, it, vi } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { Events, Methods } from '@/protocol/types'
import { bootTestPage } from '../../../tests/helpers'

enableAutoUnmount(afterEach)
afterEach(() => { vi.useRealTimers() })

const project = { name: 'P', cwd: '/p' }
const plain = { projectCwd: '/p', indexed: true, limit: 20 }
const linked = { cwd: '/trees/linked', projectCwd: '/p' }

async function boot() {
  vi.useFakeTimers()
  const env = await bootTestPage({}, { projects: [project] })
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
  const live = { cwd, projectCwd: '/p', status: 'working', phase: 'live', file: '', nativeId: '', modified: 1 }
  env.sock().event(Events.SessionsLive, { sessions: [
    { ...live, session: 'a', name: 'Unpublished' },
    { ...live, session: 'b', name: 'Later page', logicalId: 'busy', availability: 'available' },
    { ...live, session: 'c', name: 'Nested', projectCwd: '/other' },
    { ...live, session: 'd', name: 'Hidden', hidden: true },
  ] })
  const saved = { cwd, projectCwd: '/p', modified: 1, file: '', nativeId: '', name: 'Saved', logicalId: 'linked-id' }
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

it('retains the project cursor on refresh and drops replies after a project change', async () => {
  const env = await boot()
  const w = mount((await import('./Sidebar.vue')).default)
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual(plain)
  const row = { ...linked, logicalId: 'a', file: '', name: 'Old', modified: 1 }
  await env.reply(Methods.SessionsList, { sessions: [row], next: 'second' })
  env.sock().event(Events.SessionsChanged, {})
  await vi.advanceTimersByTimeAsync(200)
  expect(env.pending(Methods.SessionsList)?.params).toEqual(plain)
  await env.reply(Methods.SessionsList, { sessions: [row], next: 'second' })
  await w.get('[data-testid="recent-load-more"]').trigger('click')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...plain, cursor: 'second' })
  env.workspace.selectProject({ name: 'Next', cwd: '/next' })
  await vi.advanceTimersByTimeAsync(200)
  await env.reply(Methods.SessionsList, { sessions: [{ ...row, logicalId: 'b' }] })
  expect(w.get('[data-testid="history"]').text()).not.toContain('Old')
  expect(env.pending(Methods.SessionsList)?.params).toEqual({ ...plain, projectCwd: '/next' })
  expect(env.sock().methods()).not.toContain(Methods.WorktreesList)
})

it('shows linked activity while titles are pending', async () => {
  const env = await boot()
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
