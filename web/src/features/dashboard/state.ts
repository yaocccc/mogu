import { reactive, watch } from 'vue'
import { Events, Methods } from '@/protocol/types'
import type { Dashboard, FSGitResult, GitStatus } from '@/protocol/types'
import { isUnknownMethod } from '@/protocol/errors'
import { call, connection, isOpen, onEvent, onReady, onReset } from '@/stores/connection'
import { needsHistory } from './layout'

/**
 * History statistics and the worktree card (follows internal/tui/dashboard.go).
 *
 * The daemon shares one history scan among the connections subscribed with
 * dashboard.subscribe and sends whole view.Dashboard replacements
 * (dashboard.changed). This client subscribes only while a dashboard is on
 * screen with a history widget, and unsubscribes when it leaves. At most one
 * subscribe/unsubscribe is in flight, so a quick toggle never reaches the
 * daemon out of order; the wanted state converges after each reply.
 * Subscriptions belong to a connection: after a reconnect it subscribes
 * again, and after a daemon restart (revisions start over) the old data is
 * dropped.
 */

export const dash = reactive({
  /** Last accepted snapshot. */
  data: null as Dashboard | null,
  /** Daemon-side state last requested on this connection. */
  active: false,
  inflight: false,
  /** Subscribing failed on this connection: 'unsupported' (older daemon) or 'failed'. No retry. */
  off: '' as '' | 'unsupported' | 'failed',
  /** Worktree card of `gitCwd`. */
  gitCwd: '',
  git: null as GitStatus | null,
  gitReady: false,
  gitPending: false,
  gitAt: 0,
})

let visible = 0
let version = 0
let gen = -1
let gitVersion = 0

/** WORKTREE_EVERY throttles fs.git refreshes (like the terminal client). */
export const WORKTREE_EVERY = 5_000

function resetConnection(): void {
  gen = connection.generation
  dash.active = false
  dash.inflight = false
  dash.off = ''
  dash.gitPending = false
  version++
  gitVersion++
}

/** reconcile sends at most one subscribe/unsubscribe towards the wanted state. */
export function reconcile(): void {
  if (gen !== connection.generation) resetConnection()
  if (!isOpen()) return
  const want = visible > 0 && needsHistory()
  if (want === dash.active || dash.inflight || dash.off) return
  dash.active = want
  dash.inflight = true
  const v = ++version
  const g = gen
  const method = want ? Methods.DashboardSubscribe : Methods.DashboardUnsubscribe
  call(method).then(
    (res) => {
      if (v !== version || g !== connection.generation) return
      dash.inflight = false
      if (want && res && typeof res === 'object') accept(res as Dashboard)
      reconcile()
    },
    (e) => {
      if (v !== version || g !== connection.generation) return
      dash.inflight = false
      dash.active = false
      // A dropped connection is not a refusal: onReady subscribes again.
      if (!isOpen()) return
      // An older daemon (unknown_method) or a refusal: say so, don't ask again
      // on this connection.
      if (want) dash.off = isUnknownMethod(e) ? 'unsupported' : 'failed'
      reconcile()
    },
  )
}

/**
 * accept takes a whole snapshot while subscribed. Late events after an
 * unsubscribe and older revisions of the same daemon are dropped.
 */
export function accept(v: Dashboard): void {
  if (!dash.active || !v || typeof v !== 'object') return
  if (dash.data && Number(v.revision) < Number(dash.data.revision)) return
  dash.data = v
}

/** setVisible counts dashboards on screen (a mounted home view adds one). */
export function setVisible(on: boolean): void {
  visible = Math.max(0, visible + (on ? 1 : -1))
  reconcile()
}

/** forgetDaemon drops data of a previous daemon (revisions restart). */
export function forgetDaemon(): void {
  dash.data = null
  dash.gitCwd = ''
  dash.git = null
  dash.gitReady = false
  dash.gitAt = 0
}

/**
 * refreshGit reads the worktree summary of `cwd` at most every five
 * seconds (`force` skips the wait); a new directory starts over and drops
 * the old one's replies.
 */
export function refreshGit(cwd: string, force = false, now = Date.now()): void {
  if (cwd !== dash.gitCwd) {
    dash.gitCwd = cwd
    dash.git = null
    dash.gitReady = false
    dash.gitPending = false
    dash.gitAt = 0
    gitVersion++
  }
  if (!cwd || !isOpen() || dash.gitPending) return
  if (!force && dash.gitAt && now - dash.gitAt < WORKTREE_EVERY) return
  dash.gitPending = true
  dash.gitAt = now
  const v = ++gitVersion
  call(Methods.FSGit, { cwd, withLines: true }).then(
    (res: FSGitResult) => {
      if (v !== gitVersion || cwd !== dash.gitCwd) return
      dash.git = res?.git ?? null
      dash.gitReady = true
      dash.gitPending = false
    },
    () => {
      if (v !== gitVersion || cwd !== dash.gitCwd) return
      // Not a worktree, Git missing, an older daemon or a dropped connection:
      // the card says Git is unavailable; a later refresh tries again.
      dash.git = null
      dash.gitReady = true
      dash.gitPending = false
    },
  )
}

let installed = false

/** installDashboardState wires events and connection hooks (once). */
export function installDashboardState(): void {
  if (installed) return
  installed = true
  onEvent(Events.DashboardChanged, (v) => accept(v as Dashboard))
  onReady((_info, ctx) => {
    if (ctx.restarted) forgetDaemon()
    resetConnection()
    reconcile()
  })
  onReset(() => {
    forgetDaemon()
    resetConnection()
  })
  // Showing or hiding every history widget changes whether a subscription is needed.
  watch(needsHistory, () => reconcile())
}

/** For tests: forget module state. */
export function _resetForTest(): void {
  visible = 0
  version = 0
  gen = -1
  gitVersion = 0
  forgetDaemon()
  dash.active = false
  dash.inflight = false
  dash.off = ''
  dash.gitPending = false
  installed = false
}
