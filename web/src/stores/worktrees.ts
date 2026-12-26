import { computed, shallowRef } from 'vue'
import { registerTestReset } from '@/lib/testReset'
import { Methods, type Worktree, type WorktreesListResult } from '@/protocol/types'
import { call, connection } from './connection'
import { pinned, workspace } from './workspace'

// Picker data only. Session ownership comes from the daemon's history.
const scope = computed(() => JSON.stringify([connection.url, connection.generation, workspace.cwd]))
const snapshot = shallowRef<{ scope: string; result: WorktreesListResult }>()
const empty: WorktreesListResult = { worktrees: [] }
export const worktrees = computed(() => snapshot.value?.scope === scope.value ? snapshot.value.result : empty)
let revision = 0

export async function refreshWorktrees() {
  const cwd = workspace.cwd
  if (!cwd || pinned.value || connection.state !== 'open') return
  const id = ++revision
  const key = scope.value
  try {
    const result = await call(Methods.WorktreesList, { cwd })
    if (id === revision && key === scope.value && Array.isArray(result?.worktrees)) {
      snapshot.value = { scope: key, result }
    }
  } catch {
    // Discovery is optional. Keep any known checkouts for this workspace.
  }
}

export function rememberWorktree(projectCwd: string, tree: Worktree): void {
  if (!projectCwd || projectCwd !== workspace.cwd || !tree.cwd || tree.cwd === projectCwd) return
  revision++ // A list started before creation cannot remove the new checkout.
  const result = worktrees.value
  const trees = result.worktrees.length ? result.worktrees : [{ cwd: projectCwd }]
  snapshot.value = {
    scope: scope.value,
    result: { ...result, worktrees: [...trees.filter(t => t.cwd !== tree.cwd), tree] },
  }
}

registerTestReset(() => {
  snapshot.value = undefined
  revision = 0
})
