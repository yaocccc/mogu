import { ref, watch, type Ref } from 'vue'
import { Methods, type GitStatus } from '@/protocol/types'
import { call, connection } from '@/stores/connection'

/**
 * useGitLines fills in line counts that SessionMeta.Git leaves out: one
 * fs.git (withLines, the Dashboard's query) per change of `key`, which is
 * empty when no query is wanted. The key holds the directory, branch, file
 * counts, run state and connection, so a reply for an older key is dropped
 * and finishing a run refreshes counts of files that were already changed.
 */
export function useGitLines(key: Ref<string>, cwd: Ref<string>): Ref<GitStatus | null> {
  const result = ref<GitStatus | null>(null)
  watch(key, (k, _, cleanup) => {
    result.value = null
    if (!k) return
    // A → B → A can have two requests for the same key in flight.
    let current = true
    let pending = false
    async function refresh() {
      if (pending || document.hidden) return
      pending = true
      try {
        const reply = await call(Methods.FSGit, { cwd: cwd.value, withLines: true })
        if (current) result.value = reply?.git ?? null
      } catch {
        if (current) result.value = null
      } finally {
        pending = false
      }
    }
    // Edits in another window may change line counts without changing the file count.
    window.addEventListener('focus', refresh)
    document.addEventListener('visibilitychange', refresh)
    cleanup(() => {
      current = false
      window.removeEventListener('focus', refresh)
      document.removeEventListener('visibilitychange', refresh)
    })
    void refresh()
  }, { immediate: true })
  return result
}

export const gitLinesKey = (cwd: string, g: GitStatus, busy: boolean) => [
  cwd, g.branch, g.staged ?? 0, g.modified ?? 0, g.untracked ?? 0, g.conflicts ?? 0, g.changedFiles ?? 0, busy, connection.generation,
].join('\u0000')
