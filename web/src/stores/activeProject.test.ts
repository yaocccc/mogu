import { expect, it } from 'vitest'
import { flush } from '../../tests/helpers'
import { routeSetup, setup } from '../../tests/sessions-helpers'

const tree = { cwd: '/tree', projectCwd: '/repo' }

it('distinguishes draft and opening checkout paths from their project', async () => {
  const { store } = await setup()
  const draft = store.activeTab.value!
  expect(store.tabProjectCwd(draft)).toBe(draft.cwd)
  const project = draft.cwd
  expect(store.setDraftWorktree(draft, tree.cwd)).toBe(true)
  expect(store.tabProjectCwd(draft)).toBe(project)
  expect(draft.cwd).toBe(tree.cwd)
  const tab = store.openSession({ logicalId: 'L', ...tree })!
  expect(store.tabProjectCwd(tab)).toBe(tree.projectCwd)
  expect(tab.cwd).toBe(tree.cwd)
})

it('keeps the snapshot project when releasing a checkout and refreshing background rows', async () => {
  const { store } = await routeSetup(tree)
  const tab = store.activeTab.value!
  expect(store.tabProjectCwd(tab)).toBe('/repo')
  store.newDraft()
  await flush()
  store.sweep(Date.now() + store.IDLE_KEEP_MS + 1)
  expect(tab.phase).toBe('parked')
  expect(tab.cwd).toBe('/tree')
  expect(store.tabProjectCwd(tab)).toBe('/repo')

  const { daemon } = await import('./daemon')
  const { updateParked } = await import('./active')
  expect(store.parkActive(daemon.info!).rows).toEqual([])
  tab.unread = true
  const list = store.parkActive(daemon.info!)
  expect(list.rows[0]).toMatchObject(tree)
  updateParked(list, [])
  expect(list.rows[0]).toMatchObject(tree)
})

it('resolves the last viewed checkout’s project on its observer, ignoring stale hosts', async () => {
  const { store } = await setup()
  const { daemon } = await import('./daemon')
  const { refreshParkedTitles, updateParked } = await import('./active')
  store.openSession({ logicalId: 'L', cwd: tree.cwd })
  const list = store.parkActive(daemon.info!)
  updateParked(list, [])
  const summary = { ...tree, logicalId: 'L', file: 'f', nativeId: 'n', modified: 2, indexName: 'Indexed', nativeName: '', title: 'Indexed' }
  let current = true
  let requested: string[] = []
  await refreshParkedTitles(list, async ids => {
    requested = ids
    current = false
    return { sessions: [{ ...summary, indexName: 'Stale', title: 'Stale' }] }
  }, () => current)
  expect(requested).toEqual(['L'])
  expect(list.rows[0].title).toBe('')
  await refreshParkedTitles(list, async () => ({ sessions: [summary] }), () => true)
  expect(list.rows).toMatchObject([{ ...tree, title: 'Indexed', at: 2 }])
})
