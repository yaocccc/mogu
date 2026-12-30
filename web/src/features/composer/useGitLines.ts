import { computed, ref, watch, type Ref } from 'vue'
import { Methods, type GitStatus, type SessionMeta } from '@/protocol/types'
import { call, connection } from '@/stores/connection'
import { gitChanges } from './status'

const pollMs = 5000
// fs.git shares completed line queries for two seconds, including a query
// that was already in flight when the turn ended.
const afterRunMs = 2100

/** SessionMeta can stay unchanged through repeated edits to the same file. */
export function useGitLines(meta: Ref<SessionMeta | undefined>) {
  const result = ref<GitStatus | null>(null)
  const target = computed(() => {
    const m = meta.value
    if (connection.state !== 'open' || !m?.cwd || !m.git?.branch || m.git.linesKnown) return ''
    return [connection.generation, m.session, m.cwd, m.git.branch].join('\u0000')
  })
  const files = computed(() => {
    const g = meta.value?.git
    if (!g || !gitChanges(g)) return ''
    return [g.staged, g.modified, g.untracked, g.conflicts, g.changedFiles].join(':')
  })
  const busy = computed(() => !!meta.value?.busy)

  // The file-count patch can follow the busy → idle patch. Keep the
  // post-run check across both, but never carry it to another worktree.
  let recheck = false
  watch([target, files, busy], ([key, dirty, running], [previous, , wasRunning], cleanup) => {
    result.value = null
    if (!key || key !== previous || running) recheck = false
    else if (wasRunning) recheck = true
    if (!key || (!dirty && !running && !recheck)) return

    const { cwd, git } = meta.value!
    let current = true
    // An immediate reply can still be a cached clean tree from before the edit.
    let confirmDirty = !!dirty
    let pending = false
    let timer: ReturnType<typeof setTimeout> | undefined
    function schedule(delay: number) {
      timer = setTimeout(() => {
        recheck = false
        confirmDirty = false
        void refresh()
      }, delay)
    }
    async function refresh() {
      clearTimeout(timer)
      if (pending || document.hidden) return
      pending = true
      try {
        const reply = await call(Methods.FSGit, { cwd, withLines: true })
        if (current) result.value = reply.git && reply.git.branch === git?.branch ? reply.git : null
      } catch {
        if (current) result.value = null
      } finally {
        pending = false
      }
      if (!current || document.hidden) return
      if (recheck) schedule(afterRunMs)
      else if (running || confirmDirty || gitChanges(result.value ?? git)) schedule(pollMs)
    }
    window.addEventListener('focus', refresh)
    document.addEventListener('visibilitychange', refresh)
    cleanup(() => {
      current = false
      clearTimeout(timer)
      window.removeEventListener('focus', refresh)
      document.removeEventListener('visibilitychange', refresh)
    })
    if (dirty || recheck) void refresh()
    else if (!document.hidden) schedule(pollMs)
  }, { immediate: true })
  return result
}
