import { expect, it } from 'vitest'
import { bootTestPage, snapshot } from '../../../tests/helpers'
import { live } from '../../../tests/sidebar-helpers'

it('includes overflow work, prioritizes dialogs over work and unread, and excludes hidden sessions', async () => {
  const rows = Array.from({ length: 10 }, (_, i) => live(`s${i}`, `f${i}`, 'working', { modified: i }))
  const { sessions: { sessions } } = await bootTestPage({}, { live: rows })
  const { tasks, attentionCount } = await import('./tasks')
  expect(sessions.tabs.some(tab => tab.summary)).toBe(true)
  const tabs = sessions.tabs.filter(tab => tab.session)
  const [waiting, hidden, working] = tabs
  waiting.snapshot = snapshot(waiting.session, 1, [], {
    status: 'working', busy: true, projectCwd: '/team/repo', cwd: '/worktrees/search',
    dialogs: [{ id: 'd', method: 'confirm', title: 'Approve\nchange?', created: 1 }],
  })
  hidden.snapshot = snapshot(hidden.session, 1, [], { hidden: true, status: 'working' })
  waiting.unread = working.unread = true
  expect(tasks.value).toHaveLength(9)
  expect(tasks.value[0]).toMatchObject({ kind: 'waiting', project: 'repo/search', preview: 'Approve change?' })
  expect(tasks.value.slice(1).every(task => task.kind === 'working')).toBe(true)
  expect(attentionCount.value).toBe(1)

  working.snapshot = snapshot(working.session, 2, [], { status: 'error', error: 'Request\nfailed' })
  expect(tasks.value[1]).toMatchObject({ kind: 'unread', preview: 'Request failed' })
  expect(attentionCount.value).toBe(2)
})

it('keeps daemon identities distinct and only trusts online work, retaining unread updates', async () => {
  const { daemonStore: { daemon } } = await bootTestPage()
  const { activeHosts } = await import('@/stores/active')
  const { tasks, attentionCount } = await import('./tasks')
  const row = { session: 'same', file: 'f', cwd: '/p', title: 'Shared', status: 'working' as const, unread: false }
  for (const id of ['a', 'b']) {
    activeHosts.set(id, { url: `ws://${id}/ws`, status: 'online', working: 1, waiting: 0,
      list: { info: daemon.info!, projects: [], viewed: '', rows: [{ ...row, at: id === 'a' ? 1 : 2 }] } })
  }
  expect(tasks.value.map(task => task.at)).toEqual([2, 1])
  expect(new Set(tasks.value.map(task => task.key)).size).toBe(2)
  expect(new Set(tasks.value.map(task => task.host)).size).toBe(2)
  const a = activeHosts.get('a')!
  activeHosts.set('a', { ...a, status: 'offline' })
  expect(tasks.value).toHaveLength(1)
  activeHosts.set('a', { ...a, list: { ...a.list!, rows: [{ ...row, status: 'idle', unread: true }] } })
  expect(tasks.value.map(task => task.kind)).toEqual(['unread', 'working'])
  expect(attentionCount.value).toBe(1)
})
