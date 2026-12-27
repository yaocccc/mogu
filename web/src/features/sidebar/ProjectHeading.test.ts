import { enableAutoUnmount, mount } from '@vue/test-utils'
import { afterEach, expect, it } from 'vitest'
import { Methods } from '@/protocol/types'
import { boot, cleanupSidebar } from '../../../tests/sidebar-helpers'

const a = { name: 'A', cwd: '/a' }
const b = { name: 'B', cwd: '/b' }
enableAutoUnmount(afterEach)
afterEach(cleanupSidebar)

it.each([a, b])('opens the unsent draft at $name’s root without sending or folding', async project => {
  const env = await boot([a, b])
  const draft = env.sessions.newDraft()
  draft.draft = 'Keep this'
  expect(env.sessions.setDraftWorktree(draft, '/tree')).toBe(true)
  env.sessions.openSession({ session: 'other', cwd: '/elsewhere' })
  const w = mount((await import('./ProjectHeading.vue')).default, { props: { ...project, project, folded: true } })
  const before = env.sock().sent.length
  await w.get('[data-testid="project-new-session"]').trigger('click')
  expect(w.emitted('draft')).toHaveLength(1)
  expect(w.emitted('toggle')).toBeUndefined()
  expect(env.workspace.workspace.cwd).toBe(project.cwd)
  expect(env.sessions.activeTab.value).toBe(draft)
  expect(draft).toMatchObject({ cwd: project.cwd, draft: 'Keep this' })
  expect(draft.projectCwd).toBeUndefined()
  expect(env.sock().sent.slice(before).map(f => f.method)).toEqual([Methods.ProjectsUse])
})

it('keeps the menu separate from folding and hides workspace actions for other hosts', async () => {
  await boot([a])
  const w = mount((await import('./ProjectHeading.vue')).default, { props: { ...a, project: a, folded: false }, attachTo: document.body })
  await w.get('[data-testid="project-actions"]').trigger('click')
  expect(document.querySelector('[data-testid="menu-rename"]')).not.toBeNull()
  expect(w.emitted('toggle')).toBeUndefined()
  await w.setProps({ project: undefined })
  expect(w.find('[data-testid="project-actions"]').exists()).toBe(false)
  expect(w.find('[data-testid="project-new-session"]').exists()).toBe(false)
  await w.get('[data-testid="project-toggle"]').trigger('click')
  expect(w.emitted('toggle')).toHaveLength(1)
})
