import { reactive } from 'vue'
import { registerTestReset } from '@/lib/testReset'
import type { Dashboard, GitStatus } from '@/protocol/types'

/** Shared with local widget preferences, independently of the subscription lifecycle. */
export const dash = reactive({
  /** Last accepted snapshot. */
  data: null as Dashboard | null,
  /** Daemon-side state last requested on this connection. */
  active: false as false | 'history' | 'passive',
  inflight: false,
  /** History refused on this connection. Plugin cards can still subscribe passively. */
  off: '' as '' | 'failed',
  /** Worktree card of `gitCwd`. */
  gitCwd: '',
  git: null as GitStatus | null,
  gitReady: false,
  gitPending: false,
  gitAt: 0,
})

registerTestReset(() => {
  dash.data = null
  dash.active = false
  dash.inflight = false
  dash.off = ''
  dash.gitCwd = ''
  dash.git = null
  dash.gitReady = false
  dash.gitPending = false
  dash.gitAt = 0
})
