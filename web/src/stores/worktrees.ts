import { computed, onScopeDispose, shallowRef, watch } from 'vue'
import { Methods, type Worktree, type WorktreesListResult } from '@/protocol/types'
import { call, connection } from './connection'
import { browsing, pinned, workspace } from './workspace'

// A guest chat changes the foreground socket, not the browsing workspace.
const scope = computed(() => JSON.stringify([
  pinned.value?.url ?? connection.url, browsing.value.info?.startedAt, browsing.value.info?.pid, workspace.cwd,
]))
const send = computed(() => pinned.value ? pinned.value.call : connection.state === 'open' ? call : undefined)
const generation = computed(() => pinned.value ? null : connection.generation)
const snapshot = shallowRef<{ scope: string; result: WorktreesListResult }>()
const empty: WorktreesListResult = { worktrees: [] }
export const worktrees = computed(() => snapshot.value?.scope === scope.value ? snapshot.value.result : empty)
let revision = 0

/** Owned by the shell, since the sidebar can be unmounted. */
export function useWorktreeDiscovery() {
  const sources = [scope, send, generation, () => browsing.value.historyVersion] as const
  watch(sources, ([key, request, socket], [oldKey, oldRequest, oldSocket], cleanup) => {
    if (snapshot.value?.scope !== key) snapshot.value = undefined
    if (key !== oldKey || request !== oldRequest || socket !== oldSocket) {
      void refreshWorktrees()
      return
    }
    // Coalesce history hints. A manual refresh or creation supersedes the hint.
    const id = ++revision
    const timer = setTimeout(() => {
      if (id === revision) void refreshWorktrees()
    }, 150)
    cleanup(() => clearTimeout(timer))
  }, { immediate: true })
  onScopeDispose(() => { revision++ })
}

// First send also needs a fresh list. Only publish it if this is still the
// browsing workspace and nothing newer has changed its membership.
export async function refreshWorktrees(cwd = workspace.cwd, request = send.value): Promise<WorktreesListResult | undefined> {
  if (!cwd || !request) return
  const id = cwd === workspace.cwd && request === send.value ? ++revision : undefined
  const key = scope.value
  const socket = generation.value
  try {
    const result = await request(Methods.WorktreesList, { cwd })
    if (!Array.isArray(result?.worktrees)) return
    if (id === revision && key === scope.value && request === send.value && socket === generation.value) {
      snapshot.value = { scope: key, result }
    }
    return result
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
