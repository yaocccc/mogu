// @vitest-environment node
import { expect, it } from 'vitest'
import { previewRows, projectSessions } from './projection'

const base = { projectCwd: '/app/', state: '' as const }
const local = { ...base, key: 'tab', hostId: 'local', unread: false }
const registered = (_host: string, dir: string) => dir === '/app'

it('joins only the workspace host and keeps runtime state and project order', () => {
  const remote = { ...local, hostId: 'remote', logicalId: '1', state: 'waiting' as const, unread: true }
  const active = { ...local, logicalId: '1', unread: true }
  const recent = { ...base, logicalId: '1', state: 'working' as const }
  const other = { ...base, projectCwd: '/app', logicalId: '2' }
  const result = projectSessions([remote, active], [recent, other], 'local', 2, registered)
  expect(result.working).toEqual([{ active: remote }])
  expect(result.idle).toEqual([{ active, recent }, { recent: other }])
  expect(result.projects.map(g => [g.host, g.cwd, g.rows])).toEqual([
    ['remote', '/app', result.working], ['local', '/app', result.idle],
  ])
  expect(new Set(result.projects.map(g => g.key)).size).toBe(2)
  expect(result.more).toBe(false)
})

it('keeps history order across linked tabs, later pages and other hosts', () => {
  const [parent, fork, older, oldest] = ['p', 'f', 'o', 'x'].map(logicalId => ({ ...base, logicalId }))
  const tab = (logicalId: string) => ({ ...local, logicalId, key: logicalId })
  const active = [{ ...tab('x'), current: true }, tab('f'), tab('o'), { ...tab('o'), hostId: 'remote', lastViewed: true }]
  const history = [parent, fork, older]
  const project = (pages: typeof history) => projectSessions(active, pages, 'local', Infinity, registered)
  const before = project(history)
  expect(before.idle).toEqual([
    { recent: parent }, { recent: fork, active: active[1] }, { recent: older, active: active[2] },
    { active: active[0] }, { active: active[3] },
  ])
  const after = project([...history, oldest])
  expect(after.projects[0].rows.map(row => row.recent)).toEqual([...history, oldest])
  expect(after.projects[1].rows).toEqual([{ active: active[3] }])
})

it('joins provisional tabs, files and handles without merging conflicting logical IDs', () => {
  const active = [local, { ...local, key: 'file', file: '/f' }, { ...local, key: 'live', session: 's' },
    { ...local, key: 'saved', logicalId: 'a', file: '/other', session: 'other', current: true }]
  const history = [{ ...base, tabId: 'tab' }, { ...base, logicalId: 'new', file: '/f' }, { ...base, session: 's' },
    { ...base, logicalId: 'b', file: '/other', session: 'other' }]
  const result = projectSessions(active, history, 'local', Infinity, registered)
  expect(result.idle).toEqual([
    ...active.slice(0, 3).map((a, i) => ({ active: a, recent: history[i] })),
    { recent: history[3] }, { active: active[3] },
  ])
})

it('counts visits in both previews while keeping current, unread and work beyond the cutoff', () => {
  const saved = Array.from({ length: 8 }, (_, i) => ({ ...base, logicalId: String(i) }))
  const waiting = { ...base, session: 's', state: 'waiting' as const }
  const history = [...saved, waiting]
  const views = saved.map(({ logicalId }, i) => ({ ...local, logicalId, key: logicalId, current: i === 7, unread: i === 6 }))
  const status = projectSessions(views, history, 'local', 5, registered)
  expect(status.idle.map(row => row.recent)).toEqual([...saved.slice(0, 5), saved[6], saved[7]])
  expect(status.working).toEqual([{ recent: waiting }])
  expect(status.more).toBe(true)

  const grouped = projectSessions(views, history, 'local', Infinity, registered)
  expect(previewRows(grouped.projects[0].rows, 5)).toEqual({ visible: [...status.idle, ...status.working], more: true })
  const seen = views.map((v, i) => ({ ...v, current: i === 0, unread: i === 1 }))
  const selected = projectSessions(seen, history, 'local', 5, registered)
  expect(selected.idle.map(row => row.recent)).toEqual(saved.slice(0, 5))
})

it('keeps a working child under its idle parent across worktrees and hosts', () => {
  const parent = { ...base, logicalId: 'parent' }
  const child = { ...local, logicalId: 'child', delegatedBy: 'parent', cwd: '/checkout', state: 'working' as const }
  const remote = { ...child, hostId: 'remote' }
  const result = projectSessions([child, remote], [parent], 'local', 0, registered)
  expect(result.working.map(r => r.active?.logicalId ?? r.recent?.logicalId)).toEqual(['parent', 'child', 'child'])
  expect(result.working.map(r => r.owner?.recent)).toEqual([undefined, parent, undefined])
  expect(result.projects[0].rows.map(r => r.active ?? r.recent)).toEqual([parent, child])
  expect(result.idle).toEqual([])
})

it('excludes the whole working family before counting idle preview slots', () => {
  const parent = { ...base, logicalId: 'parent' }
  const child = { ...base, logicalId: 'child', delegatedBy: 'parent' }
  const busy = { ...child, logicalId: 'busy', state: 'working' as const }
  const idle = ['first', 'second'].map(logicalId => ({ ...base, logicalId }))
  const project = (limit: number) => projectSessions([], [parent, child, busy, ...idle], 'local', limit, registered)
  const result = project(2)
  expect(result.working.map(row => row.recent)).toEqual([parent, child, busy])
  expect(result.idle.map(row => row.recent)).toEqual(idle)
  expect(result.more).toBe(false)
  expect(project(1).more).toBe(true)
  expect(project(Infinity).idle).toEqual(result.idle)
})

it('follows live order when some work has not reached history', () => {
  const working = { ...local, state: 'working' as const }
  const later = { ...working, key: 'later', liveIndex: 1 }
  const earlier = { ...working, key: 'earlier' }
  const recent = { ...base, tabId: 'earlier', liveIndex: 0 }
  const result = projectSessions([later, earlier], [recent], 'local', 0, registered)
  expect(result.working).toEqual([{ active: earlier, recent }, { active: later }])
})

it('omits unmatched idle visits on every host without hiding provisional, unread or working views', () => {
  const idle = { ...local, logicalId: 'old' }
  const provisional = { ...local, key: 'pending', session: 'new' }
  const unread = { ...local, key: 'unread', logicalId: 'done', unread: true }
  const work = { ...local, key: 'work', logicalId: 'busy', state: 'working' as const }
  const remote = { ...idle, hostId: 'remote' }
  const last = { ...remote, key: 'last', logicalId: 'last', lastViewed: true }
  const views = [idle, provisional, unread, work, remote, last]
  for (const limit of [0, Infinity]) {
    const result = projectSessions(views, [], 'local', limit, registered)
    expect(result.idle).toEqual([{ active: provisional }, { active: unread }, { active: last }])
    expect(result.working).toEqual([{ active: work }])
    expect(result.more).toBe(false)
  }
})
