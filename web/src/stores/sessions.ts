import { computed, nextTick, markRaw, reactive, shallowReactive, watch } from 'vue'
import { ActiveCache, activity } from './activeCache'
import { activeHosts, checkInstance, isLiveWork, liveTitle, pruneDismissed, showWork, workKey, workStatus, type ParkedList, type ParkedRow } from './active'
export { liveTitle } from './active'
import { lookup } from './lookup'
import { refreshWorktrees } from './worktrees'
import { once } from '@/lib/once'
import { applyPatch, normalizeSnapshot } from '@/protocol/apply'
import { Codes, Events, Methods, Phases } from '@/protocol/types'
import { forgetQueued, keepQueued, ownsSubmission, queuedIds, resolveQueued, restoreFollower, unsent } from './queuedInput'
import { advances, terminal, routeLabel, canAcknowledge, checkModelHost, chooseModel, historyRoute, identity, initialRoute, matchesSession, newOperationId, nextRoute, noUsableModels, preferredSpeed, preferredThinking, routeOwner, uncertain } from './routes'
import { loadPreview, pendingPreview, previewKey, previews } from './modelPreviews'
import type { DaemonInfo, SessionInfo, DequeueResult, ModelRoute, OperationStatus, Image, Patch, SessionActions, SessionMeta, Snapshot } from '@/protocol/types'
import { LocalCodes, MoguError, errorCode, errorMessage, localError } from '@/protocol/errors'
import { messages, t } from '@/lib/i18n'
import { knownSummaryTitle } from '@/lib/format'
import { localId } from '@/lib/id'
import { remember } from '@/lib/recent'
import { tryWriteJSON } from '@/lib/storage'
import { call, connection, isOpen, onEvent, onLeave, onReady, onReset } from './connection'
import { daemon, initialLive, liveByLogicalId, liveSession, pluginCommands, wasPluginCommand } from './daemon'
import { loadPref, prefKey } from './prefs'
import { decodeViews, hasDraft, mergeSavedViews, newestDrafts, projectSavedDraft, selectSavedDraft, type SavedDraft, type SavedViews, type Staged } from './sessionViews'
export { MAX_SAVED_DRAFTS, type Staged } from './sessionViews'
import { hasCreationImages, hasDraftImages, hasSessionImages } from './attachments'
import { toast, ui } from './ui'
import { chatCwd, pinned, workspace } from './workspace'

/**
 * The sessions this page has looked at, and the New session draft of each
 * project. There are no tabs to open or close: the sidebar lists sessions,
 * the one being viewed is `activeTab`, and everything else is managed here
 * without the user's help. (Code names such as Tab stay for brevity: a Tab
 * is one session's view state in this page.)
 *
 * Life of a view:
 *   draft ──first send──▶ session.new → session.subscribe → session.submit
 *   file  ──────────────▶ session.open → session.subscribe
 *   live handle ────────▶ session.subscribe
 * A subscribed view applies session.patch in revision order; a gap or a
 * mismatched item resubscribes. A handle the daemon no longer knows
 * (not_found, daemon restart) is reopened by logical ID; a session that was never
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
 * session.close) and parks the view independently of the writer's idle timer. Its
 * draft, attachments and fold choices stay, and viewing it again reopens it
 * by logical ID. Each project has exactly one New session draft; it becomes a
 * listed session with its first send.
 *
 * Active includes sessions viewed or created here and visible sessions working
 * or waiting anywhere on the daemon. Only the viewed session reopens on
 * reload; validated local history joins as parked summaries. `closeSession` drops a view
 * (session.unsubscribe only, never session.close); a running task goes on,
 * and the draft stays saved by logical ID.
 */

/** An idle session stays subscribed this long after it was left. */
export const IDLE_KEEP_MS = 5 * 60_000
/** At most this many loaded sessions stay subscribed besides the viewed one. */
export const MAX_BACKGROUND = 8
export const HISTORY_BYTES = 64 * 1024

/** parked: released in the background; viewing it reopens it by logical ID. */
export type TabPhase = 'draft' | 'opening' | 'subscribing' | 'sync-failed' | 'ready' | 'parked'

export interface Tab {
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
  /** Unsubscribed live row (overflow or a new question after dismissal). */
  summary?: SessionInfo
  at?: number
  /** Client-local id. */
  id: string
  /** Daemon handle; empty for drafts and while (re)opening. */
  session: string
  /** Session file; empty until the session is saved. */
  file: string
  /** Only an explicit file selection can retry its first open by path. Never persisted. */
  importingFile?: boolean
  cwd: string
  /** Original project while a draft targets a different checkout. */
  projectCwd?: string
  phase: TabPhase
  /** Latest snapshot (immutable, not deeply reactive). */
  snapshot: Snapshot | null
  /** Per-grant stamps; null until the dropped subscription is replaced. */
  actionVersions?: Partial<Record<keyof SessionActions, number>> | null
  /** Composer text. */
  draft: string
  /** Text being sent, shown until the transcript has it. */
  pending: string
  /** Display only. Never saved as a draft or used to recover a send. */
  firstEcho?: { operationId: string; text: string; images?: Image[]; from: number }
  sending: boolean
  /** Finished, or began waiting for an answer, while viewed elsewhere. */
  unread: boolean
  staged: Staged
}

type Behavior = 'steer' | 'followUp'

export interface SendOptions {
  onSubmit?: () => void
  behavior?: Behavior
  images?: Image[]
}

export const sessions = reactive({
  tabs: [] as Tab[],
  activeId: '',
  /** IDs of viewed, created and automatically followed sessions, in sidebar order. */
  active: [] as string[],
})

export const activeTab = computed<Tab | null>(() => getTab(sessions.activeId) ?? null)
// After closing a guest chat, wait for the workspace RPC channel before mounting Home.
export const onHome = computed(() => !activeTab.value && !pinned.value)

/** The sessions of the Active list, in order. */
export const activeTabs = computed<Tab[]>(() => sessions.active.map(getTab).filter((t): t is Tab => !!t))

// Reading state survives the scrollport (empty screens, loading, remounts).
// Keep only semantic coordinates and scalar tail metadata, never DOM or items.
export interface SessionViewport {
  logicalId?: string
  following: boolean
  unseen: boolean
  anchor?: { kind: 'block' | 'part' | 'tool'; key: string; index: number; offset: number }
  scrollTop: number
  tail?: readonly unknown[]
}

interface Runtime {
  viewport?: SessionViewport
  titleVersion?: number
  provisional?: string
  subToken?: { buffer?: Patch[], cancelWait?: () => void }
  inFlight?: Promise<Snapshot>
  recoverAfter?: number
  openToken: number
  submittingId?: string
  receiptReads?: Map<string, number>
  commandOwners?: Map<string, string>

  /** When the user last left this view (ms); 0 while viewed. */
  leftAt: number
  /** Since when the session is idle (ms); 0 while it runs or waits. */
  calmSince: number
}
const runtime = new Map<string, Runtime>()
function rt(tab: Tab): Runtime {
  let r = runtime.get(tab.id)
  if (!r) {
    r = { openToken: 0, leftAt: 0, calmSince: 0 }
    if (tab.receipt?.state === 'send_attempting' && tab.receipt.targetLogicalId === tab.logicalId) {
      r.provisional = tab.receipt.operationId
    }
    runtime.set(tab.id, r)
  }
  return r
}

// A session can acquire its first durable ID or a new subscription handle
// without changing its view. A handoff to another logical session cannot.
const readonlyViewports = new Map<string, SessionViewport>()
export function sessionViewport(tab: Tab | null, key = ''): SessionViewport {
  const create = (): SessionViewport => shallowReactive({ following: true, unseen: false, scrollTop: 0 })
  if (!tab) {
    if (!key) return create()
    if (!readonlyViewports.has(key)) readonlyViewports.set(key, create())
    return readonlyViewports.get(key)!
  }
  const r = rt(tab)
  if (!r.viewport || (r.viewport.logicalId && r.viewport.logicalId !== tab.logicalId)) r.viewport = create()
  r.viewport.logicalId = tab.logicalId
  return r.viewport
}

// ---- queries ----

const tabs = () => sessions.tabs
export const getTab = lookup(tabs, tab => tab.id)
export const tabBySession = lookup(tabs, tab => tab.session || undefined)
export const tabByLogicalId = lookup(tabs, tab => tab.logicalId)
export const tabMeta = (tab?: Tab | null): SessionMeta | null => tab?.snapshot?.meta ?? null

/** Resolves a tab's live daemon entry by logical ID or active/summary handle. */
export function tabLive(tab: Pick<Tab, 'logicalId' | 'session' | 'summary'>): SessionInfo | undefined {
  if (tab.logicalId) return liveByLogicalId(tab.logicalId)
  const session = tab.summary?.session || tab.session
  return session ? liveSession(session) : undefined
}

/** Lists queued messages in delivery order (steering, then follow-ups), skipping blanks. */
export function queuedTexts(meta: { steering?: string[] | null; followUp?: string[] | null } | null | undefined): string[] {
  return [...(meta?.steering ?? []), ...(meta?.followUp ?? [])].filter((s) => typeof s === 'string' && s.trim() !== '')
}

// Actions belong to the subscribed native owner, never the model staged for
// the next send. A new subscription or a revoked grant retires old callbacks.
let actionVersion = 0
export function sessionAction(tab: Tab | null | undefined, name: keyof SessionActions) {
  if (tabMeta(tab)?.actions?.[name] !== true) return
  return actionOwner(tab, name)
}

function actionOwner(tab: Tab | null | undefined, name: keyof SessionActions) {
  const meta = tabMeta(tab)
  if (!tab?.session || tab.phase !== 'ready' || connection.state !== 'open' || tab.actionVersions === null ||
      !meta?.phase || meta.session !== tab.session || meta.readOnly) return
  if (meta.logicalId && tab.logicalId && meta.logicalId !== tab.logicalId) return
  if (name === 'commands' && meta.phase !== 'live') return
  if (name === 'compactInstructions' && meta.actions?.compact !== true) return
  const target = { bindingEpoch: meta.bindingEpoch ?? 0, phase: meta.phase, selectionVersion: meta.selectionVersion ?? 0 }
  const key = JSON.stringify([connection.generation, tab.actionVersions?.[name], tab.id, tab.session, tab.logicalId, meta.logicalId, meta.source, target])
  return { key, params: { session: tab.session, target } }
}

export function isBusy(tab: Tab | null | undefined): boolean {
  const m = tabMeta(tab)
  return !!m && (m.busy || m.compacting)
}

function canOpen(tab: Tab): boolean {
  return !!tab.logicalId || !!tab.importingFile
}

export function isDraft(tab: Tab | null | undefined): boolean {
  return !!tab && !tab.session && !canOpen(tab) && !tab.summary
}

/** A tab without any message: drafts and empty sessions. */
export function isEmptyTab(tab: Tab | null | undefined): boolean {
  if (!tab) return false
  // First-turn approval can precede both the ACK and any transcript item.
  if (tab.pending || tab.firstEcho || tabMeta(tab)?.dialogs?.length || tabMeta(tab)?.busy) return false
  if (isDraft(tab)) return true
  // A queued next turn can arrive before the first native history item.
  return tab.phase === 'ready' && transcriptEnd(tab.snapshot) === 0 &&
    !pendingOperations(tab).some(op => op.state === 'queued')
}

function directTabTitle(tab: Tab): string {
  const live = tabLive(tab)
  const name = liveTitle(tabMeta(tab)) || liveTitle(live || tab.summary)
  if (name) return name
  const first = !tab.snapshot?.itemBase && tab.snapshot?.items.find(i => i.role === 'user')?.text
  return (first || tab.firstEcho?.text || tab.pending || '').slice(0, 80)
}

export function knownTabTitle(tab: Tab): string {
  return directTabTitle(tab) || tab.listTitle || ''
}

function hasUnresolvedInput(tab: Tab): boolean {
  return !!(tab.sending || tab.pending || tab.receipt || tab.pendingIds?.size ||
    (tab.logicalId && queuedIds(tab.logicalId).length))
}

// Resolve restored tabs across projects without opening or subscribing to them.
async function refreshTabTitles(current: () => boolean) {
  const missing = new Map<string, Tab>()
  for (const tab of activeTabs.value) {
    if (!tab.logicalId || tab.summary || tabMeta(tab)?.hidden || directTabTitle(tab)) continue
    const live = liveByLogicalId(tab.logicalId)
    if (live?.hidden || isLiveWork(live) || rt(tab).titleVersion === daemon.historyVersion) continue
    missing.set(tab.logicalId, tab)
  }
  const ids = [...missing.keys()]
  for (let i = 0; i < ids.length && current(); i += 200) {
    const logicalIds = ids.slice(i, i + 200)
    try {
      const result = await call(Methods.SessionsList, { logicalIds, indexed: true })
      if (!current()) return
      if (!Array.isArray(result.sessions)) continue
      // Only a complete, correctly scoped result can establish that a row is gone.
      const complete = !result.next && result.sessions.every(s => s.logicalId && logicalIds.includes(s.logicalId))
      const rows = new Map(result.sessions.map(s => [s.logicalId, s]))
      for (const id of logicalIds) {
        const tab = missing.get(id)!
        if (getTab(tab.id) !== tab || tab.logicalId !== id) continue
        const row = rows.get(id)
        if (row) {
          const title = knownSummaryTitle(row)
          if (title) tab.listTitle = title
          rt(tab).titleVersion = daemon.historyVersion
        } else if (complete && tab.phase === 'parked' && !tab.session && !hasUnresolvedInput(tab)) {
          // A live session may not have published its first history entry yet.
          if (!liveByLogicalId(id)) closeSession(tab.id)
        }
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

function addTab(init: Partial<Tab>, saved?: SavedDraft): Tab {
  sessions.tabs.push({
    id: localId('tab'),
    session: '',
    file: '',
    cwd: '',
    phase: 'draft',
    snapshot: null,
    draft: saved?.draft ?? '',
    pending: '',
    sending: false,
    unread: false,
    staged: saved?.staged ?? {},
    receipt: saved?.receipt,

    ...init,
  })
  return sessions.tabs.at(-1)!
}

/** activate views a session (or a draft); a parked one is reopened by logical ID. */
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
  if (isDraft(tab) || sessions.active.includes(tab.id)) return
  if (restoring || !cache?.started) sessions.active.push(tab.id)
  else sessions.active.unshift(tab.id)
}

/**
 * closeSession takes a session off the Active list and drops this page's
 * view of it: only session.unsubscribe, never session.close, so a running
 * task goes on without changing the writer's idle timer. The session is not
 * deleted and its unsent text stays saved by logical ID. Closing the viewed one
 * shows the next on the list (else the previous), else Home.
 */
export function closeSession(id: string): void {
  const tab = getTab(id)
  if (!tab || isDraft(tab)) return
  const live = tab.summary ?? tabLive(tab)
  const status = isLiveWork(live) ? workStatus(live) : tabMeta(tab)?.status
  if (status && isLiveWork({ status })) dismissedWork.set(workKey(tab.summary ?? tab), status)
  const i = sessions.active.indexOf(id)
  if (sessions.activeId === id) {
    const next = i >= 0 ? (sessions.active[i + 1] ?? sessions.active[i - 1]) : undefined
    sessions.activeId = ''
    if (next && getTab(next)) activate(next)
  }
  const key = identity(tab)
  if (key) {
    const data = savedDraft(tab, previousViews?.drafts[key])
    if (hasDraft(data)) stash.drafts[key] = data
  }
  if (!key && pinned.value && tab.draft.trim()) keepUnsent(tab.cwd || chatCwd(), tab.draft)
  removeTab(id)
  if (!cache?.started && tab.logicalId) cache?.forget(tab.logicalId)
  syncActive()
}

// A guest connection may only send to existing sessions. Leave the composer
// without a target until the daemon store restores the workspace connection.
function fallbackDraft(cwd?: string) {
  if (!pinned.value) newDraft(cwd)
  else if (connection.url === pinned.value.url) newDraft(workspace.cwd) // return handshake
}

export function draftProject(tab: Tab): string {
  return tab.projectCwd || tab.cwd
}

// Keep the slot through preview or session.new until another draft needs it.
const projectDraft = lookup(tabs, t => isDraft(t) && !t.creationId ? draftProject(t) : undefined)

export function setDraftWorktree(tab: Tab, cwd: string): boolean {
  const project = draftProject(tab)
  if (!project || !cwd.trim() || projectDraft(project) !== tab || tab.phase !== 'draft' ||
      tab.file || tab.pending || tab.sending || tab.receipt) return false
  if (cwd === tab.cwd) return true
  // Another page may have saved a draft at the destination since this
  // picker was loaded. A stale listed choice must still fail if consumed.
  const listed = draftCheckouts(project).includes(cwd)
  if (!listed) indexCheckouts(decodeViews(loadPref<unknown>('views', null, 'daemon')))
  if (listed || draftCheckouts(project).includes(cwd)) {
    // Never attach this draft's images to the recovered message.
    if (hasDraftImages(project)) {
      toast('warning', t('Remove attachments before switching drafts', '请先移除附件再切换草稿'))
      return false
    }
    const saved = persist(undefined, { project, cwd })
    if (!saved) return false
    tab.draft = saved.draft
    tab.staged = { ...saved.staged }
  }
  // The synchronous image watcher must never see the checkout as the owner.
  if (cwd !== project) tab.projectCwd = project
  tab.cwd = cwd
  if (cwd === project) delete tab.projectCwd
  return true
}

// A second draft may have taken the project's slot while creation was pending.
// In that case keep the old ID as a storage key only, never as a new request ID.
function releaseCreation(tab: Tab) {
  const project = draftProject(tab)
  if (projectDraft(project) || recoverySlotTaken('fresh', project)) tab.creationReleased = true
  else tab.creationId = undefined
}

// Move text and images off the cwd before another draft can claim it.
// This local key is neither a receipt nor a request ID.
function separateDraft(tab: Tab) {
  tab.creationReleased = true
  tab.creationId ??= localId('draft')
}

function ensureProjectDraft(cwd: string): Tab {
  const current = projectDraft(cwd)
  if (current) {
    if (!current.sending && !current.pending) return current
    separateDraft(current)
    persist()
  }
  let saved = takeSaved(stash.fresh, cwd)
  // After a first send, load the remaining checkout only on demand: its
  // original page may already have sent or cleared it.
  if (!saved && draftCheckouts(cwd).length && previousViews) {
    const latest = decodeViews(loadPref<unknown>('views', null, 'daemon'))
    saved = latest?.fresh[cwd]
    if (saved) previousViews.fresh[cwd] = saved
    indexCheckouts(latest)
  }
  return addTab(draftLocation(cwd, saved), saved)
}

// Restore the exact target, even if the checkout is no longer in the list.
function draftLocation(project: string, saved?: SavedDraft) {
  return saved?.worktree && saved.worktree !== project
    ? { projectCwd: project, cwd: saved.worktree }
    : { cwd: project }
}

/**
 * newDraft views the project's New session: one draft per project, which
 * keeps its text, attachments and staged model until its first send.
 */
export function newDraft(cwd = chatCwd()): Tab {
  const tab = ensureProjectDraft(cwd)
  activate(tab.id)
  if (tab.receipt && uncertain(tab.receipt)) void queryReceipt(tab)
  return getTab(tab.id)!
}

/** Home leaves subscriptions and per-project drafts intact. */
export function showHome(): void {
  const tab = activeTab.value
  if (tab) rt(tab).leftAt = Date.now()
  sessions.activeId = ''
  queueSweep()
}

/** Focus after the composer has mounted, including when returning from Home. */
export function startDraft(): void {
  const tab = newDraft()
  void nextTick(() => {
    if (activeTab.value === tab) ui.inputFocus++
  })
}

export interface OpenTarget extends Partial<Pick<Tab, 'logicalId' | 'session' | 'file' | 'cwd'>> {
  modified?: number
  workingStartedAt?: number
}

/** openSession views a session, loading it when needed. */
export function openSession(target: OpenTarget, background = false): Tab | null {
  const existing = liveTab(target)
  if (existing) {
    if (background) {
      follow(existing)
      if (existing.phase === 'parked' && target.session) {
        existing.summary = undefined
        existing.session = target.session
        void resubscribe(existing)
      }
      return existing
    }
    activate(existing.id)
    if (existing.session && existing.phase !== 'ready' && existing.phase !== 'subscribing') void resubscribe(existing)
    return existing
  }
  if (!target.session && !target.logicalId && !target.file) return null
  const tab = addTab({
    logicalId: target.logicalId, at: activity(target), session: target.session ?? '', file: target.file ?? '', cwd: target.cwd ?? '', phase: 'opening',
    importingFile: !target.session && !target.logicalId,
  }, takeSaved(stash.drafts, identity(target)))
  if (background) follow(tab)
  else activate(tab.id)
  if (tab.session) void resubscribe(tab)
  else void reopen(tab)
  return tab
}

// A live handle can acquire a durable identity after cache validation.
// Keep the subscribed view, but retain the parked position and draft.
function identify(tab: Tab, logicalId: string) {
  if (tab.logicalId === logicalId) return
  const parked = !tab.logicalId && tabByLogicalId(logicalId)
  if (parked && parked.phase === 'parked' && !hasUnresolvedInput(parked)) {
    tab.draft ||= parked.draft
    tab.staged = { ...parked.staged, ...tab.staged }

    tab.file ||= parked.file
    tab.listTitle ||= parked.listTitle
    const from = sessions.active.indexOf(tab.id)
    if (from >= 0 && sessions.active.includes(parked.id)) sessions.active.splice(from, 1)
    replaceRow(parked, tab)
  }
  tab.logicalId = logicalId
}

// sessions.live can announce a starting handle before session.new replies.
// The draft owns the submission and replaces the provisional row in place.
function claimCreation(tab: Tab, info: SessionInfo) {
  const other = liveTab(info)
  if (!other || other === tab) return
  if (other.session === info.session) other.session = '' // the handle stays in use
  replaceRow(other, tab)
}

function replaceRow(other: Tab, tab: Tab) {
  const viewport = rt(other).viewport
  if (viewport) rt(tab).viewport = viewport
  const index = sessions.active.indexOf(other.id)
  if (index >= 0) sessions.active[index] = tab.id
  if (sessions.activeId === other.id) sessions.activeId = tab.id
  removeTab(other.id)
}

/** wake resumes a parked view, including an interrupted first import. */
function wake(tab: Tab): void {
  if (tab.summary) {
    dismissedWork.delete(workKey(tab.summary))
    tab.session = tab.summary.session
    tab.summary = undefined
    syncActive()
    void resubscribe(tab)
    return
  }
  if (!canOpen(tab)) return
  tab.phase = 'opening'
  if (isOpen()) void reopen(tab)
}

function unsubscribe(session: string) {
  if (session && isOpen()) call(Methods.SessionUnsubscribe, { session }).catch(() => {})
}

/** removeTab drops a view and its subscription (a running task keeps running). */
function removeTab(id: string): void {
  const i = sessions.tabs.findIndex((t) => t.id === id)
  if (i < 0) return
  const [tab] = sessions.tabs.splice(i, 1)
  cancelSubscription(rt(tab))
  runtime.delete(tab.id)
  const k = sessions.active.indexOf(id)
  if (k >= 0) sessions.active.splice(k, 1)
  unsubscribe(tab.session)
  if (sessions.activeId === id) {
    sessions.activeId = ''
    fallbackDraft(tab.cwd || chatCwd())
  }
}

/**
 * retire drops the view of a session that no longer exists (never saved, or
 * its file is gone). Its unsent text moves to the project's New session,
 * which is viewed instead when the session was.
 */
function retire(tab: Tab): void {
  const text = [tab.pending, tab.draft].filter((x) => x.trim()).join('\n')
  const cwd = tab.cwd || chatCwd()
  const wasActive = sessions.activeId === tab.id
  if (wasActive) sessions.activeId = ''
  removeTab(tab.id)
  if (text) keepUnsent(cwd, text)
  if (wasActive) fallbackDraft(cwd)
}

// Keep unsent text on its original host, never in another host's composer.
function keepUnsent(cwd: string, text: string) {
  const d = ensureProjectDraft(cwd)
  if (d.cwd !== cwd) {
    // A lost session's input must not be appended to a different checkout.
    addTab({ cwd, draft: text, creationId: localId('draft'), creationReleased: true })
    return
  }
  d.draft = d.draft ? text + '\n' + d.draft : text
}

/**
 * forgetSession drops every view of a deleted session and its saved draft.
 * Viewing it at the time shows the project's New session instead.
 */
export function forgetSession(target: Omit<OpenTarget, 'cwd'>): void {
  if (target.logicalId) cache?.forget(target.logicalId)
  const removed = new Set<string>()
  const forget = (ref: OpenTarget) => {
    if (ref.file) removed.add(ref.file)
    if (ref.logicalId && !removed.has(identity(ref))) {
      removed.add(identity(ref))
      for (const id of queuedIds(ref.logicalId)) forgetQueued(id)
    }
  }
  forget(target)
  for (const tab of [...sessions.tabs]) {
    if ((target.logicalId && tab.logicalId === target.logicalId) ||
        (target.file && (tab.file === target.file || tab.snapshot?.meta.file === target.file)) ||
        (target.session && tab.session === target.session)) {
      forget(tab)
      removeTab(tab.id)
    }
  }
  for (const key of removed) delete stash.drafts[key]
  if (removed.size) persist(removed)
}

// ---- background subscriptions ----

// A transition to waiting can re-add a background row, never take focus.
const dismissedWork: ParkedList['dismissed'] = reactive(new Map())

// Only automatically discovered sessions compete for a warm view. Leave
// pending operations, viewed tabs and their subscriptions alone.
function liveTab(s: OpenTarget) {
  return tabBySession(s.session ?? '') ?? summaryBySession(s.session ?? '') ??
    (s.logicalId ? tabByLogicalId(s.logicalId) : undefined)
}
const summaryBySession = lookup(tabs, tab => tab.summary?.session)
export const summaryWork = computed(() => activeTabs.value.flatMap(tab => tab.summary ?? []))
export function dismissSummary(s: SessionInfo) {
  const tab = summaryBySession(s.session)
  if (tab) closeSession(tab.id)
}

let cache: ActiveCache | undefined

function tabTime(tab: Tab) {
  const live = tabLive(tab)
  return activity(live) || activity(tabMeta(tab)) || tab.at || cache?.time(tab.logicalId) || 0
}

function syncActive(hidden: string[] = []) {
  if (!cache) return
  const rows = activeTabs.value.filter(tab => !tabMeta(tab)?.hidden && !(tab.summary && dismissedWork.has(workKey(tab.summary))))
  cache.sync(rows.map(tab => ({ logicalId: tab.logicalId, at: tabTime(tab) })), hidden)
}

function addParked(row: ParkedRow) {
  const tab = (row.logicalId && tabByLogicalId(row.logicalId)) || addTab({
    logicalId: row.logicalId, file: row.file, cwd: row.cwd, phase: 'parked',
    unread: row.unread,
  }, takeSaved(stash.drafts, identity(row)))
  follow(tab)
  return tab
}

function firstActive(bucket: ActiveCache) {
  bucket.started = true
  const initial = new Map(activeTabs.value.map(tab => [tab.id, tabTime(tab)]))
  const sort = () => sessions.active.sort((a, b) => (initial.get(b) ?? Infinity) - (initial.get(a) ?? Infinity))
  sort()

  const generation = connection.generation
  const current = () => cache === bucket && generation === connection.generation && isOpen()
  const id = activeTab.value?.logicalId
  const viewed = id && !liveByLogicalId(id) ? id : undefined
  const query = (logicalIds: string[]) => call(Methods.SessionsList, { indexed: true, logicalIds })
  void bucket.restore(query, current, viewed).then(saved => {
    if (!current() || !saved.length) return
    for (const row of saved) {
      const tab = addParked(row)
      tab.at = row.at
      tab.listTitle = row.title
      rt(tab).titleVersion = daemon.historyVersion
      initial.set(tab.id, row.at || 0)
    }
    sort()
  })
}

/** Capture the page's Active list independently of durable draft storage. */
export function parkActive(info: DaemonInfo): ParkedList {
  const rows: ParkedRow[] = []
  let viewed = ''
  for (const tab of activeTabs.value) {
    const live = tabLive(tab)
    const meta = tabMeta(tab)
    if (isDraft(tab) || tab.importingFile || meta?.hidden || live?.hidden) continue
    const row = {
      logicalId: tab.logicalId, session: tab.summary?.session || tab.session, file: meta?.file || tab.file,
      at: tabTime(tab), live: !identity(tab) ? live ?? tab.summary : undefined,
      cwd: meta?.cwd || tab.cwd, title: knownTabTitle(tab), unread: tab.unread,
      status: live?.status ?? tab.summary?.status ?? meta?.status,
    }
    rows.push(row)
    if (sessions.activeId === tab.id) viewed = workKey(row)
  }
  // Resolve names for both existing and newly discovered background rows
  // against this daemon's projects, not the next foreground workspace.
  const projects = daemon.projects.map(({ name, cwd }) => ({ name, cwd }))
  return shallowReactive({ info, cache: cache!, projects, rows, viewed, dismissed: new Map(dismissedWork) })
}

/** held: a view that must stay subscribed while it is in the background. */
function held(tab: Tab): boolean {
  if (tab.id === sessions.activeId || tab.sending || tab.pending || !identity(tab)) return true
  if (pendingOperations(tab).some(op => op.state === 'queued' || op.state === 'send_attempting')) return true
  const m = tabMeta(tab)
  if (m && (m.busy || m.compacting || m.working?.active || (m.dialogs?.length ?? 0) > 0)) return true
  return isLiveWork(liveSession(tab.session))
}

function idleSince(tab: Tab): number {
  const r = rt(tab)
  return Math.max(r.leftAt, r.calmSince)
}

/** release unsubscribes a background view and parks it (see the top of this file). */
function release(tab: Tab, quiet = false): void {
  const r = rt(tab)
  const handle = tab.session
  cancelSubscription(r)
  r.openToken++
  r.calmSince = 0
  tab.session = ''
  tab.snapshot = null
  tab.firstEcho = undefined
  tab.phase = 'parked'
  if (!quiet) unsubscribe(handle)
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
  const idle: Tab[] = []
  let loaded = 0
  for (const tab of sessions.tabs) {
    if (tab.id === sessions.activeId || !tab.session || tab.phase !== 'ready') continue
    rt(tab).leftAt ||= now
    if (!held(tab)) {
      if (now - idleSince(tab) >= IDLE_KEEP_MS) {
        release(tab)
        continue
      }
      idle.push(tab)
    }
    loaded++
  }
  if (loaded > MAX_BACKGROUND) {
    idle.sort((a, b) => rt(a).leftAt - rt(b).leftAt)
    for (const tab of idle.splice(0, loaded - MAX_BACKGROUND)) release(tab)
  }
  let next = Infinity
  for (const tab of idle) next = Math.min(next, idleSince(tab) + IDLE_KEEP_MS)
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

/**
 * mergeDraft puts messages taken back from the queue in front of the current
 * draft, separated by blank lines (internal/tui/receive.go mergeDraft).
 */
export function mergeDraft(q: DequeueResult | null | undefined, old: string): string {
  const parts = [...(q?.steering ?? []), ...(q?.followUp ?? [])].filter((p) => typeof p === 'string' && p !== '')
  if (old) parts.push(old)
  return parts.join('\n\n')
}

/** Help and completion discover commands only on explicit user input. */
export async function discoverCommands(tab: Tab) {
  const grant = sessionAction(tab, 'commands')
  if (!grant || getTab(tab.id) !== tab) return
  const result = await call(Methods.SessionCommands, grant.params)
  if (getTab(tab.id) !== tab || sessionAction(tab, 'commands')?.key !== grant.key) return
  const list = result?.commands ?? []
  // Remember names (not results) to prevent a stale command draft from
  // silently becoming ordinary prompt text. Plugin aliases have their own guard.
  const owners = rt(tab).commandOwners ??= new Map<string, string>()
  for (const { name } of list) {
    if (!pluginCommands.value.has(name) && !wasPluginCommand(name)) owners.set(name, grant.key)
  }
  return list
}

/** Withdraw only the native queue, never a pending daemon operation. */
export async function takeBackQueued(tab: Tab): Promise<void> {
  const grant = sessionAction(tab, 'dequeue')
  const meta = tabMeta(tab)
  if (!grant || getTab(tab.id) !== tab || !(meta?.steering?.length || meta?.followUp?.length)) return
  const current = () => getTab(tab.id) === tab && sessionAction(tab, 'dequeue')?.key === grant.key
  try {
    const v = await call(Methods.SessionDequeue, grant.params)
    // The queue update can remove the grant before this reply. Accept the
    // admitted result only for the same subscription and grant generation.
    const now = tabMeta(tab)
    if (getTab(tab.id) !== tab || actionOwner(tab, 'dequeue')?.key !== grant.key ||
        (!now?.actions?.dequeue && (now?.steering?.length || now?.followUp?.length))) return
    const merged = mergeDraft(v, tab.draft)
    if (merged !== tab.draft) setDraft(tab.id, merged)
    ui.inputFocus++
  } catch (e) {
    if (current()) toast('error', t('Cannot take back queued messages: ', '无法取回排队消息：') + errorMessage(e))
  }
}


// ---- subscribe / open ----

const RETRY_MS = 250

function cancelSubscription(r: Runtime) {
  r.subToken?.cancelWait?.()
  r.subToken = undefined
  r.recoverAfter = undefined
}

/** subscribeTab loads the snapshot of the tab's handle; it throws on failure. */
async function subscribeTab(tab: Tab): Promise<void> {
  const handle = tab.session
  const gen = connection.generation
  const r = rt(tab)
  const task: NonNullable<Runtime['subToken']> = {}
  r.subToken = task
  const current = () => gen === connection.generation && r.subToken === task && getTab(tab.id) === tab && tab.session === handle
  const recovering = tab.phase === 'ready'
  let delay = recovering && r.recoverAfter ? Math.min(RETRY_MS, r.recoverAfter - Date.now()) : 0
  tab.phase = 'subscribing'
  try {
    // A handle can be replaced before its uncancellable RPC has settled.
    if (r.inFlight) {
      await r.inFlight.catch(() => {})
      if (!current()) return
    }
    for (;;) {
      if (delay > 0) {
        // The next snapshot covers everything before the next request.
        task.buffer = undefined
        await new Promise<void>(resolve => {
          const timer = setTimeout(resolve, delay)
          task.cancelWait = () => { clearTimeout(timer); resolve() }
        })
        task.cancelWait = undefined
        if (!current()) return
      }
      task.buffer = []
      r.inFlight = call(Methods.SessionSubscribe, {
        session: handle, maxBytes: HISTORY_BYTES, lazyToolDetails: true,
        toolDisplay: true,
      })
      const raw = await r.inFlight.finally(() => { r.inFlight = undefined })
      if (!current()) {
        if (gen === connection.generation && !tabBySession(handle)) unsubscribe(handle)
        return
      }
      if (raw?.meta?.session && raw.meta.session !== handle) throw localError(LocalCodes.BadReply, 'snapshot handle mismatch')
      if (tab.logicalId && raw?.meta?.logicalId !== tab.logicalId) throw localError(LocalCodes.BadReply, 'snapshot logical identity mismatch')
      const snap = replay(normalizeSnapshot(raw), task.buffer)
      if (snap) {
        if (recovering || delay > 0) r.recoverAfter = Date.now() + RETRY_MS
        installSubscription(tab, snap)
        return
      }
      delay = Math.min(4_000, Math.max(RETRY_MS, delay * 2))
    }
  } catch (e) {
    if (!current()) return
    tab.phase = 'sync-failed'
    throw e
  } finally {
    if (r.subToken === task) r.subToken = undefined
  }
}

// Only a lost or invalid suffix warrants a fresh snapshot, not RPC errors.
function replay(snap: Snapshot, buffered?: Patch[]) {
  if (!buffered) return
  for (const p of buffered.sort((a, b) => a.revision - b.revision)) {
    if (p.revision <= snap.revision) continue
    const res = applyPatch(snap, p)
    if (!res.ok) return
    snap = res.snapshot
  }
  return snap
}

function installSubscription(cur: Tab, snap: Snapshot) {
  setSnapshot(cur, snap)
  cur.phase = 'ready'
  if (cur.logicalId) {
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
  // A failed open has no handle yet: Retry sync opens it again.
  if (!tab.session) return tab.phase === 'sync-failed' ? reopen(tab) : undefined
  if (getTab(tab.id) !== tab || rt(tab).subToken) return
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

async function reopen(tab: Tab, recoveringCreation?: string): Promise<void> {
  if (!canOpen(tab) || !isOpen() || getTab(tab.id) !== tab) return
  const key = identity(tab)
  const r = rt(tab)
  const token = ++r.openToken
  const gen = connection.generation
  tab.phase = 'opening'
  tab.session = ''
  try {
    const v = await call(Methods.SessionOpen, tab.logicalId ? { logicalId: tab.logicalId } : { file: tab.file })
    if (!v.session.logicalId || (tab.logicalId && v.session.logicalId !== tab.logicalId)) throw new Error('logical identity mismatch')
    const cur = getTab(tab.id)
    if (!cur || r.openToken !== token || identity(cur) !== key || cur.session) return
    const handle = v.session.session
    const other = tabBySession(handle)
    if (other && other.id !== cur.id) {
      // A handle-only view may have appeared while session.open was in flight.
      if (recoveringCreation) {
        cur.creationId = recoveringCreation
        cur.logicalId = undefined
        cur.phase = 'draft'
        keepRecoveredDraft(cur)
        follow(other)
        return
      }
      // Another view already shows it: keep one view per session.
      const wasActive = sessions.activeId === cur.id
      if (wasActive) sessions.activeId = ''
      if (!other.draft && cur.draft) other.draft = cur.draft
      rt(other).viewport ??= r.viewport
      removeTab(cur.id)
      if (wasActive) activate(other.id)
      return
    }
    cur.session = handle
    cur.logicalId = v.session.logicalId
    cur.importingFile = false
    cur.at = activity(v.session) || cur.at
    cur.file = v.session.file || ''
    if (v.session.cwd) cur.cwd = v.session.cwd
    await resubscribe(cur)
  } catch (e) {
    const cur = getTab(tab.id)
    if (!cur || r.openToken !== token) return
    if (errorCode(e) === Codes.NotFound) {
      toast('warning', t('Session file no longer exists · ', '会话文件已不存在 · ') + errorMessage(e))
      if (cur.logicalId && hasUnresolvedInput(cur)) { cur.phase = 'parked'; return }
      delete stash.drafts[key]
      retire(cur)
      return
    }
    const offline = errorCode(e) === Codes.Unknown || errorCode(e) === LocalCodes.NotConnected
    if (offline && !(isOpen() && gen === connection.generation)) return // reopened on reconnect
    // Still connected (refusal or a timeout): stop loading and offer Retry sync.
    if (identity(cur) !== key || cur.session) return
    cur.phase = 'sync-failed'
    toast('error', t('Opening the session failed: ', '打开会话失败：') + errorMessage(e))
  }
}

/**
 * lost: the daemon no longer knows the handle. A saved session is reopened
 * by logical ID (or parked when not viewed); one that was never saved is gone, and
 * its unsent text moves to the project's New session.
 */
function lost(tab: Tab, quiet = false): void {
  if (identity(tab)) {
    if (sessions.activeId === tab.id) {
      tab.session = ''
      cancelSubscription(rt(tab))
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

function hasUserSince(snap: Snapshot, index: number): boolean {
  for (let i = Math.max(0, index - (snap.itemBase ?? 0)); i < snap.items.length; i++) {
    const item = snap.items[i]
    if (item.role === 'user') return true
  }
  return false
}

function setSnapshot(tab: Tab, snap: Snapshot, patch?: Patch): void {
  const previous = tabMeta(tab)
  // Re-granting the same action after a denial must not revive an in-flight
  // callback. Unrelated changes (including streaming) leave its stamp alone.
  const m = snap.meta
  if (!patch) tab.actionVersions = {}
  if (tab.actionVersions && m?.actions && (!patch || patch.meta)) {
    const sameTarget = patch && previous && !previous.readOnly && previous.phase === m.phase &&
      previous.bindingEpoch === m.bindingEpoch && previous.selectionVersion === m.selectionVersion
    for (const name of Object.keys(m.actions) as (keyof SessionActions)[]) {
      if (m.actions[name] && !(sameTarget && previous?.actions?.[name])) tab.actionVersions[name] = ++actionVersion
    }
  }
  tab.snapshot = markRaw(snap)
  // The echo ends at the first user item at or after the transcript end seen
  // at send time, so older identical text and prepended pages do not settle it.
  const echo = tab.firstEcho, base = snap.itemBase ?? 0
  if (echo && (base > echo.from || hasUserSince(snap, echo.from))) tab.firstEcho = undefined
  if (m?.logicalId) {
    identify(tab, m.logicalId)
    if (!patch || patch.meta) {
      const rows = (m.pendingOperations ?? []).filter(op => matchesSession(op, m.logicalId!))
      tab.pendingIds = new Set(rows.map(op => op.operationId))
      for (const op of rows) mergeOperation(tab, op, false)
      if (tab.receipt && !tab.pendingIds.has(tab.receipt.operationId) && rt(tab).submittingId !== tab.receipt.operationId) tab.receipt = undefined
      // A settled operation no longer waits for its native user item.
      const op = tab.firstEcho?.operationId
      if (op && !tab.pendingIds.has(op) && rt(tab).submittingId !== op) tab.firstEcho = undefined
      pruneOperations(tab)
    }
    tab.file = m.file || ''
  } else if (m?.file) tab.file = m.file
  // A split draft needs its local key until the session has its own identity.
  if (tab.creationReleased && identity(tab)) {
    tab.creationId = undefined
    tab.creationReleased = undefined
  }
  if (m?.cwd) tab.cwd = m.cwd
  const r = rt(tab)
  const working = !!m?.working?.active
  const waiting = (m?.dialogs?.length ?? 0) > 0
  // Only transitions on a live subscription mark a background tab unread.
  // The first snapshot after (re)subscribing establishes a new baseline.
  if (patch && sessions.activeId !== tab.id &&
      ((previous?.working?.active && !working) || (!previous?.dialogs?.length && waiting))) tab.unread = true
  const calm = !working && !waiting && !m?.busy && !m?.compacting
  if (!calm) r.calmSince = 0
  else if (!r.calmSince) {
    r.calmSince = Date.now()
    queueSweep()
  }
}

// ---- patches ----

function onPatch(p: Patch): void {
  const tab = tabBySession(p?.session)
  if (!tab) return
  if (tab.phase === 'subscribing') {
    const task = rt(tab).subToken
    if (!task?.buffer) return
    if (task.buffer.length < 128) task.buffer.push(p)
    else task.buffer = undefined
    return
  }
  if (tab.phase !== 'ready' || !tab.snapshot) return
  if (p.windowReset && p.revision <= tab.snapshot.revision) return
  const res = applyPatch(tab.snapshot, p)
  if (!res.ok) void resubscribe(tab)
  else setSnapshot(tab, res.snapshot, p)
}

// ---- sending ----

function restoreDraft(tab: Tab, text: string): void {
  tab.pending = ''
  tab.sending = false
  if (!text) return
  tab.draft = [text, tab.draft].filter(Boolean).join('\n')
}

function sendFailed(tab: Tab, text: string, e: unknown): void {
  restoreDraft(tab, text)
  if (errorCode(e) === Codes.Unknown) {
    toast('error', t('Send result unknown; not retried. Draft restored, check before sending again · ', '发送结果未知，未自动重发；草稿已恢复，请确认后再发送 · ') + errorMessage(e))
  } else {
    toast('error', t(`Send failed (${errorCode(e)}): `, `发送失败（${errorCode(e)}）：`) + errorMessage(e) + t(' · draft restored', ' · 草稿已恢复'))
  }
}

/**
 * send sends the text as a prompt. A draft becomes a session first
 * (session.new → session.subscribe → session.submit, strictly in order).
 * While the session is busy the message steers the run unless
 * \`behavior\` says otherwise. Returns false when nothing was sent.
 */
export async function send(id: string, text: string, opts: SendOptions = {}): Promise<boolean> {
  const tab = getTab(id)
  if (!tab) return false
  const images = opts.images?.length ? opts.images : undefined
  if (!text.trim() && !images) return false
  const refuse = (message: string) => {
    toast('warning', message)
    return false
  }
  if (!isOpen()) return refuse(t('Not connected to the daemon · not sent', '未连接 daemon · 未发送'))
  if (pinned.value && isDraft(tab)) return refuse(t('Reconnect to the workspace before starting a session', '请先重新连接工作区再新建会话'))
  if (tab.sending) return refuse(t('The previous message is still being sent', '上一条消息仍在发送'))
  if (!tab.session && tab.creationId && !tab.creationReleased && !tab.receipt) {
    return refuse(t('Start a separate blank session for a new request', '请另建空白会话以提交新请求'))
  }
  if (!tab.session && canOpen(tab)) return refuse(t('Opening the session, please wait', '正在打开会话，请稍候'))
  if (tab.session && tab.phase !== 'ready') return refuse(t('Syncing the session, please wait', '正在同步会话，请稍候'))
  const meta = tabMeta(tab)
  if (meta?.readOnly) return refuse(t('Read-only; cannot send', '只读，不能发送'))
  const name = /^\/(\S+)/.exec(text.trimStart())?.[1]
  const owner = name && rt(tab).commandOwners?.get(name)
  if (owner && sessionAction(tab, 'commands')?.key !== owner) {
    return refuse(t('Command unavailable for this session', '该会话当前不支持此命令'))
  }
  if (tab.receipt && uncertain(tab.receipt)) {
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
  // An idle next send shows its input until the native user item arrives.
  if (!meta?.busy && !opts.behavior) tab.firstEcho = { operationId: '', text, images, from: transcriptEnd(tab.snapshot) }
  return submitOperation(tab, text, { ...opts, images }, owner)
}

// Keep the same local tab (including edits and attachments). Reopen by ID
// with a new subscription so no source history or dialog crosses the boundary.
function followSubmission(tab: Tab, op: OperationStatus) {
  const target = op.targetLogicalId
  if (!target || !ownsSubmission(op)) return
  const r = rt(tab)
  const rollback = unsent(op) && r.provisional === op.operationId
  const delivered = op.state === 'failed' && (op.reason === 'turn_failed' || op.reason === 'interrupted')
  if (!rollback && !delivered && !['send_attempting', 'accepted', 'completed', 'unknown'].includes(op.state)) return
  // A backend can ask for approval before acknowledging the first message.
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
    const other = tabByLogicalId(destination)
    if (other) {
      // A reload may have seeded the new live handle before the receipt.
      if (other.id === sessions.activeId || other.draft || other.sending) {
        if (tab.id === sessions.activeId) activate(other.id)
        return
      }
      if (sessions.active.includes(other.id)) follow(tab)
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

// Keep recent high-water marks, but never evict a live or uncertain operation.
// In particular, accepted is still live until it leaves the daemon's pending list.
function pruneOperations(tab: Tab, latest?: string) {
  const known = tab.operations
  const pending = tab.pendingIds
  const live = pending?.size ?? 0
  if (!known || known.size <= live + 128) return
  const r = rt(tab)
  for (const [id, op] of known) {
    if (id === latest || pending?.has(id) || tab.receipt?.operationId === id || r.submittingId === id || r.receiptReads?.has(id)) continue
    if (uncertain(op) || (!terminal(op) && op.state !== 'accepted')) continue
    known.delete(id)
    if (known.size <= live + 64) break
  }
}

// A slower RPC reply must not regress a terminal event, even under pressure.
function pinReceipt(tab: Tab, id: string) {
  const reads = rt(tab).receiptReads ??= new Map()
  reads.set(id, (reads.get(id) ?? 0) + 1)
  return () => {
    const remaining = reads.get(id)! - 1
    if (remaining) reads.set(id, remaining)
    else {
      reads.delete(id)
      if (getTab(tab.id) === tab) pruneOperations(tab, id)
    }
  }
}

function mergeOperation(tab: Tab, op: OperationStatus, updateMembership = true) {
  // A target may have been auto-subscribed before the handoff receipt arrives.
  // Let the initiating view follow it before the target can consume its input.
  if (op.targetLogicalId === tab.logicalId && op.logicalId !== tab.logicalId) {
    const source = tabByLogicalId(op.logicalId)
    if (source && (source.receipt?.operationId === op.operationId || source.operations?.has(op.operationId)) && ownsSubmission(op)) tab = source
  }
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
  pruneOperations(tab, op.operationId)
  if (op.state === 'failed' && op.reason !== 'dequeued') toast('warning', failureMessage(op.reason))
  return op
}

const failureLabel = messages({
  interrupted: ['Turn interrupted (input delivered, not retried)', '轮次被中断（输入已送达，未重发）'],
  turn_failed: ['Turn failed (input delivered, not retried)', '轮次失败（输入已送达，未重发）'],
  handoff_credential_material: [
    'Required history may contain sensitive data. Nothing was sent. Switch back to continue or start a new session on the target backend.',
    '必要历史可能含敏感信息，未发送。可切回原后端继续，或在目标后端新建会话。',
  ],
  handoff_budget: ['Required history exceeds the handoff limit. Choose a model with more room or start a new session.', '必要历史超出交接容量，请选择上下文更大的模型或新建会话。'],
  handoff_model_window_unconfirmed: ['Cannot verify the target model’s context size. Check the model settings.', '无法确认目标模型的上下文大小，请检查模型配置。'],
  handoff_model_unconfirmed: ['Cannot verify the target model. Reopen the model menu to check available models.', '无法确认目标模型可用，请重新打开模型面板检查。'],
  unsupported_images: ['Choose a model that accepts images or remove the attachments.', '请选择支持图片的模型，或移除图片附件。'],
  handoff_image_readback_unsupported: ['The target cannot verify image attachments during handoff. Send text first.', '交接时无法核验图片附件，请先发送纯文字。'],
  handoff_unextractable_text: ['Required history has no usable text. Switch back or start a new session with the necessary context.', '必要历史中有无法提取的文字。可切回原后端，或新建会话补充上下文。'],
  source_tail_unverified: ['The source history may have changed. Check its latest messages before sending again.', '原会话末尾可能有变化，请核对最新消息后再发送。'],
  target_unverified: ['Cannot confirm the target session is ready. Switch back or start a new session on the target backend.', '无法确认目标会话已就绪。可切回原后端，或在目标后端新建会话。'],
  handoff_unverified: ['Cannot verify the handoff. Reopen the source session and check its history.', '交接准备未通过核验，请重新打开原会话并检查历史。'],
})

function failureMessage(reason?: string) {
  const key = reason === 'handoff_model_text_input_unconfirmed' ? 'handoff_model_unconfirmed' : reason
  return failureLabel(key) ?? t('Operation failed: ', '操作失败：') + routeLabel(reason)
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

// This view's own unconfirmed submit that the daemon has not listed (no reply
// or event). It is not membership: only a read-only lookup may be offered.
export function unlistedReceipt(tab: Tab) {
  const r = tab.receipt
  if (!r || !tab.logicalId || tab.sending || rt(tab).submittingId === r.operationId) return
  if (!matchesSession(r, tab.logicalId) || terminal(r) || !uncertain(r)) return
  if (tab.pendingIds?.has(r.operationId) || tab.missingReceipts?.has(r.operationId)) return
  const known = tab.operations?.get(r.operationId)
  return known && terminal(known) ? undefined : r
}

// Only the explicitly confirmed ID on the same connection may be acknowledged.
// No send, queue resume or creation is chained to this administrative receipt.
export async function acknowledgeReceipt(tab: Tab, id: string, generation: number) {
  const match = () => generation === connection.generation && getTab(tab.id) === tab && isOpen()
  if (!match() || (tab.receipt?.operationId === id && tab.receipt.state === 'acknowledged')) return
  const op = pendingOperations(tab).find(o => o?.operationId === id && canAcknowledge(o))
  if (!op || (tab.logicalId && !matchesSession(op, tab.logicalId))) return
  const unpin = pinReceipt(tab, id)
  try {
    const result = await call(Methods.OperationsAcknowledge, { operationId:id })
    if (!match() || result.operationId !== id || result.logicalId !== op.logicalId || result.state !== 'acknowledged') return
    if (mergeOperation(tab, result)?.state !== 'acknowledged') return
    persist()
    toast('info', t('Waiting ended; you can send once native history is verified', '已结束等待；原生历史通过核验后即可继续发送'))
  } catch (e) { if (match()) toast('warning', routeLabel(errorMessage(e))) }
  finally { unpin() }
}

function keepRecoveredDraft(tab: Tab) {
  separateDraft(tab)
  toast('info', t('Your unsent input is in a separate draft.', '原来未发送的内容已保留为独立草稿。'))
}

// A bound receipt confirms creation only. Another view can already own the
// target draft. Check before changing the key, which also moves attachments.
async function recoverCreation(tab: Tab, logicalId: string) {
  const target = { logicalId, cwd: tab.cwd }
  const key = identity(target)
  const existing = tabByLogicalId(logicalId)
  if (existing || recoverySlotTaken('drafts', key) || hasSessionImages(logicalId)) {
    keepRecoveredDraft(tab)
    openSession(target, true)
    return
  }
  const { creationId, projectCwd } = tab
  tab.logicalId = logicalId
  delete tab.projectCwd
  tab.creationId = undefined
  await reopen(tab, creationId)
  // A handle collision can return this tab to a separate draft.
  if (!tab.logicalId && projectCwd) tab.projectCwd = projectCwd
  if (getTab(tab.id) === tab) follow(tab)
}

export async function queryReceipt(tab: Tab, id = tab.receipt?.operationId) {
  const gen = connection.generation
  if (!id) return
  const before = tab.operations?.get(id)
  const unpin = pinReceipt(tab, id)
  const match = () => gen === connection.generation && getTab(tab.id) === tab
  try {
    const op = await call(Methods.OperationsGet, { operationId: id })
    if (!match() || op.operationId !== id) return
    const latest = mergeOperation(tab, op, false) // a lookup settles a body; it is not a pending list
    if (tab.creationId === id && !tab.creationReleased && !tab.logicalId) {
      if (latest?.state === 'not_written' || latest?.state === 'discarded_empty') releaseCreation(tab)
      else if (latest?.state === 'bound' && latest.logicalId) await recoverCreation(tab, latest.logicalId)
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
  } finally { unpin() }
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
    'history_unavailable','history_checkpoint_unverified','not_primary_store','unverified_identity','cwd_changed',
  ].includes(e.reason))
}

const creationCwd = (tab: Tab) => tab.cwd || chatCwd() || daemon.info?.defaultCwd || ''

async function createSessionForTab(
  tab: Tab,
  images: Image[] | undefined,
  check: () => void,
  setAttempting: (v: boolean) => void,
): Promise<ModelRoute> {
  const cwd = creationCwd(tab)
  const project = tab.projectCwd
  const checkDraft = () => {
    check()
    if (project && (pinned.value || !isDraft(tab) || tab.receipt || !tab.sending ||
        tab.projectCwd !== project || tab.cwd !== cwd)) {
      throw new Error(t('Worktree selection changed before sending', '发送前工作树选择已改变'))
    }
  }
  const staged = { ...tab.staged }
  persist()
  const catalog = await call(Methods.ModelsPreview, { cwd })
  checkDraft()
  const route = initialRoute(catalog, { staged })
  if (!route) {
    throw new Error(catalog.routes?.some(r => r.available) ? chooseModel() : `${noUsableModels()}. ${checkModelHost()}`)
  }
  if (images?.length && !route.images) throw new Error(t('This route cannot accept images', '该路由不支持图片'))
  if (project) {
    // A removed checkout may now be an ordinary directory. Verify the exact
    // sibling just before creation, independently of the browsing cache.
    const trees = (await refreshWorktrees(project, call))?.worktrees
    checkDraft()
    if (!Array.isArray(trees)) {
      throw localError(Codes.Unavailable, t('Could not verify the selected worktree', '无法核实选中的工作树'))
    }
    if (!trees.some((tree, i) => i > 0 && tree?.cwd === cwd)) {
      throw localError(Codes.NotFound, t('Selected worktree not found in this project', '未在此项目中找到选中的工作树'))
    }
  }
  const creationId = newOperationId()
  tab.creationReleased = false
  tab.creationId = creationId
  tab.receipt = { operationId: creationId, logicalId: '', state: 'creating', routeId: route.routeId }
  persist()
  setAttempting(true)
  const { session: info } = await call(Methods.SessionNew, {
    cwd, projectCwd: project, creationId, routeId: route.routeId, thinking: preferredThinking(route, staged.thinking) || undefined,
  })
  check()
  if (!info.logicalId || !info.session) throw new Error('missing creation identity')
  claimCreation(tab, info)
  tab.logicalId = info.logicalId
  delete tab.projectCwd
  tab.at = activity(info)
  tab.file = info.file || ''
  tab.session = info.session
  tab.staged = {}
  tab.creationId = undefined
  tab.receipt = undefined
  setAttempting(false)
  follow(tab)
  persist()
  await subscribeTab(tab)
  check()
  if (tab.snapshot?.meta.selectedRoute !== route.routeId || (info.selectionVersion ?? 0) !== (tab.snapshot.meta.selectionVersion ?? 0)) {
    throw new Error(t('Selection changed before the first send', '首发前选择已改变'))
  }
  return route
}

async function authenticateHistoryRoute(tab: Tab, m: SessionMeta, check: () => void): Promise<ModelRoute> {
  const session = tab.session
  const version = m.selectionVersion ?? 0
  const { routes } = await call(Methods.SessionModels, { session })
  check()
  const route = historyRoute(m, routes)
  const now = tab.snapshot?.meta
  if (!route || !now || tab.phase !== 'ready' || tab.session !== session || nextRoute(tab).routeId ||
      now.logicalId !== m.logicalId || now.bindingEpoch !== m.bindingEpoch || now.thinking !== m.thinking ||
      historyRoute(now, routes)?.routeId !== route.routeId || (now.selectionVersion ?? 0) !== version) {
    throw new Error(t('Select an available model before sending', '请先选择可用模型再发送'))
  }
  return route
}

async function waitSubmitCatalog(tab: Tab, m: SessionMeta, key: string, routeId: string, required: boolean, check: () => void) {
  const staged = tab.staged
  const result = await (pendingPreview(tab) ?? loadPreview(tab))
  check()
  const now = tabMeta(tab)
  if (key !== previewKey(tab) || tab.phase !== 'ready' || !now || now.logicalId !== m.logicalId ||
      now.selectionVersion !== m.selectionVersion || now.selectedThinking !== m.selectedThinking ||
      tab.staged !== staged || nextRoute(tab).routeId !== routeId) {
    throw new Error(t('Selection changed before sending', '发送前选择已改变'))
  }
  if (required && !result) throw new Error(chooseModel())
  return previews.value[key]
}

async function submitOperation(tab: Tab, text: string, { images, behavior, onSubmit }: SendOptions, commandOwner?: string): Promise<boolean> {
  const gen = connection.generation
  const check = () => {
    if (getTab(tab.id) !== tab || gen !== connection.generation || !isOpen()) throw new Error('connection changed')
  }
  let attempting = false
  let submitted = ''
  try {
    let model = tab.session ? undefined : await createSessionForTab(tab, images, check, v => { attempting = v })
    const m = tab.snapshot?.meta
    let { routeId, thinking } = nextRoute(tab)
    // For imported sessions, authenticate the native route at send time.
    if (m && !routeId && m.logicalId && m.logicalId === tab.logicalId && m.model?.id && !behavior) {
      model = await authenticateHistoryRoute(tab, m, check)
      routeId = model.routeId
      thinking = m.thinking
    }
    if (!routeId || !m?.logicalId || m.logicalId !== tab.logicalId || tab.phase !== 'ready') {
      throw new Error(t('Choose a route before sending', '发送前请选择路由'))
    }
    const intent = behavior ?? 'next'
    // Images and thinking are declarations of the actual submission route,
    // including steering. A plain text send does not require a new lookup.
    if (!model) {
      const key = previewKey(tab)
      const required = !!(images || thinking)
      let catalog = previews.value[key]
      const pending = pendingPreview(tab)
      if ((required && (!catalog || pending)) || (intent === 'next' && !catalog && pending)) {
        catalog = await waitSubmitCatalog(tab, m, key, routeId, required, check)
      }
      model = catalog?.routes?.find(r => r.routeId === routeId)
      // Restored local preferences may predate the catalog. Never rewrite
      // a peer's explicit shared selection to an unrelated default.
      if (tab.staged.routeId && model?.available && thinking) thinking = preferredThinking(model, thinking)
    }
    if (tabMeta(tab)?.readOnly || (commandOwner && sessionAction(tab, 'commands')?.key !== commandOwner)) {
      throw new Error(t('Session permissions changed before sending', '发送前会话权限已改变'))
    }
    if (images && (!model?.available || model.routeId !== routeId || !model.images)) {
      throw new Error(t('This route cannot accept images', '该路由不支持图片'))
    }
    if (thinking && (!model?.available || model.routeId !== routeId || !model.thinking?.includes(thinking))) {
      throw new Error(t('Cannot confirm this thinking level for the selected route', '所选路由未确认支持该思考档位'))
    }
    const speed = intent === 'next' && model?.routeId === routeId ? preferredSpeed(model) : undefined
    const operationId = newOperationId()
    tab.receipt = { operationId, logicalId: m.logicalId, routeId, state: 'send_attempting' }
    submitted = operationId
    rt(tab).submittingId = operationId
    if (tab.firstEcho?.operationId === '') tab.firstEcho.operationId = operationId
    // An idle send may be queued by the daemon while the backend briefly settles;
    // capture before merging, since a queued receipt clears firstEcho.
    const idleSend = tab.firstEcho?.operationId === operationId
    keepQueued(tab.receipt, text, images)
    tab.pending = ''
    onSubmit?.()
    persist()
    attempting = true
    const membership = tab.pendingIds
    const op = await call(Methods.SessionSubmit, { speed, operationId, routeId, localRoute: true, thinking: thinking ?? '', expectedSelectionVersion: m.selectionVersion ?? 0, session: tab.session, intent, text, images })
    check()
    if (op.logicalId !== m.logicalId || op.operationId !== operationId) throw new Error('receipt identity mismatch')
    attempting = false
    const latest = mergeOperation(tab, op, membership === tab.pendingIds)
    if (latest?.state === 'queued') {
      if (!idleSend) toast('info', t('Queued for the next turn', '已排入下轮队列'))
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
      } else sendFailed(tab, text, e)
      persist()
    }
    return false
  } finally {
    if (submitted && getTab(tab.id) === tab && rt(tab).submittingId === submitted) rt(tab).submittingId = undefined
  }
}

/** Stop the run shown at invocation; never retry against a newer binding. */
export async function abort(id: string): Promise<void> {
  const tab = getTab(id)
  if (!tab?.session) return
  const epoch = tab.snapshot?.meta.bindingEpoch
  const ref = { session: tab.session, ...(epoch !== undefined && { bindingEpoch: epoch }) }
  try {
    const accepted = pendingOperations(tab).filter(op => op.state === 'accepted')
    const op = accepted.length === 1 ? accepted[0] : undefined
    await call(Methods.SessionAbort, { ...ref, ...(op?.operationId && !uncertain(op) && { operation: op.operationId }) })
  } catch (e) {
    if (e instanceof MoguError && e.code === Codes.Unavailable && (e.reason === 'stale_binding' || e.reason === 'stale_operation')) {
      toast('info', t('The run changed; nothing was stopped.', '运行已变化，未停止任何内容。'))
      return
    }
    toast('error', t('Abort failed: ', '中止失败：') + errorMessage(e))
  }
}

// ---- persistence ----

/** Saved drafts of sessions not loaded (by logical ID) and of New sessions (by directory). */
const stash = shallowReactive({
  drafts: {} as Record<string, SavedDraft>, fresh: {} as Record<string, SavedDraft>,
  checkouts: new Map<string, string[]>(),
})

export function draftCheckouts(project: string): string[] {
  return stash.checkouts.get(project) ?? []
}

// Keep only paths for the picker. A selection must read the latest text from
// storage; another page may already have sent or cleared a listed draft.
function indexCheckouts(saved: SavedViews | null) {
  const paths = new Map<string, string[]>()
  for (const { project, data } of saved?.alternates ?? []) {
    if (!paths.has(project)) paths.set(project, [])
    paths.get(project)!.push(data.worktree ?? project)
  }
  for (const [project, data] of Object.entries(saved?.fresh ?? {})) {
    const local = previousViews?.fresh[project]
    if (data.draft.trim() && !data.receipt && (!local || local.worktree !== data.worktree)) {
      paths.set(project, [...paths.get(project) ?? [], data.worktree ?? project])
    }
  }
  stash.checkouts = paths
}

// Reading the indicator on Home must not open a tab or consume a saved draft.
export const hasWorkspaceDraft = computed(() => {
  if (pinned.value) return pinned.value.hasDraft
  const cwd = workspace.cwd
  const tab = projectDraft(cwd)
  return !!(tab ? tab.draft : stash.fresh[cwd]?.draft) || hasDraftImages(cwd) || draftCheckouts(cwd).length > 0
})

// Another page may have claimed this slot while session.new was pending.
function recoverySlotTaken(kind: 'drafts' | 'fresh', key: string) {
  if (stash[kind][key]) return true
  const saved = decodeViews(loadPref<unknown>('views', null, 'daemon'))
  if (!saved) return true // Keep a separate draft until storage can be read again.
  const data = saved[kind][key]
  if (data) stash[kind][key] = data
  return !!data
}

function takeSaved(map: Record<string, SavedDraft>, key: string): SavedDraft | undefined {
  const v = map[key]
  delete map[key]
  return v
}

let restoring = false
let previousViews: SavedViews | null = null
// On quota or private-mode failures keep the latest views for up to eight daemons.
const unsavedViews = new Map<string, { base: SavedViews | null; local: SavedViews; removed?: Set<string> }>()

function savedDraft(tab: Tab, previous?: SavedDraft): SavedDraft {
  const worktree = tab.projectCwd && !tab.creationId && !tab.logicalId ? tab.cwd : undefined
  return projectSavedDraft(tab, routeOwner, previous, worktree)
}

function persist(removed?: Set<string>, pick?: { project: string; cwd: string }): SavedDraft | undefined {
  if (restoring || !connection.url || !daemon.info) return
  const creations: NonNullable<SavedViews['creations']> = []
  const drafts = { ...stash.drafts }
  const fresh = { ...stash.fresh }
  for (const tab of sessions.tabs) {
    const key = identity(tab)
    if (!key && tab.creationId) {
      const data = savedDraft(tab, previousViews?.creations?.find(c => c.id === tab.creationId)?.data)
      if (hasDraft(data) || hasCreationImages(tab.creationId)) {
        creations.push({ cwd: tab.cwd, projectCwd: tab.projectCwd, id: tab.creationId, released: tab.creationReleased, data })
      }
      continue
    }
    const name = key || draftProject(tab)
    if (!key && projectDraft(name) !== tab) continue
    const data = savedDraft(tab, key ? previousViews?.drafts[key] : previousViews?.fresh[name])
    const target = key ? drafts : fresh
    if (hasDraft(data)) target[name] = data
    else delete target[name]
  }
  const views: SavedViews = {
    v: 2,
    logicalTabs: sessions.tabs.filter(x => x.logicalId && (x.id === sessions.activeId || x.receipt))
      .map(x => ({ logicalId: x.logicalId!, cwd: x.cwd, file: x.file || undefined })),
    viewed: activeTab.value?.logicalId,
    draftViewed: isDraft(activeTab.value) || undefined,
    creations,
    drafts: newestDrafts(drafts),
    fresh: newestDrafts(fresh),
  }
  // Retry all local edits since the last successful write on quota recovery.
  const pending = unsavedViews.get(connection.url)
  const base = pending ? pending.base : previousViews
  if (pending?.removed) {
    for (const key of pending.removed) (removed ??= new Set()).add(key)
  }
  const merged = mergeSavedViews(base, views, loadPref<unknown>('views', null, 'daemon'), removed)
  const selected = pick && selectSavedDraft(merged, pick.project, pick.cwd)
  previousViews = views
  if (!tryWriteJSON(prefKey('views', 'daemon'), merged)) {
    remember(unsavedViews, connection.url, { base, local: views, removed }, 8)
    return
  }
  unsavedViews.delete(connection.url)
  if (selected && pick) views.fresh[pick.project] = selected
  indexCheckouts(merged)
  return selected
}

/** Restore this page's tabs on a switch; reload only the viewed session and pending operations. */
function restore(info: DaemonInfo): void {
  restoring = true
  try {
    const saved = decodeViews(unsavedViews.get(connection.url)?.local ?? loadPref<unknown>('views', null, 'daemon'))
    previousViews = saved
    indexCheckouts(saved)
    stash.drafts = { ...saved?.drafts }
    stash.fresh = { ...saved?.fresh }
    for (const {cwd, projectCwd, id, released, data} of saved?.creations ?? []) {
      addTab({ cwd, ...(projectCwd && { projectCwd }), creationId: id, creationReleased: released }, data)
    }
    // Older clients stored an unresolved creation in the unique project slot.
    for (const [cwd, data] of Object.entries(stash.fresh)) {
      if (!data.receipt || !['creating','create_unknown'].includes(data.receipt.state)) continue
      delete stash.fresh[cwd]
      addTab({ ...draftLocation(cwd, data), creationId: data.receipt.operationId }, data)
    }
    const host = [...activeHosts.values()].find(h => h.url === connection.url)
    const list = host?.list
    cache = list?.cache ?? new ActiveCache(connection.url)
    if (host && list) {
      host.list = undefined
      checkInstance(list, info)
      for (const [key, status] of list.dismissed) dismissedWork.set(key, status)
      for (const row of list.rows) {

        const viewed = workKey(row) === list.viewed
        // Reopen saved identities, never a stale background handle. A
        // handle-only session is usable only in this same daemon process.
        const tab = addTab({
          logicalId: row.logicalId, file: row.file, cwd: row.cwd,
          session: viewed && !identity(row) ? row.session : '', phase: 'parked',
          summary: viewed ? undefined : row.live,
          listTitle: row.title || undefined, unread: row.unread, at: row.at,
        }, takeSaved(stash.drafts, identity(row)))
        follow(tab)
        if (viewed) {
          sessions.activeId = tab.id
          tab.unread = false
        }
      }
    }
    for (const ref of saved?.logicalTabs ?? []) {
      // Older views saved the entire Active list. Recover pending receipts
      // without displaying their idle sources or replaying any submission.
      const viewed = !list && ref.logicalId === saved?.viewed
      const key = identity(ref)
      if ((!viewed && !stash.drafts[key]?.receipt) || tabByLogicalId(ref.logicalId)) continue
      const tab = addTab({ ...ref, phase: 'parked' }, takeSaved(stash.drafts, key))
      if (viewed) {
        follow(tab)
        sessions.activeId = tab.id
      }
    }
  } finally {
    restoring = false
  }
}

// ---- wiring ----

/** installSessionStore wires events and reconnect handling (idempotent). */
export const installSessionStore = once(() => {
  watch([initialLive, () => connection.generation, () => connection.state, () => daemon.historyVersion,
    () => activeTabs.value.map(tab => tab.logicalId).join('\0')], (_, __, cleanup) => {
    if (!initialLive.value || !isOpen()) return
    let current = true
    const timer = setTimeout(() => void refreshTabTitles(() => current), 150)
    cleanup(() => { current = false; clearTimeout(timer) })
  })

  // A handle may acquire its stable ID in a snapshot or a creation reply.
  watch(() => activeTabs.value.map(tab => tab.snapshot?.meta.hidden ? '' : tab.logicalId).join('\0'), () => syncActive())

  // Wait for the initial live handles and restored drafts. Follow later transitions
  // too: work may start in another client while this page stays open.
  watch(() => daemon.info && initialLive.value && daemon.live, (list) => {
    if (!list || !isOpen() || !cache) return
    const work = list.filter(isLiveWork)
    const reminders = new Set(dismissedWork.keys())
    pruneDismissed(dismissedWork, work)
    for (const tab of activeTabs.value) {
      const s = tabLive(tab)
      if (s?.hidden) {
        const index = sessions.active.indexOf(tab.id)
        if (index >= 0) sessions.active.splice(index, 1)
        continue
      }
      if (s?.logicalId && !tab.logicalId) identify(tab, s.logicalId)
      if (!tab.summary) continue
      if (s && showWork(s, dismissedWork)) {
        tab.summary = s
        tab.file = s.file || tab.file
        tab.at = activity(s) || tab.at
      } else if (identity(tab) && !reminders.has(workKey(tab.summary))) {
        tab.listTitle = liveTitle(tab.summary)
        tab.summary = undefined
        tab.unread = true
      } else removeTab(tab.id)
    }
    const before = sessions.active.length
    let slots = MAX_BACKGROUND - sessions.tabs.filter(tab => tab.id !== sessions.activeId && tab.session).length
    for (const s of work) {
      if (s.hidden || !showWork(s, dismissedWork)) continue
      const tab = liveTab(s)
      if (!tab?.session && (slots <= 0 || s.phase === Phases.Starting || dismissedWork.has(workKey(s)))) {
        const row = tab ?? addTab({
          logicalId: s.logicalId, cwd: s.cwd || '', file: s.file || '', phase: 'parked', at: activity(s),
        }, takeSaved(stash.drafts, identity(s)))
        if (row.phase === 'parked') row.summary = s
        follow(row)
        continue
      }
      const needsWindow = !tab?.session
      const opened = openSession(s, true)
      if (needsWindow && opened?.session) slots--
    }
    // A single push can announce a whole group. Prepend that group in
    // daemon order, not in reverse order of the individual unshifts.
    const added = sessions.active.length - before
    if (!cache.started) firstActive(cache)
    else if (added > 1) sessions.active.splice(0, added, ...sessions.active.slice(0, added).reverse())
    syncActive(list.flatMap(s => s.hidden && s.logicalId ? [s.logicalId] : []))
    queueSweep() // the final idle live update may arrive after the last patch
  })
  onEvent(Events.SessionOperationChanged, op => {
    const tab = (op.targetLogicalId && tabByLogicalId(op.targetLogicalId)) || tabByLogicalId(op.logicalId)
      || sessions.tabs.find(x => x.operations?.has(op.operationId))
    if (!tab) return
    mergeOperation(tab, op)
  })
  onEvent(Events.SessionPatch, onPatch)
  onEvent(Events.SessionClosed, (v) => {
    const tab = tabBySession(v?.session)
    if (!tab) return
    if (v.reason !== 'history_too_large') return lost(tab)
    // The daemon ended this subscription, not the underlying session.
    cancelSubscription(rt(tab))
    tab.phase = 'sync-failed'
    toast('error', t('Session history is too large', '会话历史过大') + ' (history_too_large)')
  })
  onEvent(Events.SessionEditor, (v) => {
    const tab = tabBySession(v?.session)
    if (tab && (tab.snapshot?.meta.bindingEpoch ?? 0) <= 1) tab.draft = v.text ?? ''
  })

  onReady((info, { restarted, first }) => {
    if (first) restore(info)
    let gone = 0
    for (const tab of [...sessions.tabs]) {
      const viewed = tab.id === sessions.activeId
      if (tab.receipt) void queryReceipt(tab)
      if (viewed && canOpen(tab)) { void reopen(tab); continue }
      if (tab.phase === 'parked' && !tab.session) continue
      if (tab.session && !restarted) {
        void resubscribe(tab)
      } else if (tab.session && !identity(tab)) {
        if (tab.draft.trim() || tab.pending) gone++
        lost(tab, true)
      } else if (canOpen(tab)) {
        release(tab, true)
      }
    }
    // No viewed session means Home unless this daemon last showed a project draft.
    if (first && !activeTab.value && previousViews?.draftViewed && !pinned.value) newDraft()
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
    cache = undefined
    dismissedWork.clear()
    runtime.clear()
    readonlyViewports.clear()
    stash.drafts = {}
    stash.fresh = {}
    stash.checkouts = new Map()
  })

  // The connection dropped: subscriptions ended with it; check again once ready.
  watch(
    () => connection.state,
    (state) => {
      if (state === 'open') return
      stopSweep()
      for (const tab of sessions.tabs) tab.actionVersions = null
      runtime.forEach(cancelSubscription)
    },
    { flush: 'sync' },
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
    chatCwd,
    (cwd) => {
      if (!cwd) return
      const tab = activeTab.value
      for (const d of sessions.tabs) {
        if (!isDraft(d) || d.creationId || d.sending || d.cwd || projectDraft(cwd)) continue
        // Input entered before project discovery was never aimed at a saved checkout.
        if (stash.fresh[cwd]?.worktree && (hasDraft(savedDraft(d)) || hasDraftImages(d.cwd))) {
          separateDraft(d)
          d.cwd = cwd
          continue
        }
        const saved = takeSaved(stash.fresh, cwd)
        if (saved && !d.draft.trim()) {
          Object.assign(d, draftLocation(cwd, saved))
          d.draft = saved.draft
          d.receipt = saved.receipt
          if (saved.staged) d.staged = { ...saved.staged, ...d.staged }
        } else d.cwd = cwd
      }
      if (tab && isDraft(tab) && !tab.sending && draftProject(tab) !== cwd) newDraft(cwd)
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
    () => [sessions.activeId, sessions.tabs.map(t => [
      t.logicalId, t.session, t.file, t.cwd, t.projectCwd, t.draft, t.pending, t.creationId,
      t.receipt?.operationId, t.receipt?.state, t.receipt?.seq, t.receipt?.reason,
      t.staged.routeId, t.staged.thinking,
    ])],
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
})

/** For tests: the patches buffered while a view subscribes. */
export function _bufferedPatches(id: string): Patch[] {
  const tab = getTab(id)
  return tab ? rt(tab).subToken?.buffer?.slice() ?? [] : []
}
