import { afterEach, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { Methods } from '@/protocol/types'
import { boot, cleanupSidebar } from '../../../tests/sidebar-helpers'

afterEach(cleanupSidebar)

const parent = { logicalId: 'p', file: '/parent', title: 'Parent', worktree: '/tree' }
const group = { deleteSubagents: 'group', subagentCount: 2, subagentWorktreeCount: 2 }

it.each([
  { children: false, childBranches: 0, checked: true, withTree: true },
  { children: false, childBranches: 0, checked: true, withTree: true, locked: true },
  { children: true, childBranches: 0, checked: false, withTree: true },
  { children: true, childBranches: 2, checked: true, withTree: true },
  { children: true, childBranches: 2, checked: false, withTree: false },
])('confirms only branches for selected worktrees: %o', async ({ children, childBranches, checked, withTree, locked = false }) => {
  const env = await boot([], {})
  const { askDelete } = await import('./actions')
  const { ui, closeLayer } = await import('@/stores/ui')
  askDelete({ ...parent, worktree: withTree ? parent.worktree : undefined })
  await env.reply(Methods.SessionsDeletePreview, {
    ...(children ? group : {}), worktreeBranch: withTree, subagentBranchCount: childBranches, deleteBranches: 'branches',
  })
  const layer = ui.layers[0]
  closeLayer()
  const dialog = mount(layer.component, { props: layer.props })
  if (childBranches) expect(dialog.get('[role="alert"]').text()).toContain('2 local Git branches')
  else if (children) expect(dialog.get('[role="alert"]').text()).toContain('Git branches will be kept.')
  else expect(dialog.find('[role="alert"]').exists()).toBe(false)
  if (withTree) {
    const checkbox = dialog.get('input[type="checkbox"]')
    await checkbox.setValue(true)
    expect(dialog.get('[role="alert"]').text()).toContain(`${childBranches + 1} local Git branch`)
    if (!checked) await checkbox.setValue(false)
  }
  await dialog.get('[data-testid="confirm-yes"]').trigger('click')
  dialog.unmount()
  const expected = childBranches + Number(checked)
  expect(env.pending(Methods.SessionsDelete)?.params).toEqual({
    ...(withTree ? { logicalId: 'p' } : { file: '/parent' }),
    removeWorktree: checked ? '/tree' : undefined, deleteSubagents: children ? 'group' : undefined,
    deleteBranches: expected ? 'branches' : undefined,
  })
  await env.reply(Methods.SessionsDelete, {
    worktreeRemoved: checked && !locked, subagentWorktreesIncomplete: !withTree,
    branchesRemoved: expected > 1 || locked ? expected - 1 : expected,
  })
  const toast = ui.toasts.at(-1)!
  expect(toast.level).toBe(expected > 1 || locked ? 'warning' : 'success')
  if (locked) expect(toast.text).toBe('Session deleted, worktree not removed. 1 local Git branch was kept.')
  if (expected > 1) expect(toast.text).toContain('1 local Git branch was kept')
  if (!withTree) expect(toast.text).toContain('not all subagent worktrees were removed')
})

it.each([
  { deleteBranches: 'token' }, { worktreeBranch: true }, { worktreeBranch: 'true', deleteBranches: 'token' },
  { subagentBranchCount: -1 }, { subagentBranchCount: 3, deleteBranches: 'token' }, { subagentBranchCount: 1 },
])('rejects inconsistent branch scope: %o', async fields => {
  const env = await boot([], {})
  const { askDelete } = await import('./actions')
  const { ui } = await import('@/stores/ui')
  askDelete(parent)
  await env.reply(Methods.SessionsDeletePreview, { ...group, ...fields })
  expect(ui.layers).toHaveLength(0)
  expect(ui.toasts.at(-1)?.level).toBe('error')
  expect(env.pending(Methods.SessionsDelete)).toBeUndefined()
})
