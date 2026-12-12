import { computed, markRaw, reactive, watch } from 'vue'
import { applyPatch, normalizeSnapshot } from '@/protocol/apply'
import { Codes, Events, Methods, Statuses } from '@/protocol/types'
import { forgetQueued, keepQueued, ownsSubmission, queuedIds, resolveQueued, restoreFollower, unsent } from './queuedInput'
import { advances, terminal, routeLabel, canAcknowledge, historyRoute, identity, initialRoute, matchesSession, nativeHandoff, newOperationId, nextRoute, preferredThinking, routeOwner, routed, uncertain } from './routes'
import type { OperationStatus, Behavior, Image, Patch, SessionInfo, SessionMeta, Snapshot } from '@/protocol/types'
import { LocalCodes, MoguError, errorCode, errorMessage } from '@/protocol/errors'
import { t } from '@/lib/i18n'
import { knownSummaryTitle, oneLine } from '@/lib/format'
import { localId } from '@/lib/id'
import { call, connection, isOpen, onEvent, onLeave, onReady, onReset } from './connection'
import { daemon, initialLive } from './daemon'
import { loadPref, savePref } from './prefs'
import { toast } from './ui'
import { workspace } from './workspace'

/**
 * The sessions this page has looked at, and the New session draft of each
 * project. There are no tabs to open or close: the sidebar lists sessions,
 * the one being viewed is `activeTab`, and everything else is managed here
 * without the user's help. (Code names such as Tab stay for brevity: a Tab
 * is one session's view state in this page.)
 *
 * Life of a view:
 *   draft ──first send──▶ session.new → session.subscribe → session.prompt
 *   file  ──────────────▶ session.open → session.subscribe
 *   live handle ────────▶ session.subscribe
 * A subscribed view applies session.patch in revision order; a gap or a
 * mismatched item resubscribes. A handle the daemon no longer knows
 * (not_found, daemon restart) is reopened by file; a session that was never
 * saved is gone, and its unsent text moves to the project's New session.
 * A send whose outcome is unknown is never retried: the text goes back into
 * the draft.
 *
 * Background subscriptions: a session keeps its subscription after the user
 * looks elsewhere while it runs, waits for an answer, has a message on its
 * way or has no file yet. Otherwise it is kept IDLE_KEEP_MS after it was left
 * (or became idle, whichever is later) so switching back is instant, and at
 * most MAX_BACKGROUND loaded sessions stay subscribed in the background (the
 * idle one seen longest ago goes first). Releasing only unsubscribes (never
 * session.close; the daemon then stops an idle Pi) and parks the view: its
 * draft, attachments and fold choices stay, and viewing it again reopens it
 * by file. Each project has exactly one New session draft; it becomes a
 * listed session with its first send.
 *
 * The Active list (`sessions.active`, `activeTabs`): every session viewed in
 * this page, or created from a New session, in the order it joined. It lives
 * in memory only: a reload or daemon switch seeds it from live sessions and shows
 * the New session. `closeSession` takes a session off it and drops its view
 * (session.unsubscribe only, never session.close); a running task goes on,
 * and the draft stays saved by file.
 */

/** An idle session stays subscribed this long after it was left. */
export const IDLE_KEEP_MS = 5 * 60_000
/** At most this many loaded sessions stay subscribed besides the viewed one. */
export const MAX_BACKGROUND = 8
export const HISTORY_BYTES = 64 * 1024

/** parked: released in the background; viewing it reopens it by file. */
export type TabPhase = 'draft' | 'opening' | 'subscribing' | 'sync-failed' | 'ready' | 'parked'

/** The next model and thinking level for a draft or a native session. */
export interface Staged {
  routeId?: string
  provider?: string
  modelId?: string
  thinking?: string
}

export interface Tab {
  speed?: { routeId: string; level: string }
  operations?: Map<string, OperationStatus>
  /** Current membership is distinct from the per-ID receipt high-water marks. */
  pendingIds?: Set<string>
  missingReceipts?: Set<string>
  creationId?: string
  creationReleased?: boolean
  logicalId?: string
  // Last unresolved client request, persisted before its first write.
  receipt?: OperationStatus
  /** In-memory summary for a parked tab in another project. */
  listTitle?: string
  /** Client-local id. */
  id: string
  /** Daemon handle; empty for drafts and while (re)opening. */
  session: string
  /** Session file; empty until the session is saved. */
  file: string
  cwd: string
  phase: TabPhase
  /** Latest snapshot (immutable, not deeply reactive). */
  snapshot: Snapshot | null
  /** Composer text. */
  draft: string
  /** Text being sent, shown until the transcript has it. */
  pending: string
  /** Display only. Never saved as a draft or used to recover a send. */
  firstEcho?: { operationId: string; text: string; images?: Image[] }
  sending: boolean
  /** Finished, or began waiting for an answer, while viewed elsewhere. */
  unread: boolean
  staged: Staged
}

export interface SendOptions {
  onSubmit?: () => void
  behavior?: Behavior
  images?: Image[]
}

export const sessions = reactive({
  tabs: [] as Tab[],
  activeId: '',
  /** The Active list: ids of the sessions viewed or created in this page, in joining order (memory only). */
  active: [] as string[],
})

export const activeTab = computed<Tab | null>(() => sessions.tabs.find((t) => t.id === sessions.activeId) ?? null)

/** The sessions of the Active list, in order. */
export const activeTabs = computed<Tab[]>(() => sessions.active.map((id) => getTab(id)).filter((t): t is Tab => !!t))

// Per-tab bookkeeping that the UI never renders.
interface Runtime {
  provisional?: string
  subToken: number
  openToken: number
  buffer: Patch[]
  wasWorking: boolean
  /**
   * Absolute transcript end when the pending text was sent; -1 while
   * unknown. Only a new user item (not prepended history) confirms delivery, so
   * the message is never shown twice while the prompt reply is on its way;
   * `delivered` then records that the text is in the session already.
   */
  submittingId?: string
  pendingFrom: number
  delivered: boolean
  /** Waiting for an answer in the last snapshot. */
  wasWaiting: boolean
  /** The next snapshot is the first after (re)subscribing: no unread mark. */
  primed: boolean
  /** When the user last left this view (ms); 0 while viewed. */
  leftAt: number
  /** Since when the session is idle (ms); 0 while it runs or waits. */
  calmSince: number
}
const runtime = new Map<string, Runtime>()
function rt(tab: Tab): Runtime {
  let r = runtime.get(tab.id)
  if (!r) {
    r = { subToken: 0, openToken: 0, buffer: [], wasWorking: false, pendingFrom: -1, delivered: false, wasWaiting: false, primed: false, leftAt: 0, calmSince: 0 }
    if (tab.receipt?.state === 'send_attempting' && tab.receipt.targetLogicalId === tab.logicalId) {
      r.provisional = tab.receipt.operationId
    }
    runtime.set(tab.id, r)
  }
  return r
}

// ---- queries ----

export function getTab(id: string): Tab | undefined {
  return sessions.tabs.find((t) => t.id === id)
}

export function tabBySession(handle: string): Tab | undefined {
  return handle ? sessions.tabs.find((t) => t.session === handle) : undefined
}

export function tabByFile(file: string): Tab | undefined {
  return file ? sessions.tabs.find((t) => t.file === file) : undefined
}

export function tabMeta(tab: Tab | null | undefined): SessionMeta | null {
  return tab?.snapshot?.meta ?? null
}

export function isBusy(tab: Tab | null | undefined): boolean {
  const m = tabMeta(tab)
  return !!m && (m.busy || m.compacting)
}

export function isDraft(tab: Tab | null | undefined): boolean {
  return !!tab && !tab.session && !identity(tab)
}

/** A tab without any message: drafts and empty sessions (shows the Dashboard). */
export function isEmptyTab(tab: Tab | null | undefined): boolean {
  if (!tab) return true
  // First-turn approval can precede both the ACK and any transcript item.
  if (tab.pending || tab.firstEcho || tabMeta(tab)?.dialogs?.length || tabMeta(tab)?.busy) return false
  if (isDraft(tab)) return true
  // A queued next turn can arrive before the first native history item.
  return tab.phase === 'ready' && transcriptEnd(tab.snapshot) === 0 &&
    !pendingOperations(tab).some(op => op.state === 'queued')
}

export function liveTitle(s?: SessionInfo | null): string {
  return [s?.name, s?.title].find(text => text && text !== 'New session' && text !== s?.logicalId && text !== s?.nativeId && text !== s?.session) || ''
}

function directTabTitle(tab: Tab): string {
  const live = daemon.live.find(s => tab.logicalId ? s.logicalId === tab.logicalId : !!tab.session && s.session === tab.session)
  const name = liveTitle(tabMeta(tab)) || liveTitle(live)
  if (name) return name
  const first = !tab.snapshot?.itemBase && tab.snapshot?.items.find(i => i.role === 'user')?.text
  return (first || tab.firstEcho?.text || tab.pending || '').slice(0, 80)
}

export function knownTabTitle(tab: Tab): string {
  return directTabTitle(tab) || tab.listTitle || ''
}

// A restored tab can be parked outside the current project's history page.
// Request only those identities. Never open or subscribe just for a title.
async function refreshTabTitles(current: () => boolean) {
  const missing = new Map<string, Tab>()
  for (const tab of activeTabs.value) {
    if (!tab.logicalId || tabMeta(tab)?.hidden || directTabTitle(tab)) continue
    if (!daemon.live.some(s => s.logicalId === tab.logicalId && s.hidden)) missing.set(tab.logicalId, tab)
  }
  const ids = [...missing.keys()]
  for (let i = 0; i < ids.length && current(); i += 200) {
    const logicalIds = ids.slice(i, i + 200)
    try {
      const result = await call(Methods.SessionsList, { logicalIds })
      if (!current()) return
      for (const s of result.sessions ?? []) {
        if (!s.logicalId || !logicalIds.includes(s.logicalId)) continue
        const tab = missing.get(s.logicalId)
        if (!tab || getTab(tab.id) !== tab || tab.logicalId !== s.logicalId) continue
        const title = knownSummaryTitle(s)
        if (title) tab.listTitle = title
      }
    } catch { /* Keep the last known name until the next history refresh. */ }
  }
}

export function tabTitle(tab: Tab): string {
  const name = knownTabTitle(tab)
  if (name) return name
  if (tab.logicalId) return t('Untitled session', '未命名会话')
  if (tab.file) return tab.file.replace(/^.*[\\/]/, '')
  return t('New session', '新会话')
}

function transcriptEnd(s: Snapshot | null): number {
  return (s?.itemBase ?? 0) + (s?.items.length ?? 0)
}

// ---- views ----

function makeTab(init: Partial<Tab>): Tab {
  return {
    id: localId('tab'),
    session: '',
    file: '',
    cwd: '',
    phase: 'draft',
    snapshot: null,
    draft: '',
    pending: '',
    sending: false,
    unread: false,
    staged: {},
    ...init,
  }
}

/** activate views a session (or a draft); a parked one is reopened by file. */
export function activate(id: string): void {
  const tab = getTab(id)
  if (!tab) return
  const prev = getTab(sessions.activeId)
  if (prev && prev.id !== id) rt(prev).leftAt = Date.now()
  sessions.activeId = id
  tab.unread = false
  rt(tab).leftAt = 0
  follow(tab)
  if (tab.phase === 'parked') wake(tab)
  queueSweep()
}

/** follow puts a session (never a New session draft) on the Active list once. */
function follow(tab: Tab): void {
  if (!isDraft(tab) && !sessions.active.includes(tab.id)) sessions.active.push(tab.id)
}

/**
 * closeSession takes a session off the Active list and drops this page's
 * view of it: only session.unsubscribe, never session.close, so a running
 * task goes on and the daemon stops an idle Pi by itself. The session is not
 * deleted and its unsent text stays saved by file. Closing the viewed one
 * shows the next on the list (else the previous), else the New session.
 */
export function closeSession(id: string): void {
  const tab = getTab(id)
  if (!tab || isDraft(tab)) return
  const i = sessions.active.indexOf(id)
  if (sessions.activeId === id) {
    const next = i >= 0 ? (sessions.active[i + 1] ?? sessions.active[i - 1]) : undefined
    sessions.activeId = ''
    if (next && getTab(next)) activate(next)
    else newDraft()
  }
  const staged = stagedOf(tab.staged)
  const key = identity(tab)
  if (key && (tab.draft.trim() || staged || tab.receipt)) stash.drafts[key] = savedDraft(tab, previousViews?.drafts[key])
  removeTab(id)
}

/** projectDraft is the project's New session draft, if it has one. */
function projectDraft(cwd: string): Tab | undefined {
  return sessions.tabs.find((t) => isDraft(t) && !t.creationId && !t.sending && !t.pending && t.cwd === cwd)
}

// A second draft may have taken the project's slot while creation was pending.
// In that case keep the old ID as a storage key only, never as a new request ID.
function releaseCreation(tab: Tab) {
  // Include drafts still waiting for models.preview, before they get an ID.
  const occupied = sessions.tabs.some(t => t !== tab && isDraft(t) && !t.creationId && t.cwd === tab.cwd)
  if (occupied || stash.fresh[tab.cwd]) tab.creationReleased = true
  else tab.creationId = undefined
}

function ensureProjectDraft(cwd: string): Tab {
  const found = projectDraft(cwd)
  if (found) return found
  const saved = takeSaved(stash.fresh, cwd)
  sessions.tabs.push(makeTab({ cwd, draft: saved?.draft ?? '', staged: saved?.staged ?? {}, receipt: saved?.receipt }))
  return sessions.tabs[sessions.tabs.length - 1]
}

/**
 * newDraft views the project's New session: one draft per project, which
 * keeps its text, attachments and staged model until its first send.
 */
export function newDraft(cwd = workspace.cwd): Tab {
  const tab = ensureProjectDraft(cwd)
  activate(tab.id)
  if (tab.receipt && uncertain(tab.receipt)) void queryReceipt(tab)
  return getTab(tab.id)!
}

export interface OpenTarget {
  logicalId?: string
  /** A running session's handle. */
  session?: string
  /** A session file (history). */
  file?: string
  cwd?: string
}

/** openSession views a session, loading it when needed. */
export function openSession(target: OpenTarget, background = false): Tab | null {
  const existing = tabBySession(target.session ?? '') ?? (target.logicalId ? sessions.tabs.find(x => x.logicalId === target.logicalId) : tabByFile(target.file ?? ''))
  if (existing) {
    if (background) return existing
    activate(existing.id)
    if (existing.session && existing.phase !== 'ready' && existing.phase !== 'subscribing') void resubscribe(existing)
    return existing
  }
  if (!target.session && !identity(target)) return null
  const saved = takeSaved(stash.drafts, identity(target))
  sessions.tabs.push(
    makeTab({
      logicalId: target.logicalId,
      receipt: saved?.receipt,
      session: target.session ?? '',
      file: target.file ?? '',
      cwd: target.cwd ?? '',
      phase: 'opening',
      draft: saved?.draft ?? '',
      staged: saved?.staged ?? {},
    }),
  )
  const tab = sessions.tabs[sessions.tabs.length - 1]
  if (background) follow(tab)
  else activate(tab.id)
  if (tab.session) void resubscribe(tab)
  else void reopen(tab)
  return tab
}

/** wake reloads a parked view by its file. */
function wake(tab: Tab): void {
  if (!identity(tab)) return
  tab.phase = 'opening'
  if (isOpen()) void reopen(tab)
}

/** removeTab drops a view and its subscription (a running task keeps running). */
function removeTab(id: string): void {
  const i = sessions.tabs.findIndex((t) => t.id === id)
  if (i < 0) return
  const [tab] = sessions.tabs.splice(i, 1)
  runtime.delete(tab.id)
  const k = sessions.active.indexOf(id)
  if (k >= 0) sessions.active.splice(k, 1)
  if (tab.session && isOpen()) call(Methods.SessionUnsubscribe, { session: tab.session }).catch(() => {})
  if (sessions.activeId === id) {
    sessions.activeId = ''
    newDraft(tab.cwd || workspace.cwd)
  }
}

/**
 * retire drops the view of a session that no longer exists (never saved, or
 * its file is gone). Its unsent text moves to the project's New session,
 * which is viewed instead when the session was.
 */
function retire(tab: Tab): void {
  const text = [tab.pending, tab.draft].filter((x) => x.trim()).join('\n')
  const cwd = tab.cwd || workspace.cwd
  const wasActive = sessions.activeId === tab.id
  if (wasActive) sessions.activeId = ''
  removeTab(tab.id)
  if (text) {
    const d = ensureProjectDraft(cwd)
    d.draft = d.draft ? text + '\n' + d.draft : text
  }
  if (wasActive) newDraft(cwd)
}

/**
 * forgetSession drops every view of a deleted session and its saved draft.
 * Viewing it at the time shows the project's New session instead.
 */
export function forgetSession(target: { logicalId?: string; file?: string; session?: string }): void {
  if (identity(target)) delete stash.drafts[identity(target)]
  if (target.logicalId) for (const id of queuedIds(target.logicalId)) forgetQueued(id)
  for (const tab of [...sessions.tabs]) {
    if ((target.logicalId && tab.logicalId === target.logicalId) || (target.file && (tab.file === target.file || tab.snapshot?.meta.file === target.file)) || (target.session && tab.session === target.session)) removeTab(tab.id)
  }
}

// ---- background subscriptions ----

/** held: a view that must stay subscribed while it is in the background. */
function held(tab: Tab): boolean {
  if (tab.id === sessions.activeId || tab.sending || tab.pending || !identity(tab)) return true
  if (pendingOperations(tab).some(op => op.state === 'queued' || op.state === 'send_attempting')) return true
  const m = tabMeta(tab)
  if (m && (m.busy || m.compacting || m.working?.active || (m.dialogs?.length ?? 0) > 0)) return true
  const live = daemon.live.find((x) => x.session === tab.session)
  return live?.status === Statuses.Working || live?.status === Statuses.Waiting
}

function idleSince(tab: Tab): number {
  const r = rt(tab)
  return Math.max(r.leftAt, r.calmSince)
}

/** release unsubscribes a background view and parks it (see the top of this file). */
function release(tab: Tab, quiet = false): void {
  const r = rt(tab)
  const handle = tab.session
  r.subToken++
  r.openToken++
  r.buffer = []
  r.wasWorking = false
  r.wasWaiting = false
  r.calmSince = 0
  tab.session = ''
  tab.snapshot = null
  tab.firstEcho = undefined
  tab.phase = 'parked'
  if (handle && !quiet && isOpen()) call(Methods.SessionUnsubscribe, { session: handle }).catch(() => {})
}

let sweepTimer: ReturnType<typeof setTimeout> | undefined
let sweepQueued = false

function stopSweep(): void {
  clearTimeout(sweepTimer)
  sweepTimer = undefined
}

/**
 * sweep releases background views idle for IDLE_KEEP_MS, then the idle ones
 * seen longest ago while more than MAX_BACKGROUND stay loaded, and plans the
 * next check. Elapsed time is wall-clock time, so a hidden page (whose timers
 * the browser slows down) is judged right when it checks again.
 */
export function sweep(now = Date.now()): void {
  stopSweep()
  if (!isOpen()) return
  const loaded = () => sessions.tabs.filter((t) => t.id !== sessions.activeId && t.session && t.phase === 'ready')
  for (const t of loaded()) if (!rt(t).leftAt) rt(t).leftAt = now
  for (const t of loaded()) if (!held(t) && now - idleSince(t) >= IDLE_KEEP_MS) release(t)
  let background = loaded()
  if (background.length > MAX_BACKGROUND) {
    const idle = background.filter((t) => !held(t)).sort((a, b) => rt(a).leftAt - rt(b).leftAt)
    for (const t of idle) {
      if (background.length <= MAX_BACKGROUND) break
      release(t)
      background = background.filter((x) => x.id !== t.id)
    }
  }
  let next = Infinity
  for (const t of loaded()) if (!held(t)) next = Math.min(next, idleSince(t) + IDLE_KEEP_MS)
  if (next < Infinity) sweepTimer = setTimeout(() => sweep(), Math.max(0, next - now) + 50)
}

/** queueSweep checks after the current change settles (once per tick). */
function queueSweep(): void {
  if (sweepQueued) return
  sweepQueued = true
  queueMicrotask(() => {
    sweepQueued = false
    sweep()
  })
}

export function setDraft(id: string, text: string): void {
  const tab = getTab(id)
  if (tab) tab.draft = text
}

export function setStaged(id: string, staged: Staged): void {
  const tab = getTab(id)
  if (tab) tab.staged = { ...tab.staged, ...staged }
}

// ---- subscribe / open ----

/** subscribeTab loads the snapshot of the tab's handle; it throws on failure. */
async function subscribeTab(tab: Tab): Promise<void> {
  const handle = tab.session
  const gen = connection.generation
  const r = rt(tab)
  const token = ++r.subToken
  r.buffer = []
  tab.phase = 'subscribing'
  try {
    await loadSubscription(tab, handle, gen, token)
  } catch (e) {
    if (gen !== connection.generation || token !== r.subToken || tab.session !== handle) return
    r.buffer = []
    tab.phase = 'sync-failed'
    throw e
  }
}

async function loadSubscription(tab: Tab, handle: string, gen: number, token: number) {
  const r = rt(tab)
  const raw = await call(Methods.SessionSubscribe, { session: handle, maxBytes: HISTORY_BYTES, lazyToolDetails: true })
  const cur = getTab(tab.id)
  if (gen !== connection.generation) return
  if (!cur || r.subToken !== token || cur.session !== handle) {
    // Released, removed or rebound meanwhile: nobody shows this handle now.
    if (!tabBySession(handle) && isOpen()) call(Methods.SessionUnsubscribe, { session: handle }).catch(() => {})
    return
  }
  if (raw?.meta?.session && raw.meta.session !== handle) throw new MoguError(LocalCodes.BadReply, 'snapshot handle mismatch', { local: true })
  if (cur.logicalId && raw?.meta?.logicalId !== cur.logicalId) throw new MoguError(LocalCodes.BadReply, 'snapshot logical identity mismatch', { local: true })
  let snap = normalizeSnapshot(raw)
  const buffered = r.buffer.sort((a, b) => a.revision - b.revision)
  r.buffer = []
  for (const p of buffered) {
    if (p.revision <= snap.revision) continue
    const res = applyPatch(snap, p)
    if (!res.ok) throw new Error(t('Snapshot revision gap', '快照版本不连续'))
    snap = res.snapshot
  }
  r.primed = true
  setSnapshot(cur, snap)
  cur.phase = 'ready'
  if (routed() && cur.logicalId) {
    const ids = new Set(queuedIds(cur.logicalId))
    for (const op of cur.operations?.values() ?? []) {
      if (op.state === 'queued' && !matchesSession(op, cur.logicalId)) ids.add(op.operationId)
    }
    for (const id of ids) void queryReceipt(cur, id)
  }
  queueSweep()
}

/** resubscribe subscribes and handles failures (lost handle, offline). */
export async function resubscribe(tab: Tab): Promise<void> {
  if (!tab.session) return
  const handle = tab.session
  try {
    await subscribeTab(tab)
  } catch (e) {
    const cur = getTab(tab.id)
    if (!cur || cur.session !== handle) return
    if (errorCode(e) === Codes.NotFound) return lost(cur)
    if (errorCode(e) === Codes.Unknown || errorCode(e) === LocalCodes.NotConnected) return // retried on reconnect
    toast('error', t('Loading the session failed: ', '加载会话失败：') + errorMessage(e))
  }
}

async function reopen(tab: Tab): Promise<void> {
  if (!identity(tab) || !isOpen()) return
  const key = identity(tab)
  const file = tab.file
  const r = rt(tab)
  const token = ++r.openToken
  tab.phase = 'opening'
  tab.session = ''
  try {
    const v = await call(Methods.SessionOpen, tab.logicalId ? { logicalId: tab.logicalId } : { file })
    if (tab.logicalId && v.session.logicalId !== tab.logicalId) throw new Error('logical identity mismatch')
    const cur = getTab(tab.id)
    if (!cur || r.openToken !== token || identity(cur) !== key || cur.session) return
    const handle = v.session.session
    const other = tabBySession(handle)
    if (other && other.id !== cur.id) {
      // Another view already shows it: keep one view per session.
      const wasActive = sessions.activeId === cur.id
      if (wasActive) sessions.activeId = ''
      if (!other.draft && cur.draft) other.draft = cur.draft
      removeTab(cur.id)
      if (wasActive) activate(other.id)
      return
    }
    cur.session = handle
    cur.logicalId = v.session.logicalId || cur.logicalId
    cur.file = v.session.file || ''
    if (v.session.cwd) cur.cwd = v.session.cwd
    await resubscribe(cur)
  } catch (e) {
    const cur = getTab(tab.id)
    if (!cur || r.openToken !== token) return
    if (errorCode(e) === Codes.NotFound) {
      toast('warning', t('Session file no longer exists · ', '会话文件已不存在 · ') + errorMessage(e))
      if (cur.logicalId) { cur.phase = 'parked'; return } // preserve input; never substitute a different native file
      delete stash.drafts[cur.file]
      retire(cur)
      return
    }
    if (errorCode(e) === Codes.Unknown || errorCode(e) === LocalCodes.NotConnected) return // reopened on reconnect
    toast('error', t('Opening the session failed: ', '打开会话失败：') + errorMessage(e))
  }
}

/**
 * lost: the daemon no longer knows the handle. A saved session is reopened
 * by file (or parked when not viewed); one that was never saved is gone, and
 * its unsent text moves to the project's New session.
 */
function lost(tab: Tab, quiet = false): void {
  if (identity(tab)) {
    if (sessions.activeId === tab.id) {
      tab.session = ''
      rt(tab).subToken++
      void reopen(tab)
    } else release(tab, true)
    return
  }
  tab.sending = false
  retire(tab)
  if (!quiet) {
    toast('warning', t('The session no longer runs on the daemon and was never saved; its unsent text is in New session', '会话已不在 daemon 上运行且尚未保存；未发送的文字已移到新会话'))
  }
}

function setSnapshot(tab: Tab, snap: Snapshot, fullMeta = true): void {
  tab.snapshot = markRaw(snap)
  if (tab.firstEcho && (snap.itemBase || snap.items.some(it => it.role === 'user'))) tab.firstEcho = undefined
  const m = snap.meta
  if (m?.logicalId) {
    tab.logicalId = m.logicalId
    if (fullMeta) {
      const rows = (m.pendingOperations ?? []).filter(op => matchesSession(op, m.logicalId!))
      tab.pendingIds = new Set(rows.map(op => op.operationId))
      for (const op of rows) mergeOperation(tab, op, false)
      if (tab.receipt && !tab.pendingIds.has(tab.receipt.operationId) && rt(tab).submittingId !== tab.receipt.operationId) tab.receipt = undefined
    }
    // Migrate a legacy draft only after a negotiated snapshot authenticates
    // this exact Pi file as the logical view, never via an empty-file alias.
    if (m.file && !tab.draft && !tab.pending && !tab.staged.routeId && !tab.receipt) {
      const old = takeSaved(stash.drafts, m.file)
      if (old) { tab.draft = old.draft; tab.staged = old.staged || {} }
    }
  }
  if (m?.logicalId) tab.file = m.file || ''
  else if (m?.file) tab.file = m.file
  if (m?.cwd) tab.cwd = m.cwd
  const r = rt(tab)
  const working = !!m?.working?.active
  const waiting = (m?.dialogs?.length ?? 0) > 0
  // Viewed elsewhere: it finished, or began to wait for an answer.
  if (!r.primed && sessions.activeId !== tab.id && ((r.wasWorking && !working) || (!r.wasWaiting && waiting))) tab.unread = true
  r.primed = false
  r.wasWorking = working
  r.wasWaiting = waiting
  const calm = !working && !waiting && !m?.busy && !m?.compacting
  if (!calm) r.calmSince = 0
  else if (!r.calmSince) {
    r.calmSince = Date.now()
    queueSweep()
  }
  if (!routed() && tab.pending && r.pendingFrom >= 0 && snap.items.some((it, i) => i + (snap.itemBase ?? 0) >= r.pendingFrom && it.role === 'user')) {
    tab.pending = ''
    r.pendingFrom = -1
    r.delivered = true
  }
}

// ---- patches ----

function onPatch(p: Patch): void {
  const tab = tabBySession(p?.session)
  if (!tab) return
  if (tab.phase === 'subscribing') {
    const r = rt(tab)
    if (r.buffer.length < 128) r.buffer.push(p)
    else {
      r.buffer = []
      r.subToken++
      tab.phase = 'sync-failed'
    }
    return
  }
  if (tab.phase !== 'ready' || !tab.snapshot) return
  const res = applyPatch(tab.snapshot, p)
  if (!res.ok) {
    void resubscribe(tab)
    return
  }
  setSnapshot(tab, res.snapshot, !!p.meta)
}

// ---- sending ----

function restoreDraft(tab: Tab, text: string): void {
  tab.pending = ''
  tab.sending = false
  // Already in the transcript: restoring it would invite sending it twice.
  if (rt(tab).delivered) return
  tab.draft = tab.draft ? text + '\n' + tab.draft : text
}

function sendFailed(tab: Tab, text: string, e: unknown, what: 'send' | 'create'): void {
  restoreDraft(tab, text)
  if (rt(tab).delivered) {
    toast('warning', t('The message is in the session, but its reply was lost · ', '消息已进入会话，但未收到确认 · ') + errorMessage(e))
    return
  }
  const [en, zh] = what === 'create' ? ['Creating the session', '新建会话'] : ['Send', '发送']
  if (errorCode(e) === Codes.Unknown) {
    toast('error', t(`${en} result unknown; not retried. Draft restored, check before sending again · `, `${zh}结果未知，未自动重发；草稿已恢复，请确认后再发送 · `) + errorMessage(e))
  } else {
    toast('error', t(`${en} failed (${errorCode(e)}): `, `${zh}失败（${errorCode(e)}）：`) + errorMessage(e) + t(' · draft restored', ' · 草稿已恢复'))
  }
}

/**
 * send sends the text as a prompt. A draft becomes a session first
 * (session.new → session.subscribe → session.prompt, strictly in order).
 * While the session is busy the message steers the run unless
 * \`behavior\` says otherwise. Returns false when nothing was sent.
 */
export async function send(id: string, text: string, opts: SendOptions = {}): Promise<boolean> {
  const tab = getTab(id)
  if (!tab) return false
  const images = opts.images?.length ? opts.images : undefined
  if (!text.trim() && !images) return false
  if (!isOpen()) {
    toast('warning', t('Not connected to the daemon · not sent', '未连接 daemon · 未发送'))
    return false
  }
  if (tab.sending) {
    toast('warning', t('The previous message is still being sent', '上一条消息仍在发送'))
    return false
  }
  if (!tab.session && tab.creationId && !tab.creationReleased && !tab.receipt) {
    toast('warning', t('Start a separate blank session for a new request', '请另建空白会话以提交新请求'))
    return false
  }
  if (!tab.session && identity(tab)) {
    toast('warning', t('Opening the session, please wait', '正在打开会话，请稍候'))
    return false
  }
  if (tab.session && tab.phase !== 'ready') {
    toast('warning', t('Syncing the session, please wait', '正在同步会话，请稍候'))
    return false
  }
  const meta = tabMeta(tab)
  if (meta?.readOnly) {
    const owner = oneLine(meta.owner)
    toast('warning', owner ? t(`Read-only: ${owner} is writing this session; cannot send`, `只读：会话正被 ${owner} 写入，不能发送`) : t('Read-only; cannot send', '只读，不能发送'))
    return false
  }
  if (routed() && tab.receipt && uncertain(tab.receipt)) {
    if (!tab.logicalId || !tab.session) {
      tab.sending = true
      try { await queryReceipt(tab, tab.receipt.operationId) } finally { tab.sending = false }
      return false // never chain a send to creation recovery
    }
    void queryReceipt(tab, tab.receipt.operationId) // independent of the new submit
  }
  tab.sending = true
  tab.pending = text
  tab.draft = ''
  rt(tab).pendingFrom = tab.session ? transcriptEnd(tab.snapshot) : -1
  rt(tab).delivered = false
  if (routed()) {
    if (!tab.firstEcho && !meta?.busy && !transcriptEnd(tab.snapshot)) tab.firstEcho = { operationId: '', text, images }
    return routedSend(tab, text, images, opts.behavior, opts.onSubmit)
  }
  if (tab.staged.routeId || tab.snapshot?.meta.selectedRoute) { sendFailed(tab, text, new Error(t('Route unavailable', '路由不可用')), 'send'); return false }
  if (!tab.session) return create(tab, text, images)
  const handle = tab.session
  const behavior = opts.behavior ?? (isBusy(tab) ? 'steer' : undefined)
  try {
    if (tab.staged.modelId) {
      await call(Methods.SessionSetModel, { session: handle, provider: tab.staged.provider ?? '', id: tab.staged.modelId })
      tab.staged = { ...tab.staged, provider: undefined, modelId: undefined }
    }
    if (tab.staged.thinking) {
      await call(Methods.SessionSetThinking, { session: handle, level: tab.staged.thinking })
      tab.staged = { ...tab.staged, thinking: undefined }
    }
    await call(Methods.SessionPrompt, { session: handle, text, images, behavior })
    const cur = getTab(id)
    if (cur) {
      cur.sending = false
      cur.pending = ''
    }
    return true
  } catch (e) {
    const cur = getTab(id)
    if (!cur) return false
    sendFailed(cur, text, e, 'send')
    if (errorCode(e) === Codes.NotFound && cur.session === handle) lost(cur, true)
    return false
  }
}

// Keep the same local tab (including edits and attachments). Reopen by ID
// with a new subscription so no source history or dialog crosses the boundary.
function followSubmission(tab: Tab, op: OperationStatus) {
  const target = op.targetLogicalId
  if (!target || !nativeHandoff() || !ownsSubmission(op)) return
  const r = rt(tab)
  const rollback = unsent(op) && r.provisional === op.operationId
  const delivered = op.state === 'failed' && (op.reason === 'turn_failed' || op.reason === 'interrupted')
  if (!rollback && !delivered && !['send_attempting', 'accepted', 'completed', 'unknown'].includes(op.state)) return
  // Codex can ask for approval before acknowledging the first message.
  // A definite refusal at that point returns this tab to the source.
  if (op.state === 'send_attempting' && tab.logicalId === op.logicalId) r.provisional = op.operationId
  if (r.provisional === op.operationId && op.state !== 'send_attempting') r.provisional = undefined
  const destination = rollback ? op.logicalId : target
  if (tab.logicalId === destination) return
  // A receipt can be nested in a snapshot. Finish installing that snapshot
  // before detaching its handle, and ignore any superseded receipt.
  queueMicrotask(() => {
    if (getTab(tab.id) !== tab || tab.operations?.get(op.operationId)?.state !== op.state ||
        !tab.logicalId || !matchesSession(op, tab.logicalId) || tab.logicalId === destination) return
    const other = sessions.tabs.find(t => t.logicalId === destination)
    if (other) {
      // A reload may have seeded the new live handle before the receipt.
      if (other.id === sessions.activeId || other.draft || other.sending) {
        if (tab.id === sessions.activeId) activate(other.id)
        return
      }
      removeTab(other.id)
    }
    release(tab)
    tab.logicalId = destination
    tab.file = ''
    tab.listTitle = undefined
    tab.unread = false
    // Keep receipt IDs of this author's waiting messages until the daemon
    // either moves them or confirms cancellation. Do not show them as pending
    // on the new handle until its own snapshot or event confirms membership.
    const waiting = [...tab.operations?.values() ?? []].filter(o => o.state === 'queued' && ownsSubmission(o))
    tab.operations = new Map(waiting.map(o => [o.operationId, o]))
    tab.operations.set(op.operationId, op)
    tab.receipt = terminal(op) ? undefined : op
    tab.pendingIds = new Set(tab.receipt ? [op.operationId] : [])
    tab.missingReceipts = undefined
    persist()
    wake(tab)
  })
}

// Keep a per-ID high-water mark even after a terminal receipt leaves the UI:
// a slower RPC response may arrive after the subscription event.
function mergeOperation(tab: Tab, op: OperationStatus, updateMembership = true) {
  if (tab.logicalId && !matchesSession(op, tab.logicalId)) {
    restoreFollower(tab, op)
    return
  }
  if (op.targetLogicalId && tab.logicalId !== op.targetLogicalId && !ownsSubmission(op)) {
    tab.pendingIds?.delete(op.operationId)
    return
  }
  tab.missingReceipts?.delete(op.operationId)
  const known = tab.operations ??= new Map()
  const own = tab.receipt?.operationId === op.operationId
  // A local placeholder precedes registration; queued is a valid first reply.
  const seen = known.get(op.operationId)
  const previous = seen ?? (own && (tab.receipt?.state !== 'send_attempting' || tab.receipt.seq) ? tab.receipt : undefined)
  const newer = advances(previous, op)
  const current = newer ? op : previous!
  if (tab.firstEcho?.operationId === op.operationId && (terminal(current) || current.state === 'queued' || current.state === 'unknown')) tab.firstEcho = undefined
  if (terminal(current)) tab.pendingIds?.delete(op.operationId)
  // A duplicate event is not evidence for re-adding an ID omitted by a snapshot.
  else if (newer && updateMembership && (!seen || seen.state !== op.state || (op.seq && seen.seq !== op.seq) || seen.reason !== op.reason)) {
    (tab.pendingIds ??= new Set()).add(op.operationId)
  }
  if (!newer) return previous
  if (!op.seq && previous?.seq) op = {...op, seq:previous.seq}
  known.set(op.operationId, op)
  if (own) tab.receipt = terminal(op) ? undefined : op
  followSubmission(tab, op)
  resolveQueued(tab, op)
  if (op.state === 'failed') toast('warning', failureMessage(op.reason))
  return op
}

function failureMessage(reason?: string) {
  switch (reason) {
    case 'interrupted': return t('Turn interrupted (input delivered, not retried)', '轮次被中断（输入已送达，未重发）')
    case 'turn_failed': return t('Turn failed (input delivered, not retried)', '轮次失败（输入已送达，未重发）')
    case 'handoff_credential_material':
      return t('Required history may contain sensitive data. Nothing was sent. Switch back to continue or start a new session on the target backend.', '必要历史可能含敏感信息，未发送。可切回原后端继续，或在目标后端新建会话。')
    case 'handoff_budget':
      return t('Required history exceeds the handoff limit. Choose a model with more room or start a new session.', '必要历史超出交接容量，请选择上下文更大的模型或新建会话。')
    case 'handoff_model_window_unconfirmed':
      return t('Cannot verify the target model’s context size. Check the model settings.', '无法确认目标模型的上下文大小，请检查模型配置。')
    case 'handoff_model_unconfirmed': case 'handoff_model_text_input_unconfirmed':
      return t('Cannot verify the target model. Reopen the model menu to check available models.', '无法确认目标模型可用，请重新打开模型面板检查。')
    case 'unsupported_images':
      return t('Choose a model that accepts images or remove the attachments.', '请选择支持图片的模型，或移除图片附件。')
    case 'handoff_image_readback_unsupported':
      return t('The target cannot verify image attachments during handoff. Send text first.', '交接时无法核验图片附件，请先发送纯文字。')
    case 'handoff_unextractable_text':
      return t('Required history has no usable text. Switch back or start a new session with the necessary context.', '必要历史中有无法提取的文字。可切回原后端，或新建会话补充上下文。')
    case 'source_tail_unverified':
      return t('The source history may have changed. Check its latest messages before sending again.', '原会话末尾可能有变化，请核对最新消息后再发送。')
    case 'target_unverified':
      return t('Cannot confirm the target session is ready. Switch back or start a new session on the target backend.', '无法确认目标会话已就绪。可切回原后端，或在目标后端新建会话。')
    case 'handoff_unverified':
      return t('Cannot verify the handoff. Reopen the source session and check its history.', '交接准备未通过核验，请重新打开原会话并检查历史。')
    default: return t('Operation failed: ', '操作失败：') + routeLabel(reason)
  }
}

export function pendingOperations(tab: Tab) {
  const pending = new Map<string, OperationStatus>()
  for (const id of tab.pendingIds ?? []) {
    const op = tab.operations?.get(id)
    if (op) pending.set(id, op)
  }
  if (tab.receipt && (!tab.logicalId || (tab.sending && rt(tab).submittingId === tab.receipt.operationId)) && !terminal(tab.receipt)) pending.set(tab.receipt.operationId,tab.receipt)
  return [...pending.values()]
}

// Only the explicitly confirmed ID on the same connection may be acknowledged.
// No send, queue resume or creation is chained to this administrative receipt.
export async function acknowledgeReceipt(tab: Tab, id: string, generation: number) {
  const match = () => generation === connection.generation && getTab(tab.id) === tab && routed() && isOpen()
  if (!match() || (tab.receipt?.operationId === id && tab.receipt.state === 'acknowledged')) return
  const op = pendingOperations(tab).find(o => o?.operationId === id && canAcknowledge(o))
  if (!op || (tab.logicalId && !matchesSession(op, tab.logicalId))) return
  try {
    const result = await call(Methods.OperationsAcknowledge, { operationId:id })
    if (!match() || result.operationId !== id || result.logicalId !== op.logicalId || result.state !== 'acknowledged') return
    if (mergeOperation(tab, result)?.state !== 'acknowledged') return
    persist()
    toast('info', t('Waiting ended; you can send once native history is verified', '已结束等待；原生历史通过核验后即可继续发送'))
  } catch (e) { if (match()) toast('warning', routeLabel(errorMessage(e))) }
}

export async function queryReceipt(tab: Tab, id = tab.receipt?.operationId) {
  const gen = connection.generation
  if (!id || !routed()) return
  const before = tab.operations?.get(id)
  const match = () => gen === connection.generation && getTab(tab.id) === tab
  try {
    const op = await call(Methods.OperationsGet, { operationId: id })
    if (!match() || op.operationId !== id) return
    const latest = mergeOperation(tab, op, false) // a lookup settles a body; it is not a pending list
    if (tab.creationId === id && !tab.logicalId && (latest?.state === 'not_written' || latest?.state === 'discarded_empty')) {
      releaseCreation(tab)
    }
    if (latest?.state === 'bound' && !tab.logicalId && latest.logicalId) {
      tab.creationId = undefined
      tab.logicalId = latest.logicalId
      follow(tab)
      await reopen(tab) // query/reopen only; never continue the interrupted send
    }
    persist()
  } catch (e) {
    if (!match()) return
    if (errorCode(e) === Codes.NotFound) {
      // A read may finish before the in-flight submit even registers.
      if (rt(tab).submittingId === id || before !== tab.operations?.get(id)) return
      if (tab.receipt?.operationId === id) tab.receipt = undefined
      tab.pendingIds?.delete(id)
      // A lookup miss proves neither delivery nor rejection. Retain the
      // author's copy separately until a receipt or explicit retrieval.
      if (tab.logicalId && queuedIds(tab.logicalId).includes(id)) {
        (tab.missingReceipts ??= new Set()).add(id)
      }
      persist()
    } else toast('warning', t('Receipt unavailable: ', '回执不可用：') + routeLabel(errorMessage(e)))
  }
}

// Only a definite admission error on this RPC proves the new body was not written.
// In particular a lookup miss, opaque backend error, or lost reply does not.
function admissionRefusal(e: MoguError, submit: boolean) {
  if (e.local) return e.code === LocalCodes.NotConnected
  if ([Codes.BadRequest, Codes.ReadOnly, Codes.UnknownMethod].some(code => code === e.code)) return true
  const knownReason = ['reconciliation_required','selection_conflict','queue_limit','unsupported_images',
    'unsupported_intent','active_route_mismatch','unsupported_thinking','settings_pending','handoff_required',
    'route_unavailable','model_catalog_timeout','model_catalog_unavailable'].includes(e.reason)
  if (!submit) return e.code === Codes.NotFound || knownReason // unchanged session.new recovery
  if (e.code === Codes.Conflict || e.code === Codes.Busy) return true
  if (e.code === Codes.NotFound) return ['no such session','session closed','unknown session','record not found'].includes(e.message)
  if (e.code === Codes.Backend) return ['unknown backend instance','backend unavailable for execution'].includes(e.message)
  return e.code === Codes.Unavailable && (knownReason || [
    'binding_closing','unlocated_cwd','identity_pending','binding_changed','logical_session_required',
    'history_unavailable','history_checkpoint_unverified','negotiation_required','not_legacy_pi','unverified_identity','cwd_changed',
  ].includes(e.reason))
}

async function routedSend(tab: Tab, text: string, images?: Image[], behavior?: Behavior, onSubmit?: () => void): Promise<boolean> {
  const gen = connection.generation
  const check = () => {
    if (!getTab(tab.id) || gen !== connection.generation || !isOpen()) throw new Error('connection changed')
  }
  let attempting = false
  let submitted = ''
  try {
    if (!tab.session) {
      const cwd = tab.cwd || workspace.cwd || daemon.info?.defaultCwd || ''
      const staged = { ...tab.staged }
      const catalog = await call(Methods.ModelsPreview, { cwd })
      check()
      const route = initialRoute(catalog, { staged })
      if (!route) throw new Error(t('Choose an available backend and model first', '请先选择可用的后端和模型'))
      if (images?.length && !route.images) throw new Error(t('This route cannot accept images', '该路由不支持图片'))
      const creationId = newOperationId()
      tab.creationReleased = false
      tab.creationId = creationId
      tab.receipt = { operationId: creationId, logicalId: '', state: 'creating', routeId: route.routeId }
      persist()
      attempting = true
      const { session: info } = await call(Methods.SessionNew, { cwd, creationId, routeId: route.routeId, thinking: staged.thinking || preferredThinking(route) || undefined })
      check()
      if (!info.logicalId || !info.session) throw new Error('missing creation identity')
      tab.logicalId = info.logicalId
      tab.file = info.file || ''
      tab.session = info.session
      tab.staged = {}
      tab.creationId = undefined
      tab.receipt = undefined
      attempting = false
      follow(tab)
      await subscribeTab(tab)
      check()
      if (tab.snapshot?.meta.selectedRoute !== route.routeId || (info.selectionVersion ?? 0) !== (tab.snapshot.meta.selectionVersion ?? 0)) throw new Error(t('Selection changed before the first send', '首发前选择已改变'))
    }
    let m = tab.snapshot?.meta
    let { routeId, thinking } = nextRoute(tab)
    // For imported sessions, authenticate the native route at send time.
    // Older daemons require a shared selection before the first submit.
    if (m && !routeId && m.logicalId && m.logicalId === tab.logicalId && m.model?.id && !behavior) {
      const session = tab.session
      const epoch = m.bindingEpoch
      const version = m.selectionVersion ?? 0
      const { routes } = await call(Methods.SessionModels, { session })
      check()
      const route = historyRoute(m, routes)
      const now = tab.snapshot?.meta
      if (!route || (images?.length && !route.images) || !now || tab.phase !== 'ready' || tab.session !== session ||
          now.logicalId !== m.logicalId || now.bindingEpoch !== m.bindingEpoch || now.thinking !== m.thinking ||
          historyRoute(now, routes)?.routeId !== route.routeId || (now.selectionVersion ?? 0) !== version) {
        throw new Error(t('Select an available model before sending', '请先选择可用模型再发送'))
      }
      routeId = route.routeId
      thinking = m.thinking
      if (!nativeHandoff()) {
        const result = await call(Methods.SessionSelectRoute, { session, routeId, thinking, expectedSelectionVersion: version })
        check()
        m = tab.snapshot?.meta
        if (tab.session !== session || m?.selectedRoute !== routeId || m.bindingEpoch !== epoch || m.selectionVersion !== result.selectionVersion) {
          throw new Error(t('Selection changed before sending', '发送前选择已改变'))
        }
      }
    }
    if (!routeId || !m?.logicalId || m.logicalId !== tab.logicalId || tab.phase !== 'ready') throw new Error(t('Choose a route before sending', '发送前请选择路由'))
    const operationId = newOperationId()
    const intent = behavior === 'steer' ? 'steer' : behavior === 'followUp' ? 'followUp' : 'next'
    tab.receipt = { operationId, logicalId: m.logicalId, routeId, state: 'send_attempting' }
    submitted = operationId
    rt(tab).submittingId = operationId
    if (tab.firstEcho?.operationId === '') tab.firstEcho.operationId = operationId
    keepQueued(tab.receipt, text, images)
    tab.pending = ''
    onSubmit?.()
    persist()
    attempting = true
    const membership = tab.pendingIds
    const speed = intent === 'next' && tab.speed?.routeId === routeId ? tab.speed.level : undefined
    const local = nativeHandoff() ? { localRoute: true, thinking: thinking ?? '' } : {}
    const op = await call(Methods.SessionSubmit, { speed, operationId, routeId, ...local, expectedSelectionVersion: m.selectionVersion ?? 0, session: tab.session, intent, text, images })
    check()
    if (op.logicalId !== m.logicalId || op.operationId !== operationId) throw new Error('receipt identity mismatch')
    attempting = false
    const latest = mergeOperation(tab, op, membership === tab.pendingIds)
    if (latest?.state === 'queued') {
      toast('info', t('Queued for the next turn', '已排入下轮队列'))
      void queryReceipt(tab, operationId)
    } else if (latest && uncertain(latest)) toast('warning', t('Outcome unconfirmed · not retried', '结果未确认 · 未重发'))
    tab.pending = ''
    tab.sending = false
    persist()
    return !!latest && ['accepted','completed','settled','queued'].includes(latest.state)
  } catch (e) {
    if (getTab(tab.id)) {
      if (tab.firstEcho?.operationId === submitted) tab.firstEcho = undefined
      const rejected = attempting && e instanceof MoguError && admissionRefusal(e, !!submitted)
      if (rejected && (!submitted || !tab.operations?.has(submitted))) {
        tab.receipt = undefined
        if (!submitted) releaseCreation(tab)
        if (submitted) resolveQueued(tab, {operationId: submitted, logicalId: tab.logicalId!, state:'interrupted_unsent'})
        else restoreDraft(tab, text)
        tab.sending = false
        toast('warning', e.reason === 'reconciliation_required'
          ? t('Write blocked: an outcome is unconfirmed or native history has not been verified · draft restored', '写入被阻止：存在结果未确认的操作或原生历史尾部尚未核验 · 草稿已恢复')
          : t('Not submitted · draft restored: ', '未提交 · 草稿已恢复：') + (e.reason === 'unsupported_images' ? failureMessage(e.reason) : routeLabel(errorMessage(e))))
      } else if (submitted) {
        tab.pending = ''
        tab.sending = false
        if (e instanceof MoguError && !e.local && e.code !== Codes.Unknown && tab.receipt?.operationId === submitted) void queryReceipt(tab,submitted)
        if (!tab.operations?.get(submitted) || uncertain(tab.operations.get(submitted)!))
          toast('warning', t('Submit reply unavailable · input held for receipt check, not retried', '未收到提交应答 · 输入待核对回执，未重发'))
      } else sendFailed(tab, text, e, 'send')
      persist()
    }
    return false
  } finally {
    if (submitted && getTab(tab.id) === tab && rt(tab).submittingId === submitted) rt(tab).submittingId = undefined
  }
}

async function create(tab: Tab, text: string, images: Image[] | undefined): Promise<boolean> {
  const id = tab.id
  const cwd = tab.cwd || workspace.cwd || daemon.info?.defaultCwd || ''
  let info: SessionInfo
  try {
    const v = await call(Methods.SessionNew, {
      cwd,
      provider: tab.staged.provider || undefined,
      modelId: tab.staged.modelId || undefined,
      thinking: tab.staged.thinking || undefined,
    })
    info = v.session
  } catch (e) {
    const cur = getTab(id)
    if (cur) sendFailed(cur, text, e, 'create')
    return false
  }
  const cur = getTab(id)
  if (!cur || cur.session) {
    // The draft went away meanwhile (another daemon chosen): nobody will use
    // the new, never-subscribed session; the daemon reclaims it when idle.
    return false
  }
  cur.session = info.session
  cur.staged = {}
  if (info.cwd) cur.cwd = info.cwd
  follow(cur)
  try {
    await subscribeTab(cur)
    if (getTab(id)?.session !== info.session) return false
    rt(cur).pendingFrom = transcriptEnd(cur.snapshot)
    await call(Methods.SessionPrompt, { session: info.session, text, images })
    const done = getTab(id)
    if (done) {
      done.sending = false
      done.pending = ''
    }
    return true
  } catch (e) {
    const failed = getTab(id)
    if (!failed) return false
    sendFailed(failed, text, e, 'send')
    if (errorCode(e) === Codes.NotFound && failed.session === info.session) lost(failed, true)
    return false
  }
}

/** Stop the run shown at invocation; never retry against a newer binding. */
async function stopRun(id: string, forceClose: boolean): Promise<void> {
  const tab = getTab(id)
  if (!tab?.session) return
  const routes = routed()
  const epoch = routes ? tab.snapshot?.meta.bindingEpoch : undefined
  const ref = { session: tab.session, ...(epoch !== undefined && { bindingEpoch: epoch }) }
  try {
    if (forceClose) {
      await call(Methods.SessionClose, { ...ref, force: true })
    } else {
      const accepted = routes ? pendingOperations(tab).filter(op => op.state === 'accepted') : []
      const op = accepted.length === 1 ? accepted[0] : undefined
      await call(Methods.SessionAbort, { ...ref, ...(op?.operationId && !uncertain(op) && { operation: op.operationId }) })
    }
  } catch (e) {
    if (e instanceof MoguError && e.code === Codes.Unavailable && (e.reason === 'stale_binding' || e.reason === 'stale_operation')) {
      toast('info', t('The run changed; nothing was stopped.', '运行已变化，未停止任何内容。'))
      return
    }
    toast('error', (forceClose ? t('Close failed: ', '关闭失败：') : t('Abort failed: ', '中止失败：')) + errorMessage(e))
  }
}

export const abort = (id: string) => stopRun(id, false)
// Explicit destructive action; ordinary Active-list close only unsubscribes.
export const forceCloseSession = (id: string) => stopRun(id, true)

// ---- persistence ----

/** A draft kept for a session not loaded now, or for a project's New session. */
interface SavedDraft {
  owner?: string
  receipt?: OperationStatus
  draft: string
  staged?: Staged
  at: number
}

/**
 * Saved per daemon (key "views"): the unsent drafts of sessions by file and
 * of projects by directory. `active` is always written empty now (older
 * pages saved the viewed session there; it is no longer restored). Version 1
 * ("tabs", a list of open tabs) is migrated once.
 */
interface SavedViews {
  creations?: {cwd: string; id: string; released?: boolean; data: SavedDraft}[]
  logicalTabs?: { logicalId: string; cwd: string; file?: string }[]
  viewed?: string
  v: 2
  daemon: { pid: number; startedAt: number } | null
  active: { file: string; session: string; cwd: string } | null
  drafts: Record<string, SavedDraft>
  fresh: Record<string, SavedDraft>
}
interface SavedTabV1 {
  session: string
  file: string
  cwd: string
  draft: string
  staged?: Staged
}

/** Drafts kept on disk beyond the ones in loaded views. */
export const MAX_SAVED_DRAFTS = 100

/** Saved drafts of sessions not loaded (by file) and of New sessions (by directory). */
const stash = { drafts: {} as Record<string, SavedDraft>, fresh: {} as Record<string, SavedDraft> }

function takeSaved(map: Record<string, SavedDraft>, key: string): SavedDraft | undefined {
  const v = map[key]
  delete map[key]
  return v
}

const str = (v: unknown) => (typeof v === 'string' ? v : '')

function stagedOf(v: unknown): Staged | undefined {
  if (!v || typeof v !== 'object') return undefined
  const o = v as Record<string, unknown>
  const st: Staged = {}
  if (typeof o.routeId === 'string' && o.routeId) st.routeId = o.routeId
  if (typeof o.provider === 'string' && o.provider) st.provider = o.provider
  if (typeof o.modelId === 'string' && o.modelId) st.modelId = o.modelId
  if (typeof o.thinking === 'string' && o.thinking) st.thinking = o.thinking
  return Object.keys(st).length ? st : undefined
}

function draftsOf(v: unknown): Record<string, SavedDraft> {
  const out: Record<string, SavedDraft> = {}
  if (!v || typeof v !== 'object') return out
  for (const [k, d] of Object.entries(v as Record<string, unknown>)) {
    if (!d || typeof d !== 'object') continue
    const o = d as Record<string, unknown>
    const draft = str(o.draft)
    const mine = !o.owner || o.owner === routeOwner
    const staged = mine ? stagedOf(o.staged) : undefined
    const r = o.receipt as OperationStatus | undefined
    const receipt = mine && r && typeof r.operationId === 'string' && typeof r.state === 'string' && !terminal(r) ? r : undefined
    if (!draft.trim() && !staged && !receipt) continue
    out[k] = { draft, staged, receipt, owner: str(o.owner) || undefined, at: typeof o.at === 'number' ? o.at : 0 }
  }
  return out
}

function daemonOf(v: unknown): SavedViews['daemon'] {
  if (!v || typeof v !== 'object') return null
  const o = v as Record<string, unknown>
  return typeof o.pid === 'number' && typeof o.startedAt === 'number' ? { pid: o.pid, startedAt: o.startedAt } : null
}

function readViews(): SavedViews | null {
  const v = loadPref<unknown>('views', null, 'daemon')
  if (!v || typeof v !== 'object' || (v as { v?: unknown }).v !== 2) return null
  const o = v as Record<string, unknown>
  const a = o.active && typeof o.active === 'object' ? (o.active as Record<string, unknown>) : null
  return {
    v: 2,
    daemon: daemonOf(o.daemon),
    active: a ? { file: str(a.file), session: str(a.session), cwd: str(a.cwd) } : null,
    logicalTabs: Array.isArray(o.logicalTabs) ? o.logicalTabs.filter(x => x && typeof x.logicalId === 'string' && x.logicalId && typeof x.cwd === 'string').slice(0, MAX_SAVED_DRAFTS).map(x => ({ logicalId: x.logicalId, cwd: x.cwd, file: str(x.file) })) : [],
    creations: Array.isArray(o.creations) ? o.creations.flatMap(c => {
      if (!c || typeof c.cwd !== 'string' || typeof c.id !== 'string') return []
      const data = draftsOf({data:c.data}).data
      return data ? [{cwd:c.cwd, id:c.id, released:c.released === true && !data.receipt, data}] : []
    }) : [],
    viewed: str(o.viewed),
    drafts: draftsOf(o.drafts),
    fresh: draftsOf(o.fresh),
  }
}

/** migrateTabs turns a version 1 list of open tabs into drafts by file and by project. */
export function migrateTabs(old: unknown): SavedViews | null {
  if (!old || typeof old !== 'object' || !Array.isArray((old as { tabs?: unknown }).tabs)) return null
  const o = old as { daemon?: unknown; active?: unknown; tabs: unknown[] }
  const drafts: Record<string, SavedDraft> = {}
  const fresh: Record<string, SavedDraft> = {}
  const now = Date.now()
  const tabs = o.tabs.filter((x): x is SavedTabV1 => !!x && typeof x === 'object')
  for (const s of tabs) {
    const draft = str(s.draft)
    const staged = stagedOf(s.staged)
    if (!draft.trim() && !staged) continue
    const file = str(s.file)
    // A session that was never saved cannot be found again: its draft goes.
    if (file) drafts[file] ??= { draft, staged, at: now }
    else if (!str(s.session)) fresh[str(s.cwd)] ??= { draft, staged, at: now }
  }
  const i = typeof o.active === 'number' ? o.active : 0
  const a = tabs[Math.min(Math.max(0, i), tabs.length - 1)]
  return {
    v: 2,
    daemon: daemonOf(o.daemon),
    active: a ? { file: str(a.file), session: str(a.session), cwd: str(a.cwd) } : null,
    drafts,
    fresh,
  }
}

let restoring = false

function textOf(tab: Tab): string {
  return tab.pending ? (tab.draft ? tab.pending + '\n' + tab.draft : tab.pending) : tab.draft
}

function newest(map: Record<string, SavedDraft>): Record<string, SavedDraft> {
  const keys = Object.keys(map)
  if (keys.length <= MAX_SAVED_DRAFTS) return map
  const keep = keys.sort((a, b) => map[b].at - map[a].at).slice(0, MAX_SAVED_DRAFTS)
  return Object.fromEntries(keep.map((k) => [k, map[k]]))
}

let previousViews: SavedViews | null = null
function savedDraft(tab: Tab, previous?: SavedDraft): SavedDraft {
  const draft = textOf(tab), staged = stagedOf(tab.staged), receipt = tab.receipt && !terminal(tab.receipt) ? tab.receipt : undefined
  const same = previous && previous.draft === draft && JSON.stringify(previous.staged) === JSON.stringify(staged)
  const owner = nativeHandoff() && tab.logicalId ? routeOwner : undefined
  return { draft, staged, receipt, owner, at: same ? previous.at : Date.now() }
}

function persist(): void {
  if (restoring || !connection.url || !daemon.info) return
  const creations: NonNullable<SavedViews['creations']> = []
  const drafts = { ...stash.drafts }
  const fresh = { ...stash.fresh }
  for (const tab of sessions.tabs) {
    const key = identity(tab)
    if (!key && tab.creationId) {
      const data = savedDraft(tab, previousViews?.creations?.find(c => c.id === tab.creationId)?.data)
      if (data.draft || data.receipt || data.staged) creations.push({cwd:tab.cwd, id:tab.creationId, released:tab.creationReleased, data})
      continue
    }
    const data = savedDraft(tab, key ? previousViews?.drafts[key] : previousViews?.fresh[tab.cwd])
    const keep = !!data.draft.trim() || !!data.staged || !!data.receipt
    if (key) {
      if (keep) drafts[key] = data
      else delete drafts[key]
    } else if (isDraft(tab) && (!tab.sending || data.receipt)) {
      if (keep) fresh[tab.cwd] = data
      else if (projectDraft(tab.cwd) === tab) delete fresh[tab.cwd]
    }
  }
  const views: SavedViews = {
    v: 2,
    daemon: { pid: daemon.info.pid, startedAt: daemon.info.startedAt },
    // The viewed session is not kept: a reload starts on the New session.
    active: null,
    logicalTabs: activeTabs.value.filter(x => x.logicalId).map(x => ({ logicalId: x.logicalId!, cwd: x.cwd, file: x.file || undefined })),
    // Reopen a Pi source too when a native handoff may still be pending.
    viewed: !activeTab.value?.file || (nativeHandoff() && activeTab.value.receipt) ? activeTab.value?.logicalId : undefined,
    creations,
    drafts: newest(drafts),
    fresh: newest(fresh),
  }
  previousViews = views
  savePref('views', views, 'daemon')
}

/**
 * restore loads the saved drafts (by file and by project). Nothing is viewed
 * again: the Active list starts empty and the New session is shown.
 */
function restore(): void {
  restoring = true
  try {
    let saved = readViews()
    if (!saved) {
      saved = migrateTabs(loadPref<unknown>('tabs', null, 'daemon'))
      if (saved) savePref('views', saved, 'daemon')
      savePref('tabs', null, 'daemon')
    }
    previousViews = saved
    stash.drafts = { ...saved?.drafts }
    stash.fresh = { ...saved?.fresh }
    for (const {cwd, id, released, data} of saved?.creations ?? []) {
      sessions.tabs.push(makeTab({cwd, creationId:id, creationReleased:released, draft:data.draft, receipt:data.receipt, staged:data.staged ?? {}}))
    }
    // Older clients stored an unresolved creation in the unique project slot.
    for (const [cwd, data] of Object.entries(stash.fresh)) {
      if (!data.receipt || !['creating','create_unknown'].includes(data.receipt.state)) continue
      delete stash.fresh[cwd]
      sessions.tabs.push(makeTab({cwd, creationId:data.receipt.operationId, draft:data.draft, receipt:data.receipt, staged:data.staged ?? {}}))
    }
    if (daemon.info?.features?.includes('logicalSessionsV1')) for (const ref of saved?.logicalTabs ?? []) {
      const data = takeSaved(stash.drafts, identity(ref))
      if (sessions.tabs.some(t => t.logicalId === ref.logicalId)) continue
      const tab = makeTab({ ...ref, draft: data?.draft || '', staged: data?.staged ?? {}, receipt: data?.receipt, phase: 'parked' })
      sessions.tabs.push(tab)
      follow(tab)
      if (ref.logicalId === saved?.viewed) sessions.activeId = tab.id
    }
  } finally {
    restoring = false
  }
}

// ---- wiring ----

let installed = false

/** installSessionStore wires events and reconnect handling (idempotent). */
export function installSessionStore(): void {
  if (installed) return
  installed = true

  watch([initialLive, () => connection.generation, () => connection.state, () => daemon.historyVersion,
    () => activeTabs.value.map(tab => tab.logicalId).join('\0')], (_, __, cleanup) => {
    if (!initialLive.value || !isOpen() || !daemon.info?.features?.includes('logicalSessionsV1')) return
    let current = true
    const timer = setTimeout(() => void refreshTabTitles(() => current), 150)
    cleanup(() => { current = false; clearTimeout(timer) })
  })

  // If live arrives before the handshake, wait for ready to restore the drafts.
  watch(() => daemon.info && initialLive.value, (list) => {
    for (const s of list ?? []) if (!s.hidden) openSession(s, true)
  })
  onEvent(Events.SessionOperationChanged, op => {
    const tab = (op.targetLogicalId && sessions.tabs.find(x => x.logicalId === op.targetLogicalId))
      || sessions.tabs.find(x => x.logicalId === op.logicalId)
      || sessions.tabs.find(x => x.operations?.has(op.operationId))
    if (!tab) return
    mergeOperation(tab, op)
  })
  onEvent(Events.SessionPatch, onPatch)
  onEvent(Events.SessionClosed, (v) => {
    const tab = tabBySession(v?.session)
    if (tab) lost(tab)
  })
  onEvent(Events.SessionEditor, (v) => {
    const tab = tabBySession(v?.session)
    if (tab && (tab.snapshot?.meta.bindingEpoch ?? 0) <= 1) tab.draft = v.text ?? ''
  })

  onReady((_info, { restarted, first }) => {
    if (first) restore()
    let gone = 0
    for (const tab of [...sessions.tabs]) {
      const viewed = tab.id === sessions.activeId
      if (tab.receipt) void queryReceipt(tab)
      if (tab.logicalId && viewed) { void reopen(tab); continue }
      if (tab.phase === 'parked') continue
      if (tab.session && !restarted) {
        void resubscribe(tab)
      } else if (tab.session && !identity(tab)) {
        if (tab.draft.trim() || tab.pending) gone++
        lost(tab, true)
      } else if (identity(tab) && viewed) {
        tab.session = ''
        void reopen(tab)
      } else if (identity(tab)) {
        release(tab, true)
      }
    }
    if (!getTab(sessions.activeId)) newDraft()
    if (!first) {
      if (restarted && gone > 0) toast('warning', t('The daemon restarted · sessions that were never saved are gone; their unsent text is in New session', 'daemon 已重启 · 未保存的会话已不存在，未发送的文字已移到新会话'))
      else if (restarted) toast('info', t('The daemon restarted · sessions reloaded', 'daemon 已重启 · 已重新加载会话'))
      else toast('success', t('Reconnected to the daemon', '已重新连接 daemon'))
    }
    persist()
    queueSweep()
  })

  onReset(() => {
    stopSweep()
    sessions.tabs.splice(0)
    sessions.activeId = ''
    sessions.active.splice(0)
    previousViews = null
    runtime.clear()
    stash.drafts = {}
    stash.fresh = {}
  })

  // The connection dropped: subscriptions ended with it; check again once ready.
  watch(
    () => connection.state,
    (state) => {
      if (state !== 'open') stopSweep()
    },
  )
  if (typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', () => {
      if (!document.hidden) queueSweep()
    })
  }

  // Each project has its own New session: choosing another project while
  // viewing one shows the other's. A draft made before any project was known
  // takes the first one.
  watch(
    () => workspace.cwd,
    (cwd) => {
      if (!cwd) return
      const tab = activeTab.value
      for (const d of sessions.tabs) {
        if (!isDraft(d) || d.sending || d.cwd || projectDraft(cwd)) continue
        d.cwd = cwd
        // Made before the project was known (as after a reload): take the project's saved text.
        const saved = takeSaved(stash.fresh, cwd)
        if (saved && !d.draft.trim()) {
          d.draft = saved.draft
          d.receipt = saved.receipt
          if (saved.staged) d.staged = { ...saved.staged, ...d.staged }
        }
      }
      if (tab && isDraft(tab) && !tab.sending && tab.cwd !== cwd) newDraft(cwd)
    },
  )

  // Save drafts and the viewed session (debounced) whenever they change, and
  // at once when leaving a daemon (a switch or a disconnect), before its
  // state is reset.
  let timer: ReturnType<typeof setTimeout> | undefined
  onLeave(() => {
    clearTimeout(timer)
    persist()
  })
  watch(
    () => [sessions.activeId, sessions.tabs.map((t) => [t.logicalId, t.session, t.file, t.cwd, t.draft, t.pending, t.creationId, t.receipt?.operationId, t.receipt?.state, t.receipt?.seq, t.receipt?.reason, t.staged.routeId, t.staged.modelId, t.staged.thinking].join('\u0000')).join('\u0001')],
    () => {
      clearTimeout(timer)
      timer = setTimeout(persist, 250)
    },
  )
  if (typeof window !== 'undefined') {
    window.addEventListener('pagehide', () => {
      stopSweep()
      persist()
    })
  }
}

/** For tests: the patches buffered while a view subscribes. */
export function _bufferedPatches(id: string): Patch[] {
  const tab = getTab(id)
  return tab ? [...rt(tab).buffer] : []
}

/** Session identity check used by features: is this snapshot's session the tab's? */
export function snapshotOf(tab: Tab | null | undefined): Snapshot | null {
  return tab?.snapshot ?? null
}
