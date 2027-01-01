import { computed, nextTick, markRaw, reactive, shallowReactive, watch, watchSyncEffect } from 'vue'
import { activeHosts, activity, checkInstance, isLiveWork, lookupSummaries, workKey, workStatus, type ParkedList, type ParkedRow } from './active'
import { timeOf } from '@/lib/working'
import { once } from '@/lib/once'
import { applyPatch, normalizeSnapshot } from '@/protocol/apply'
import { Codes, Events, Methods, Phases } from '@/protocol/types'
import { forgetSubmission, keepSubmission, submissionIds, resolveSubmission, restoreInput, restoreUnconfirmed } from './submissions'
import { advances, bindingKey, terminal, routeLabel, checkModelHost, chooseModel, identity, matchesSession, newOperationId, noUsableModels, routeOwner, submissionRoute, uncertain } from './routes'
import type { ActionTarget, DaemonInfo, SessionInfo, SessionSummary, OperationStatus, Image, Patch, SessionActions, Snapshot } from '@/protocol/types'
import { LocalCodes, MoguError, errorCode, errorMessage, localError } from '@/protocol/errors'
import { messages, t } from '@/lib/i18n'
import { knownSummaryTitle, messageTitle, oneLine, pickTitle, plainLines, trimDir, type TitleSource } from '@/lib/format'
import { localId } from '@/lib/id'
import { remember } from '@/lib/recent'
import { tryWriteJSON } from '@/lib/storage'
import { call, connection, isOpen, onEvent, onLeave, onReady, onReset } from './connection'
import { daemon, initialLive, liveByLogicalId, liveSession, ownerBackendOf, pluginCommands, wasPluginCommand } from './daemon'
import { loadPref, prefKey } from './prefs'
import { decodeViews, delegatedDraftId, hasDraft, mergeSavedViews, newestDrafts, projectSavedDraft, type SavedDraft, type SavedViews, type Staged } from './sessionViews'
export { MAX_SAVED_DRAFTS, type Staged } from './sessionViews'
import { attachmentKey, clearDraftImages, editorImages, forgetSessionImages, hasDraftImages, memoryImages, moveToDraft, updateImages } from './attachments'
import { toast, ui } from './ui'
import { chatCwd, pinned, selectProject, setCwd } from './workspace'

const VIEWS_KEY = 'views:v3'

/**
 * The sessions this page has looked at, and its daemon-wide New session
 * draft. There are no tabs to open or close: the sidebar lists sessions,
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
 * Unknown delivery and definite refusal both restore the local draft.
 * Neither triggers a retry.
 *
 * Background subscriptions: a session keeps its subscription after the user
 * looks elsewhere while it runs, waits for an answer, has a message on its
 * way or has no file yet. Otherwise it is kept IDLE_KEEP_MS after it was left
 * (or became idle, whichever is later) so switching back is instant, and at
 * most MAX_BACKGROUND loaded sessions stay subscribed in the background (the
 * idle one seen longest ago goes first). Releasing only unsubscribes (never
 * session.close) and parks the view independently of the writer's idle timer. Its
 * draft, attachments and fold choices stay, and viewing it again reopens it
 * by logical ID. Each daemon has one editable New session draft; it becomes a
 * listed session with its first send.
 *
 * Only the current conversation reopens on reload. History is paged separately;
 * the live feed supplies working and waiting sessions, even beyond that history.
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
  /** In-memory only: detached from the single New session draft slot. */
  isolated?: boolean
  /** Destination backend pinned by explicit session.handoff before session creation. */
  handoffBackend?: string
  /** True while the unsent composer draft carries an explicit handoff context. */
  handoff?: boolean
  /** True while the in-flight pending input carries an explicit handoff context. */
  pendingHandoff?: boolean
  logicalId?: string
  delegatedBy?: string
  /** Owning backend instance ID retained for parked/opening views. */
  source?: string
  // Last unresolved client request, persisted before its first write.
  receipt?: OperationStatus
  /** In-memory summary for a parked tab in another project. */
  listTitle?: TitleSource
  /** Unsubscribed live row (starting or beyond the warm subscription budget). */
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
  /** Session owner retained across release, independent of the draft send target. */
  sessionProjectCwd?: string
  phase: TabPhase
  /** Latest snapshot (immutable, not deeply reactive). */
  snapshot: Snapshot | null
  /** Per-grant stamps; null until the dropped subscription is replaced. */
  actionVersions?: Partial<Record<keyof SessionActions, number>> | null
  /** Retire a requested preview even if the same checkout and backend are selected again. */
  previewKey?: string
  previewVersion?: number
  /** Composer text. */
  draft: string
  /** Editor text held until the submission is registered for recovery. */
  pending: string
  /** Display only. Never saved as a draft or used to recover a send. */
  echoes: Map<string, { text: string; images?: Image[]; submitted: boolean; runId?: string }>
  sending: boolean
  /** Finished, or began waiting for an answer, while viewed elsewhere. */
  unread: boolean
  staged: Staged
}

export interface SendOptions {
  images?: Image[]
}

export const sessions = reactive({
  tabs: [] as Tab[],
  activeId: '',
})

export const activeTab = computed<Tab | null>(() => getTab(sessions.activeId) ?? null)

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
  subToken?: { buffer?: Patch[], cancelWait?: () => void }
  inFlight?: Promise<Snapshot>
  recoverAfter?: number
  openToken: number
  creatingImages?: Image[]
  submittingId?: string
  /** Only this view's live sends can produce an uncertainty notice, once. */
  awaitingOutcome: Set<string>
  receiptReads?: Map<string, { generation: number; promise: Promise<void> }>
  commandOwners?: Map<string, string>
  wakingCommand?: boolean

  /** When the user last left this view (ms); 0 while viewed. */
  leftAt: number
  /** Since when the session is idle (ms); 0 while it runs or waits. */
  calmSince: number
}
const runtime = new Map<string, Runtime>()
function rt(tab: Tab): Runtime {
  let r = runtime.get(tab.id)
  if (!r) {
    r = { openToken: 0, leftAt: 0, calmSince: 0, awaitingOutcome: new Set() }
    runtime.set(tab.id, r)
  }
  return r
}

// A session can acquire its first durable ID or a new subscription handle
// without changing its view. A handoff to another logical session cannot.
const MAX_READONLY_VIEWPORTS = 64
const readonlyViewports = new Map<string, SessionViewport>()
export function sessionViewport(tab: Tab | null, key = ''): SessionViewport {
  const create = (): SessionViewport => shallowReactive({ following: true, unseen: false, scrollTop: 0 })
  if (!tab) {
    if (!key) return create()
    const vp = readonlyViewports.get(key) ?? create()
    remember(readonlyViewports, key, vp, MAX_READONLY_VIEWPORTS)
    return vp
  }
  const r = rt(tab)
  if (!r.viewport || (r.viewport.logicalId && r.viewport.logicalId !== tab.logicalId)) r.viewport = create()
  r.viewport.logicalId = tab.logicalId
  return r.viewport
}

// ---- queries ----

export const getTab = (id: string) => (id ? sessions.tabs.find(tab => tab.id === id) : undefined)
export const tabBySession = (id: string) => (id ? sessions.tabs.find(tab => tab.session === id) : undefined)
export const tabByLogicalId = (id: string) => (id ? sessions.tabs.find(tab => tab.logicalId === id) : undefined)

/** Resolves a tab's live daemon entry by logical ID or active/summary handle. */
export function tabLive(tab: Pick<Tab, 'logicalId' | 'session' | 'summary'>): SessionInfo | undefined {
  if (tab.logicalId) return liveByLogicalId(tab.logicalId)
  const session = tab.summary?.session || tab.session
  return session ? liveSession(session) : undefined
}

function owningProject(tab: Tab, live = tabLive(tab)) {
  return tab.snapshot?.meta?.projectCwd || live?.projectCwd || tab.summary?.projectCwd || tab.sessionProjectCwd || tab.projectCwd
}

export function tabProjectCwd(tab: Tab): string {
  return owningProject(tab) || tab.cwd
}

// Actions belong to the subscribed native owner, never the model staged for
// the next send. A new subscription or a revoked grant retires old callbacks.
let actionVersion = 0
export function sessionAction(tab: Tab | null | undefined, name: keyof SessionActions) {
  if (name === 'commands' && tab?.snapshot?.meta.phase !== 'live') return
  return ownerGrant(tab, name)
}

function ownerGrant(tab: Tab | null | undefined, name: keyof SessionActions) {
  const meta = tab?.snapshot?.meta
  if (meta?.actions?.[name] !== true) return
  if (!tab?.session || tab.phase !== 'ready' || connection.state !== 'open' || tab.actionVersions === null ||
      !meta.phase || meta.session !== tab.session || meta.readOnly) return
  if (meta.logicalId && tab.logicalId && meta.logicalId !== tab.logicalId) return
  if (name === 'compactInstructions' && meta.actions?.compact !== true) return
  const target = { bindingEpoch: meta.bindingEpoch ?? 0, phase: meta.phase }
  const key = JSON.stringify([connection.generation, tab.actionVersions?.[name], tab.id, tab.session, tab.logicalId, meta.logicalId, meta.source, target])
  return { key, params: { session: tab.session, target } }
}

export function isBusy(tab: Tab | null | undefined): boolean {
  const m = tab?.snapshot?.meta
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
  if (tab.pending || tab.echoes?.size || tab.snapshot?.meta?.dialogs?.length || tab.snapshot?.meta?.busy) return false
  if (isDraft(tab)) return true
  return tab.phase === 'ready' && transcriptEnd(tab.snapshot) === 0 &&
    !pendingOperations(tab).some(op => op.state === 'send_attempting')
}

function tabTitleSource(tab: Tab, fallback?: TitleSource) {
  return pickTitle(tab.snapshot?.meta, tabLive(tab), tab.summary, fallback)
}

// A retained row can fill a newly opened tab but must not undo a rename.
// Even fresh native history can predate the last live update.
export function rememberHistoryRow(row: SessionSummary, tab: Tab | undefined, fresh = true) {
  if (!tab && row.file) tab = sessions.tabs.find(t => !isDraft(t) && !t.logicalId && (t.snapshot?.meta?.file || t.file) === row.file)
  if (!tab || (tab.logicalId && row.logicalId && tab.logicalId !== row.logicalId)) return
  tab.at = activity(row, tab.at)
  if (row.title && (!tab.listTitle || (fresh && row.indexName)) && !tabTitleSource(tab)?.indexName) {
    tab.listTitle = pickTitle(row)
  }
}

function echoTitle(tab: Tab): string {
  return transcriptEnd(tab.snapshot) ? '' : messageTitle(tab.echoes?.values().next().value?.text || tab.pending)
}

function hasUnresolvedInput(tab: Tab): boolean {
  return !!(tab.sending || tab.pending || tab.receipt || tab.pendingIds?.size ||
    (tab.logicalId && submissionIds(tab.logicalId).length))
}

const queryTitles = (logicalIds: string[]) => call(Methods.SessionsList, { indexed: true, logicalIds })

// Resolve restored tabs across projects without opening or subscribing to them.
async function refreshTabTitles(current: () => boolean) {
  const missing = new Map<string, Tab>()
  for (const tab of sessions.tabs) {
    if (!tab.logicalId || tab.delegatedBy || tab.summary || tab.snapshot?.meta?.hidden || tabTitleSource(tab)) continue
    const live = liveByLogicalId(tab.logicalId)
    if (live?.hidden || isLiveWork(live) || rt(tab).titleVersion === daemon.historyVersion) continue
    missing.set(tab.logicalId, tab)
  }
  const ids = [...missing.keys()]
  for (let i = 0; i < ids.length && current(); i += 200) {
    const logicalIds = ids.slice(i, i + 200)
    const result = await lookupSummaries(queryTitles, logicalIds)
    if (!current()) return
    if (!result) continue
    for (const id of logicalIds) {
      const tab = missing.get(id)!
      if (getTab(tab.id) !== tab || tab.logicalId !== id) continue
      const row = result.found.get(id)
      if (row) {
        if (row.delegatedBy) tab.delegatedBy = row.delegatedBy
        if (row.projectCwd) tab.sessionProjectCwd = row.projectCwd
        rememberHistoryRow(row, tab)
        if (knownSummaryTitle(row) || result.complete) rt(tab).titleVersion = daemon.historyVersion
      } else if (result.complete && tab.phase === 'parked' && !tab.session && !hasUnresolvedInput(tab)) {
        // A live session may not have published its first history entry yet.
        if (!liveByLogicalId(id)) closeSession(tab.id)
      }
    }
  }
}

export function tabTitle(tab: Tab): string {
  const title = tabTitleSource(tab, tab.listTitle)?.title || echoTitle(tab)
  if (title) return title
  if (tab.logicalId) return t('Untitled session', '未命名会话')
  const file = tab.file
  return file ? oneLine(file.replace(/^.*[\\/]/, '')) : t('New session', '新会话')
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
    handoff: saved?.handoff || undefined,
    pending: '',
    echoes: new Map(),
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
  if (tab.phase === 'parked') wake(tab)
  queueSweep()
}

/** Drop a retired or archived view, not its conversation or unsent text. */
export function closeSession(id: string): void {
  const tab = getTab(id)
  if (!tab || isDraft(tab)) return
  preserveSendingInput(tab)
  const key = identity(tab)
  if (key) {
    const data = savedDraft(tab, previousViews?.drafts[key])
    if (hasDraft(data)) stash.drafts[key] = data
  }
  if (!key && pinned.value) parkGuestInput(tab)
  removeTab(id)
}

// A guest connection may only send to existing sessions. Leave the composer
// without a target until the daemon store restores the workspace connection.
function fallbackDraft() {
  if (!pinned.value && !activeTab.value) newDraft()
}

export function draftProject(tab: Tab): string {
  return tab.projectCwd || tab.cwd
}

// The single New session draft slot excludes detached in-flight/recovered drafts.
const freshDraft = computed(() => sessions.tabs.find(tab => isDraft(tab) && !tab.isolated))
export const recoveredDrafts = computed(() => sessions.tabs.filter(tab => tab.isolated && isDraft(tab) && editable(tab)))

export function discardRecoveredDraft(tab: Tab): void {
  if (!recoveredDrafts.value.includes(tab)) return
  memoryImages.delete(attachmentKey(tab))
  removeTab(tab.id)
}

function editable(tab: Tab) {
  return tab.phase === 'draft' && !tab.file && !tab.pending && !tab.sending && !tab.receipt
}

/** Only an idle workspace draft may accept worktree changes and plugin insertions. */
export const sharedDraft = computed(() => {
  const tab = activeTab.value
  return !pinned.value && tab && tab === freshDraft.value && editable(tab) &&
    !tab.snapshot && !tab.echoes.size && !pendingOperations(tab).length ? tab : null
})

export function setDraftWorktree(tab: Tab, cwd: string): boolean {
  const project = draftProject(tab)
  if (!project || !cwd.trim() || freshDraft.value !== tab || !editable(tab)) return false
  if (cwd !== project) tab.projectCwd = project
  else delete tab.projectCwd
  tab.cwd = cwd
  return true
}

function targetProject(tab: Tab, cwd: string) {
  if (!cwd || draftProject(tab) === cwd) return
  // The request and its input still belong to the original checkout even
  // when New isn't opened until after session.new has failed.
  if (tab.sending) tab.isolated = true
  if (!editable(tab)) return
  delete tab.projectCwd
  tab.cwd = cwd
}

function ensureDraft(cwd: string): Tab {
  const current = freshDraft.value
  if (current) {
    if (editable(current)) {
      targetProject(current, cwd)
      return current
    }
    current.isolated = true
  }
  return addTab({ cwd })
}

/** View this daemon's one editable New session. */
export function newDraft(cwd = chatCwd()): Tab {
  const tab = ensureDraft(cwd)
  activate(tab.id)
  return tab
}

/** Explicit New focuses the composer; automatic selection never requests focus. */
export function startDraft(): void {
  const tab = newDraft()
  void nextTick(() => {
    if (activeTab.value === tab) ui.inputFocus++
  })
}

/**
 * Populate this daemon's New session draft with a sanitized handoff prepared
 * by explicit session.handoff. Never modifies the source session.
 */
export function openHandoffDraft(init: {
  cwd: string
  projectCwd?: string
  draft: string
  targetBackend: string
  background?: boolean
}): Tab {
  const targetCwd = init.cwd || chatCwd()
  const targetProjectCwd = init.projectCwd || targetCwd
  if (!pinned.value && targetProjectCwd && trimDir(targetProjectCwd) !== trimDir(chatCwd())) {
    const matched = daemon.projects.find(p => trimDir(p.cwd) === trimDir(targetProjectCwd))
    if (matched) selectProject(matched)
    else setCwd(targetProjectCwd)
  }
  const tab = ensureDraft(targetProjectCwd || chatCwd())
  clearDraftImages()
  tab.cwd = targetCwd
  if (init.projectCwd && init.projectCwd !== targetCwd) tab.projectCwd = init.projectCwd
  else delete tab.projectCwd
  tab.draft = init.draft
  tab.staged = {}
  tab.handoffBackend = init.targetBackend
  tab.handoff = true
  if (!init.background) {
    activate(tab.id)
    void nextTick(() => {
      if (activeTab.value === tab) ui.inputFocus++
    })
  }
  return tab
}

export interface OpenTarget extends Partial<Pick<Tab, 'logicalId' | 'delegatedBy' | 'source' | 'session' | 'file' | 'cwd' | 'projectCwd'>> {
  backendId?: string
  modified?: number
  workingStartedAt?: number
}

/** openSession views a session, loading it when needed. */
export function openSession(target: OpenTarget, background = false): Tab | null {
  const existing = liveTab(target)
  if (existing) {
    if (!existing.logicalId || !target.logicalId || existing.logicalId === target.logicalId) existing.at = activity(target, existing.at)
    if (target.delegatedBy) existing.delegatedBy = target.delegatedBy
    if (target.projectCwd) existing.sessionProjectCwd = target.projectCwd
    if (background) {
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
    logicalId: target.logicalId, delegatedBy: target.delegatedBy, source: ownerBackendOf(target) || undefined, at: activity(target), session: target.session ?? '', file: target.file ?? '', cwd: target.cwd ?? '', phase: 'opening',
    sessionProjectCwd: target.projectCwd, importingFile: !target.session && !target.logicalId,
  }, takeSaved(stash.drafts, identity(target)))
  if (!background) activate(tab.id)
  if (tab.session) void resubscribe(tab)
  else void reopen(tab)
  return tab
}

// A provisional handle may acquire an ID with a parked view or saved input.
function identify(tab: Tab, logicalId: string) {
  if (tab.logicalId === logicalId) return
  if (tab.logicalId) tab.at = 0
  const parked = !tab.logicalId ? tabByLogicalId(logicalId) : undefined
  const saved = parked ?? (!tab.logicalId && takeSaved(stash.drafts, identity({ logicalId })))
  if (saved && (!parked || (parked.phase === 'parked' && !hasUnresolvedInput(parked)))) {
    if (!tab.draft && saved.draft) {
      tab.draft = saved.draft
      if (saved.handoff) tab.handoff = true
    }
    tab.staged = { ...saved.staged, ...tab.staged }
    if (parked) {
      tab.at = Math.max(tab.at || 0, parked.at || 0)
      tab.file ||= parked.file
      tab.source ||= parked.source
      tab.listTitle = pickTitle(tab.listTitle, parked.listTitle)
      replaceRow(parked, tab)
    } else tab.receipt ??= saved.receipt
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
  if (sessions.activeId === other.id) sessions.activeId = tab.id
  removeTab(other.id)
}

/** wake resumes a parked view, including an interrupted first import. */
function wake(tab: Tab): void {
  if (tab.summary) {
    tab.session = tab.summary.session
    tab.summary = undefined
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
  unsubscribe(tab.session)
  if (sessions.activeId === id) {
    sessions.activeId = ''
    fallbackDraft()
  }
}

/**
 * retire drops the view of a session that no longer exists (never saved, or
 * its file is gone). Its unsent text moves to New session or recovery,
 * which is viewed instead when the session was.
 */
function retire(tab: Tab): void {
  preserveSendingInput(tab)
  const text = [tab.pending, tab.draft].filter((x) => x.trim()).join('\n')
  const cwd = tab.cwd || chatCwd()
  const handoff = !!(tab.pendingHandoff || tab.handoff)
  const wasActive = sessions.activeId === tab.id
  if (wasActive) sessions.activeId = ''
  removeTab(tab.id)
  if (pinned.value) {
    parkGuestInput(tab)
    return
  }
  const id = localId('tab')
  const recovered = moveToDraft(tab, id)
    ? addTab({ id, cwd, draft: text, handoff, isolated: true })
    : text && keepUnsent(cwd, text, handoff)
  if (wasActive && recovered) activate(recovered.id)
  else if (wasActive) fallbackDraft()
}

// Keep unsent text on its original host, never in another host's composer.
function keepUnsent(cwd: string, text: string, handoff = false) {
  const d = ensureDraft(chatCwd() || cwd)
  if (d.cwd !== cwd) {
    // A lost session's input must not be appended to a different checkout.
    return addTab({ cwd, draft: text, ...(handoff && { handoff: true }), isolated: true })
  }
  d.draft = d.draft ? text + '\n' + d.draft : text
  if (handoff) d.handoff = true
}

/**
 * forgetSession drops every view of a deleted session and its saved draft.
 * Viewing it at the time shows New session instead.
 */
export function forgetSession(target: Omit<OpenTarget, 'cwd'>, includeSubagents = false): void {
  const parent = includeSubagents ? target.logicalId : undefined
  const removed = new Set<string>()
  const forget = (ref: OpenTarget) => {
    forgetSessionImages(ref)
    if (ref.file) removed.add(ref.file)
    if (ref.logicalId && !removed.has(identity(ref))) {
      removed.add(identity(ref))
      if (!parent) for (const id of submissionIds(ref.logicalId)) forgetSubmission(id)
    }
  }
  if (!parent || (!tabByLogicalId(parent) && !stash.drafts[identity(target)]?.receipt)) forget(target)
  for (const tab of [...sessions.tabs]) {
    const matches = parent && tab.logicalId
      ? (tab.logicalId === parent || tab.delegatedBy === parent) && !hasUnresolvedInput(tab)
      : (target.logicalId && tab.logicalId === target.logicalId) ||
        (target.file && (tab.file === target.file || tab.snapshot?.meta.file === target.file)) ||
        (target.session && tab.session === target.session)
    if (matches) {
      forget(tab)
      removeTab(tab.id)
    }
  }
  if (parent) for (const [key, draft] of Object.entries(stash.drafts)) {
    const logicalId = delegatedDraftId(key, draft, parent)
    if (!logicalId) continue
    removed.add(key)
    forgetSessionImages({ logicalId })
  }
  for (const key of removed) delete stash.drafts[key]
  if (removed.size || parent) persist(removed, parent)
}

// ---- background subscriptions ----

// Only automatically discovered sessions compete for a warm view. Leave
// pending operations, viewed tabs and their subscriptions alone.
function liveTab(s: OpenTarget) {
  return tabBySession(s.session ?? '') ?? summaryBySession(s.session ?? '') ??
    (s.logicalId ? tabByLogicalId(s.logicalId) : undefined)
}
const summaryBySession = (id: string) => (id ? sessions.tabs.find(tab => tab.summary?.session === id) : undefined)

export function tabTime(tab: Tab) {
  const live = tabLive(tab)
  return Math.max(activity(live), activity(tab.snapshot?.meta), tab.at || 0)
}

/** Carry only the selected view, unfinished work and unread completions
 * to the observer. Drafts and unresolved submissions persist independently. */
export function parkActive(info: DaemonInfo): ParkedList {
  const rows: ParkedRow[] = []
  let viewed = ''
  for (const tab of sessions.tabs) {
    const live = tabLive(tab)
    const meta = tab.snapshot?.meta
    if (isDraft(tab) || tab.importingFile || meta?.hidden || live?.hidden) continue
    const { logicalId, summary, session } = tab
    const state = live ?? summary ?? meta
    const working = isLiveWork(state)
    if (tab.id !== sessions.activeId && !tab.unread && !working && !isBusy(tab) && logicalId) continue
    const { indexName, title } = tabTitleSource(tab, tab.listTitle) ?? { title: echoTitle(tab) }
    const row = {
      logicalId, delegatedBy: tab.delegatedBy, source: ownerBackendOf(meta) || ownerBackendOf(live) || ownerBackendOf(summary) || tab.source || undefined,
      session: summary?.session || session, file: meta?.file || tab.file,
      at: tabTime(tab), live: !logicalId || working ? live ?? summary : undefined,
      cwd: meta?.cwd || tab.cwd, projectCwd: owningProject(tab, live), indexName, title, unread: tab.unread,
      titlePending: !title && !!logicalId, status: workStatus(state),
    }
    rows.push(row)
    if (sessions.activeId === tab.id) viewed = workKey(row)
  }
  // Resolve names for both existing and newly discovered background rows
  // against this daemon's projects, not the next foreground workspace.
  const projects = daemon.projects.map(({ name, cwd }) => ({ name, cwd }))
  return shallowReactive({ info, projects, rows, viewed })
}

/** held: a view that must stay subscribed while it is in the background. */
function held(tab: Tab): boolean {
  if (tab.id === sessions.activeId || tab.sending || tab.pending || !identity(tab)) return true
  if (pendingOperations(tab).some(op => op.state === 'send_attempting')) return true
  const m = tab.snapshot?.meta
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
  tab.listTitle = tabTitleSource(tab, tab.listTitle)
  tab.at = tabTime(tab)
  tab.session = ''
  tab.snapshot = null
  tab.echoes.clear()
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
  if (!tab) return
  tab.draft = text
  if (!text.trim()) {
    delete tab.handoff
    if (!tab.sending && !tab.pending && !tab.receipt) delete tab.handoffBackend
  }
}

// Preview only an available route in its actual checkout. A project catalog
// is never a substitute for the subscribed owner's permission.
export function commandSource(tab: Tab | null) {
  if (!tab || connection.state !== 'open') return
  const grant = ownerGrant(tab, 'commands')
  if (grant?.params.target.phase === 'live') return grant
  const meta = tab.snapshot?.meta
  if (isDraft(tab)) {
    if (tab.phase !== 'draft' || pinned.value) return
  } else if (!grant || meta?.phase !== 'cold' || meta.hidden || meta.cwd !== tab.cwd) return
  const { route } = submissionRoute(tab)
  if (!tab.cwd || !route?.available || !route.commandPreview || !route.backendId ||
      (grant && route.backendId !== meta?.source) ||
      (tab.handoffBackend && tab.handoffBackend !== route.backendId)) return
  const preview = { backendId: route.backendId, cwd: tab.cwd }
  const key = JSON.stringify([connection.generation, tab.id, tab.previewVersion, grant?.key, preview])
  return { key, preview, cold: grant?.params }
}

/** Help and completion discover commands only on explicit user input. */
export async function discoverCommands(tab: Tab) {
  const grant = commandSource(tab)
  if (!grant || getTab(tab.id) !== tab || (isDraft(tab) && tab.sending)) return
  if ('preview' in grant) tab.previewKey = grant.key
  const result = 'preview' in grant
    ? await call(Methods.CommandsPreview, grant.preview)
    : await call(Methods.SessionCommands, grant.params)
  if (getTab(tab.id) !== tab || commandSource(tab)?.key !== grant.key) return
  const list = result?.commands ?? []
  // Remember names (not results) to prevent a stale command draft from
  // silently becoming ordinary prompt text. Plugin aliases have their own guard.
  const owners = rt(tab).commandOwners ??= new Map<string, string>()
  for (const { name } of list) {
    if (!pluginCommands.value.has(name) && !wasPluginCommand(name)) owners.set(name, grant.key)
  }
  return list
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
  if (cur.logicalId) for (const id of submissionIds(cur.logicalId)) void queryReceipt(cur, id)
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

async function reopen(tab: Tab): Promise<void> {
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
      // Another view already shows it: keep one view per session.
      const wasActive = sessions.activeId === cur.id
      if (wasActive) sessions.activeId = ''
      if (!other.draft && cur.draft) {
        other.draft = cur.draft
        if (cur.handoff) other.handoff = true
      }
      rt(other).viewport ??= r.viewport
      removeTab(cur.id)
      if (wasActive) activate(other.id)
      return
    }
    cur.session = handle
    cur.logicalId = v.session.logicalId
    cur.importingFile = false
    cur.at = activity(v.session, cur.at)
    cur.file = v.session.file || ''
    if (v.session.cwd) cur.cwd = v.session.cwd
    if (v.session.projectCwd) cur.sessionProjectCwd = v.session.projectCwd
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
 * its unsent text moves to New session.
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
    toast('warning', t('The unsaved session is gone; unsent input was kept as a draft', '未保存的会话已不存在，未发送的输入已保留为草稿'))
  }
}

// A submit reply or a change of editor ownership is not native acceptance.
export function displayEchoes(tab: Tab | null) {
  if (!tab?.echoes) return []
  return Array.from(tab.echoes, ([operationId, echo]) => {
    const state = tab.operations?.get(operationId)?.state ??
      (tab.receipt?.operationId === operationId ? tab.receipt.state : undefined)
    const sending = !echo.submitted || state === 'registered' || state === 'send_attempting'
    return { ...echo, operationId, sending }
  })
}

// An injection can complete or leave pending before its native item arrives.
// Its original run bridges that gap; if the run ends first, the new request
// can still be waiting for its own verdict.
function reconcileEchoes(tab: Tab, previous?: Snapshot['meta']) {
  for (const [id, echo] of tab.echoes) {
    if (!echo.submitted) continue // still creating the session
    const run = echo.runId
    if (run && previous && previous.bindingEpoch !== tab.snapshot?.meta.bindingEpoch) {
      tab.echoes.delete(id)
      continue
    }
    if (run && (!tab.snapshot?.meta.busy || !tab.pendingIds?.has(run) || tab.operations?.get(run)?.state === 'unknown')) {
      echo.runId = undefined
    }
    const own = tab.operations?.get(id)
    if (own && (terminal(own) || own.state === 'unknown')) {
      if (!echo.runId || own.state !== 'completed') tab.echoes.delete(id)
    } else if (previous && !echo.runId && !tab.pendingIds?.has(id) && tab.receipt?.operationId !== id) {
      // Only replacement metadata can settle an operation by omission.
      tab.echoes.delete(id)
    }
  }
}

export function reconcileNativeEchoes(tab: Tab, snap: Snapshot) {
  if (!tab.echoes?.size) return
  for (const item of snap.items) {
    if (item.role !== 'user' || item.deferredBytes || item.toolSummary) continue
    const id = item.operationId
    if (id && tab.echoes.get(id)?.submitted) tab.echoes.delete(id)
  }
}

// A settled reply can precede discovery's next modified time. Don't date
// an older reply when the latest prompt has no answer.
function replyTime(snap: Snapshot): number {
  const m = snap.meta
  const w = m?.working
  if (!w?.present || w.active || w.lineOnly || m.error || m.status === 'error' || m.phase === Phases.Failed) return 0
  const ended = timeOf(w.ended)
  if (!ended) return 0
  for (let i = snap.items.length - 1; i >= 0; i--) {
    const item = snap.items[i]
    if (item.role === 'user' || item.error) break
    if (item.role === 'assistant' && (item.text?.trim() || item.images?.length || item.deferredBytes)) return ended
  }
  return 0
}

function setSnapshot(tab: Tab, snap: Snapshot, patch?: Patch): void {
  const previous = tab.snapshot?.meta
  // Re-granting the same action after a denial must not revive an in-flight
  // callback. Unrelated changes (including streaming) leave its stamp alone.
  const m = snap.meta
  if (!patch) tab.actionVersions = {}
  if (tab.actionVersions && m?.actions && (!patch || patch.meta)) {
    const sameTarget = patch && previous && !previous.readOnly && previous.phase === m.phase &&
      previous.bindingEpoch === m.bindingEpoch
    for (const name of Object.keys(m.actions) as (keyof SessionActions)[]) {
      if (m.actions[name] && !(sameTarget && previous?.actions?.[name])) tab.actionVersions[name] = ++actionVersion
    }
  }
  if (tab.snapshot?.items !== snap.items) reconcileNativeEchoes(tab, snap)
  tab.snapshot = markRaw(snap)
  if (m?.delegatedBy) tab.delegatedBy = m.delegatedBy
  if (m?.logicalId) {
    identify(tab, m.logicalId)
    if (!patch || patch.meta) {
      const rows = (m.pendingOperations ?? []).filter(op => matchesSession(op, m.logicalId!))
      tab.pendingIds = new Set(rows.map(op => op.operationId))
      for (const op of rows) mergeOperation(tab, op, 'read')
      if (tab.receipt && !tab.pendingIds.has(tab.receipt.operationId) && rt(tab).submittingId !== tab.receipt.operationId) tab.receipt = undefined
      reconcileEchoes(tab, previous)
      pruneOperations(tab)
    }
    tab.file = m.file || ''
  } else if (m?.file) tab.file = m.file
  tab.at = Math.max(tabTime(tab), replyTime(snap))
  if (tab.isolated && identity(tab)) tab.isolated = undefined
  if (m?.cwd) tab.cwd = m.cwd
  if (m?.projectCwd) tab.sessionProjectCwd = m.projectCwd
  const r = rt(tab)
  const working = !!m?.working?.active
  const waiting = (m?.dialogs?.length ?? 0) > 0
  // Only transitions on a live subscription mark a background tab unread.
  // The first snapshot after (re)subscribing establishes a new baseline.
  if (patch && !tab.delegatedBy && sessions.activeId !== tab.id &&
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

function restoreDraft(tab: Tab, text: string, images?: Image[], handoff?: boolean): void {
  tab.pending = ''
  delete tab.pendingHandoff
  tab.sending = false
  restoreInput(tab, text, images, handoff)
}

function sendFailed(tab: Tab, text: string, e: unknown, images?: Image[], handoff?: boolean): void {
  restoreDraft(tab, text, images, handoff)
  if (e instanceof MoguError && (e.code !== Codes.Unknown || e.notDelivered)) {
    toast('warning', e.reason === 'reconciliation_required'
      ? t('Write blocked: an outcome is unconfirmed or native history has not been verified · draft restored', '写入被阻止：存在结果未确认的操作或原生历史尾部尚未核验 · 草稿已恢复')
      : t('Not submitted · draft restored: ', '未提交 · 草稿已恢复：') + (failureLabel(e.reason) ?? routeLabel(e.reason || errorMessage(e))))
  } else if (errorCode(e) === Codes.Unknown) {
    toast('error', t('Session creation unconfirmed · input not submitted, draft restored · ', '创建会话结果未知 · 输入未提交，草稿已恢复 · ') + errorMessage(e))
  } else {
    const code = errorCode(e)
    const prefix = code ? t(`Send failed (${code}): `, `发送失败（${code}）：`) : t('Send failed: ', '发送失败：')
    toast('error', prefix + errorMessage(e) + t(' · draft restored', ' · 草稿已恢复'))
  }
}

// Only explicit execution may wake a cold writer. Its targeted request
// crosses one binding epoch; any other owner or editor change cancels it.
async function wakeCommand(tab: Tab, params: { session: string; target: ActionTarget }, name: string) {
  const r = rt(tab)
  if (r.wakingCommand || activeTab.value !== tab) return
  r.wakingCommand = true
  const before = tab.snapshot!.meta
  const epoch = params.target.bindingEpoch
  // The new epoch's model directory may not have arrived yet. Check the
  // route's original inputs, not the presence of that transient cache.
  const { activeRoute, model } = before
  // Opening can temporarily withdraw the cold grant. Once live, even
  // a momentary revocation invalidates this particular execution.
  const sameOwner = () => {
    const m = tab.snapshot?.meta
    if (!m || m.session !== params.session || m.source !== before.source || m.logicalId !== before.logicalId ||
        m.hidden || m.readOnly || m.cwd !== before.cwd) return false
    const binding = m.bindingEpoch ?? 0
    if (m.phase === 'starting') return binding === epoch || binding === epoch + 1
    if (m.phase === 'cold') return binding === epoch ? !!m.actions?.commands : binding === epoch + 1 && !m.actions?.commands
    return m.phase === 'live' && binding === epoch + 1 && !!m.actions?.commands &&
      m.activeRoute === activeRoute && m.model?.id === model?.id && m.model?.provider === model?.provider
  }
  let changed = false
  const stop = watch([sameOwner, activeTab, () => tab.draft, () => tab.staged, () => tab.sending,
    () => editorImages[tab.id], () => connection.generation], () => { changed = true }, { flush: 'sync' })
  try {
    const result = await call(Methods.SessionCommands, params)
    const grant = sessionAction(tab, 'commands')
    if (changed || !grant || !sameOwner() || !result.commands?.some(c => c.name === name)) return
    r.commandOwners?.set(name, grant.key)
    return grant.key
  } catch {
    return
  } finally {
    stop()
    r.wakingCommand = false
  }
}

/**
 * send sends the text as a prompt. A draft becomes a session first
 * (session.new → session.subscribe → session.submit, strictly in order).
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
  if (isDraft(tab) && !tab.cwd) return refuse(t('Wait for the project directory before sending', '请等待项目目录加载后再发送'))
  if (!tab.session && canOpen(tab)) return refuse(t('Opening the session, please wait', '正在打开会话，请稍候'))
  if (tab.session && tab.phase !== 'ready') return refuse(t('Syncing the session, please wait', '正在同步会话，请稍候'))
  const meta = tab.snapshot?.meta
  if (meta?.readOnly) return refuse(t('Read-only; cannot send', '只读，不能发送'))
  if (tab.receipt && uncertain(tab.receipt) && tab.logicalId && tab.session) {
    void queryReceipt(tab, tab.receipt.operationId) // independent of the new submit
  }
  const { catalog, route, routeId, thinking, speed, active } = submissionRoute(tab)
  const usable = (active && !images) || (route?.available && (!images || route.images))
  if (!routeId || !usable) {
    tab.draft = text
    if (!catalog) return refuse(t('Load models in /model and retry · draft kept', '请在 /model 加载模型后重试 · 草稿已保留'))
    if (images) return refuse(t('This route cannot accept images', '该路由不支持图片'))
    if (!catalog.routes?.some(r => r.available)) return refuse(`${noUsableModels()}. ${checkModelHost()}`)
    if (tab.handoffBackend) return refuse(t('Handoff target backend is unavailable. Choose a model in /model before sending.', '交接目标后端当前不可用，请在 /model 中重新选择模型后再发送。'))
    return refuse(chooseModel())
  }
  const name = /^\/(\S+)/.exec(text.trimStart())?.[1]
  let owner = name && rt(tab).commandOwners?.get(name)
  const draftCommand = owner && isDraft(tab)
  if (name && owner) {
    const grant = commandSource(tab)
    const unavailable = () => refuse(t('Command unavailable for this session', '该会话当前不支持此命令'))
    if (grant?.key !== owner) return unavailable()
    if ('preview' in grant) {
      // Draft input is submitted on the selected route. A cold owner
      // must instead confirm the name on the replacement live binding.
      owner = grant.cold ? await wakeCommand(tab, grant.cold, name) : undefined
      if (grant.cold && (!owner || sessionAction(tab, 'commands')?.key !== owner)) return unavailable()
    }
  }
  // Freeze before creation: a catalog refresh must never change this send.
  const settings = { routeId, backendId: route?.backendId, thinking: thinking || undefined, speed }
  const handoff = !!tab.handoff
  tab.sending = true
  tab.pending = text
  tab.pendingHandoff = handoff || undefined
  tab.draft = ''
  delete tab.handoff
  if (images) {
    if (!tab.session) rt(tab).creatingImages = images
    updateImages(tab, [])
  }
  const sent = await submitOperation(tab, text, handoff, settings, images, owner)
  // Creation can succeed but the first submit be rejected. Refresh the
  // restored command on the new live owner; never replay the input.
  if (draftCommand && !sent && tab.draft === text && sessionAction(tab, 'commands')) {
    void discoverCommands(tab).catch(() => {})
  }
  return sent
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
    r.awaitingOutcome.delete(id)
    if (known.size <= live + 64) break
  }
}

function warnUnknown(tab: Tab, id: string, delivered = false) {
  if (!rt(tab).awaitingOutcome.delete(id)) return
  if (!delivered && restoreUnconfirmed(tab, id)) {
    toast('warning', t('Delivery unknown · draft restored · not retried', '送达情况未知 · 草稿已恢复 · 未重发'))
  } else {
    toast('warning', t('Turn outcome unknown · not retried', '轮次结果未知 · 未重发'))
  }
}

// A local placeholder precedes registration and isn't a daemon receipt.
function savedReceipt(tab: Tab, id: string) {
  const op = tab.receipt
  return op?.operationId === id && (op.state !== 'send_attempting' || op.seq) ? op : undefined
}

function mergeOperation(tab: Tab, op: OperationStatus, source: 'read' | 'event' | 'submit', updateMembership = source !== 'read') {
  if (tab.logicalId && !matchesSession(op, tab.logicalId)) return
  const known = tab.operations ??= new Map()
  const own = tab.receipt?.operationId === op.operationId
  const seen = known.get(op.operationId)
  const previous = seen ?? savedReceipt(tab, op.operationId)
  const newer = advances(previous, op)
  const current = newer ? op : previous!
  if (terminal(current)) tab.pendingIds?.delete(op.operationId)
  // A duplicate event is not evidence for re-adding an ID omitted by a snapshot.
  else if (newer && updateMembership && (!seen || seen.state !== op.state || (op.seq && seen.seq !== op.seq) || seen.reason !== op.reason)) {
    (tab.pendingIds ??= new Set()).add(op.operationId)
  }
  if (current.state === 'acknowledged' || current.state === 'unknown' || current.reason === 'terminal_unknown') {
    warnUnknown(tab, op.operationId, current.state === 'accepted' || current.reason === 'terminal_unknown')
  }
  if (!newer) return previous
  if (!op.seq && previous?.seq) op = {...op, seq:previous.seq}
  known.set(op.operationId, op)
  if (own) tab.receipt = terminal(op) ? undefined : op
  if (terminal(op) || op.state === 'unknown') reconcileEchoes(tab)
  const restored = resolveSubmission(tab, op)
  if (terminal(op)) rt(tab).awaitingOutcome.delete(op.operationId)
  pruneOperations(tab, op.operationId)
  if (op.state === 'failed') {
    if (restored) toast('warning', failureMessage(op.reason) + t(' · draft restored', ' · 草稿已恢复'))
    else if (!op.notDelivered && source !== 'read' && previous?.state !== 'failed') toast('warning', failureMessage(op.reason))
  }
  return op
}

const failureLabel = messages({
  not_accepted: ['Input was not accepted.', '输入未被接受。'],
  writer_busy: ['The backend is busy.', '后端正忙。'],
  writer_unavailable: ['The backend is unavailable.', '后端不可用。'],
  interrupted: ['Turn interrupted (input delivered, not retried)', '轮次被中断（输入已送达，未重发）'],
  turn_failed: ['Turn failed (input delivered, not retried)', '轮次失败（输入已送达，未重发）'],
  unsupported_images: ['Choose a model that accepts images or remove the attachments.', '请选择支持图片的模型，或移除图片附件。'],
  unsupported_speed: ['This model no longer supports the chosen speed.', '当前模型已不支持所选速度。'],
  active_route_mismatch: ['The active turn changed before sending.', '发送前，当前轮次已改变。'],
  handoff_required: [
    'Cannot switch backends in an existing session. Use /handoff to prepare a draft on another backend.',
    '已有会话不能直接切换后端。请使用 /handoff 为其他后端准备交接草稿。',
  ],
})

function failureMessage(reason?: string) {
  if (!reason) return t('Operation failed without a reason.', '操作失败，未提供失败原因。')
  return failureLabel(reason) ?? t('Operation failed: ', '操作失败：') + routeLabel(reason)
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

// Reconnect, subscription and manual review can ask about the same input.
// Share only a pending read, never its result. The entry also pins terminal
// events against eviction until the older response has been reconciled.
export function queryReceipt(tab: Tab, id = tab.receipt?.operationId): Promise<void> {
  if (!id || getTab(tab.id) !== tab) return Promise.resolve()
  const generation = connection.generation
  const reads = rt(tab).receiptReads ??= new Map()
  const pending = reads.get(id)
  if (pending?.generation === generation) return pending.promise
  const promise = readReceipt(tab, id, generation).finally(() => {
    if (reads.get(id)?.promise !== promise) return
    reads.delete(id)
    if (getTab(tab.id) === tab) pruneOperations(tab, id)
  })
  reads.set(id, { generation, promise })
  return promise
}

async function readReceipt(tab: Tab, id: string, gen: number) {
  const before = tab.operations?.get(id)
  const match = () => gen === connection.generation && getTab(tab.id) === tab
  try {
    const op = await call(Methods.OperationsGet, { operationId: id })
    if (!match() || op.operationId !== id) return
    mergeOperation(tab, op, 'read') // a lookup settles a body; it is not a pending list
    persist()
  } catch (e) {
    if (!match()) return
    if (errorCode(e) === Codes.NotFound) {
      // A read may finish before the in-flight submit even registers.
      if (rt(tab).submittingId === id || before !== tab.operations?.get(id)) return
      // A lookup miss cannot override a daemon-reported pending operation.
      const known = before ?? savedReceipt(tab, id)
      if (tab.pendingIds?.has(id) || (known && uncertain(known))) return
      if (tab.receipt?.operationId === id) tab.receipt = undefined
      tab.echoes.delete(id)
      // A lookup miss proves neither delivery nor rejection. Keep the saved input.
      persist()
    } else toast('warning', t('Receipt unavailable: ', '回执不可用：') + routeLabel(errorMessage(e)))
  }
}

async function createSessionForTab(tab: Tab, routeId: string, thinking: string | undefined, check: () => void) {
  const { cwd, projectCwd: project } = tab
  tab.staged = { routeId, thinking }
  const { session: info } = await call(Methods.SessionNew, {
    cwd, projectCwd: project, routeId, thinking,
  })
  check()
  if (!info.logicalId || !info.session) throw new Error('missing creation identity')
  claimCreation(tab, info)
  tab.logicalId = info.logicalId
  tab.sessionProjectCwd = info.projectCwd || project
  delete tab.projectCwd
  tab.at = activity(info)
  tab.file = info.file || ''
  tab.session = info.session
  delete tab.handoffBackend
  tab.isolated = undefined
  persist()
}

// Once the view is gone the pending RPC cannot update its editor. Recover
// before saving the draft, while it still belongs to the original daemon.
function preserveSendingInput(tab: Tab) {
  const { creatingImages, submittingId } = rt(tab)
  if (creatingImages) updateImages(tab, creatingImages)
  if (submittingId) lostSubmitReply(tab, submittingId)
}

function lostSubmitReply(tab: Tab, id: string) {
  const known = tab.operations?.get(id)
  if (!known || known.state === 'registered' || uncertain(known)) warnUnknown(tab, id)
}

async function submitOperation(tab: Tab, text: string, handoff: boolean,
  { routeId, backendId, thinking, speed }: { routeId: string; backendId?: string; thinking?: string; speed?: string },
  originals?: Image[], commandOwner?: string): Promise<boolean> {
  const images = originals?.map(({ data, mimeType }) => ({ data, mimeType }))
  const gen = connection.generation
  const staged = tab.staged
  const check = () => {
    if (getTab(tab.id) !== tab || gen !== connection.generation || !isOpen()) throw new Error('connection changed')
  }
  let attempting = false
  let submitted = ''
  let operationId = ''
  try {
    operationId = newOperationId()
    if (!tab.session) {
      tab.echoes.set(operationId, { text, images, submitted: false })
      if (!isDraft(tab) || tab.receipt) throw new Error(t('Session changed before sending', '发送前会话已改变'))
      await createSessionForTab(tab, routeId, thinking, check)
      await subscribeTab(tab)
      check()
      const owner = tab.snapshot?.meta?.source
      if (owner && owner !== 'mixed' && owner !== backendId) throw new Error(chooseModel())
    }
    const m = tab.snapshot?.meta
    if (!m?.logicalId || m.logicalId !== tab.logicalId || tab.phase !== 'ready') {
      throw new Error(t('Session changed before sending', '发送前会话已改变'))
    }
    if (m.readOnly || (commandOwner && sessionAction(tab, 'commands')?.key !== commandOwner)) {
      throw new Error(t('Session permissions changed before sending', '发送前会话权限已改变'))
    }
    const runId = m.busy ? activeOperationId(tab) : undefined
    tab.receipt = { operationId, logicalId: m.logicalId, routeId, thinking, state: 'send_attempting' }
    submitted = operationId
    rt(tab).submittingId = operationId
    rt(tab).awaitingOutcome.add(operationId)
    // Idle submits supersede the previous prompt. Injections share a live turn.
    if (!m.busy) tab.echoes.clear()
    tab.echoes.set(operationId, { text, images, submitted: true, runId })
    keepSubmission(tab.receipt, text, originals, handoff)
    delete rt(tab).creatingImages
    tab.pending = ''
    delete tab.pendingHandoff
    persist()
    attempting = true
    const membership = tab.pendingIds
    const op = await call(Methods.SessionSubmit, { speed, operationId, routeId, ...(handoff ? { handoff: true } : {}), thinking: thinking || undefined, session: tab.session, text, images })
    check()
    if (op.logicalId !== m.logicalId || op.operationId !== operationId) throw new Error('receipt identity mismatch')
    attempting = false
    const latest = mergeOperation(tab, op, 'submit', membership === tab.pendingIds)
    const admitted = !!latest && ['accepted','completed','send_attempting'].includes(latest.state)
    tab.pending = ''
    delete tab.pendingHandoff
    tab.sending = false
    persist()
    return admitted
  } catch (e) {
    if (getTab(tab.id) === tab) {
      // Detached drafts keep the exact route; an ordinary rejection must not
      // turn the default model into a new explicit selection.
      if (isDraft(tab) && !tab.isolated) {
        if (!isOpen() || gen !== connection.generation) tab.isolated = true
        else tab.staged = staged
      }
      tab.echoes.delete(operationId)
      const rejected = attempting && e instanceof MoguError &&
        (e.local ? e.code === LocalCodes.NotConnected : e.notDelivered === true)
      const known = tab.operations?.get(submitted)
      if (rejected && (!known || (!terminal(known) && known.state !== 'accepted'))) {
        rt(tab).awaitingOutcome.delete(submitted)
        tab.pendingIds?.delete(submitted)
        tab.receipt = undefined
        forgetSubmission(submitted)
        sendFailed(tab, text, e, originals, handoff)
      } else if (submitted) {
        tab.pending = ''
        delete tab.pendingHandoff
        tab.sending = false
        if (e instanceof MoguError && !e.local && e.code !== Codes.Unknown && tab.receipt?.operationId === submitted) void queryReceipt(tab,submitted)
        lostSubmitReply(tab, submitted)
      } else {
        sendFailed(tab, text, e, originals, handoff)
      }
      persist()
    }
    return false
  } finally {
    if (getTab(tab.id) === tab) {
      delete rt(tab).creatingImages
      if (submitted && rt(tab).submittingId === submitted) rt(tab).submittingId = undefined
    }
  }
}

function activeOperationId(tab: Tab) {
  // Exclude ended turns reported by this snapshot, not a conflicting local copy.
  const ended = new Set(tab.snapshot?.meta.pendingOperations?.filter(op => op.reason === 'terminal_unknown').map(op => op.operationId))
  const all = pendingOperations(tab).filter(op => !ended.has(op.operationId))
  const hasAccepted = all.some(op => op.state === 'accepted')
  const active = all.filter(
    op => op.state === 'accepted' || (op.state === 'send_attempting' && !!tab.pendingIds?.has(op.operationId) && !hasAccepted),
  )
  const op = active.length === 1 ? active[0] : undefined
  return op?.operationId && (op.state === 'send_attempting' || !uncertain(op)) ? op.operationId : undefined
}

/** Stop the run shown at invocation; never retry against a newer binding. */
export async function abort(id: string): Promise<void> {
  const tab = getTab(id)
  if (!tab?.session) return
  const { session, logicalId } = tab
  const key = bindingKey(tab)
  const epoch = tab.snapshot?.meta.bindingEpoch
  const ref = { session, ...(epoch !== undefined && { bindingEpoch: epoch }) }
  try {
    const target = activeOperationId(tab)
    const result = await call(Methods.SessionAbort, { ...ref, ...(target && { operation: target }) })
    if (!isOpen() || getTab(id) !== tab || bindingKey(tab) !== key || tab.logicalId !== logicalId) return
    const restored = plainLines(result?.draft)
    if (!restored.trim()) return
    setDraft(tab.id, tab.draft ? `${restored}\n\n${tab.draft}` : restored)
    const active = activeTab.value === tab
    if (active && !ui.layers.length) ui.inputFocus++
    toast('info', t('Unprocessed input restored to editor', '未处理的文字已放回输入框'), { title: active ? undefined : tabTitle(tab) })
  } catch (e) {
    if (e instanceof MoguError && e.code === Codes.Unavailable && (e.reason === 'stale_binding' || e.reason === 'stale_operation')) {
      toast('info', t('The run changed; nothing was stopped.', '运行已变化，未停止任何内容。'))
      return
    }
    toast('error', t('Abort failed: ', '中止失败：') + errorMessage(e))
  }
}

// ---- persistence ----

/** Inputs of sessions not currently loaded. */
const stash = {
  drafts: {} as Record<string, SavedDraft>,
}

/** Per-daemon drafts and their attachment keys live only in this page. */
type MemoryDraft = Pick<Tab, 'id' | 'cwd' | 'projectCwd' | 'draft' | 'staged' | 'handoff' | 'handoffBackend' | 'isolated'>
const memoryDrafts = new Map<string, { drafts: MemoryDraft[]; viewed: string }>()

// A guest may lose a handle while its workspace is elsewhere. Keep the
// input (including images) private until this host becomes the workspace.
function parkGuestInput(tab: Tab) {
  const id = localId('tab')
  const draft = [tab.pending, tab.draft].filter(Boolean).join('\n')
  if (!moveToDraft(tab, id) && !draft.trim()) return
  const parked = memoryDrafts.get(connection.url) ?? { drafts: [], viewed: '' }
  parked.drafts.push({
    id, cwd: tab.cwd || chatCwd(), draft, staged: { ...tab.staged },
    handoff: tab.pendingHandoff || tab.handoff, isolated: true,
  })
  memoryDrafts.set(connection.url, parked)
}

function parkDrafts() {
  const drafts: MemoryDraft[] = []
  for (const tab of sessions.tabs) {
    if (!isDraft(tab) || tab.file || tab.receipt) continue
    // Only before session.new replies. A real submit belongs to its receipt.
    const draft = [tab.pending, tab.draft].filter(Boolean).join('\n')
    if (!draft.trim() && !memoryImages.has(attachmentKey(tab))) continue
    drafts.push({
      id: tab.id, cwd: tab.cwd, projectCwd: tab.projectCwd, draft,
      staged: { ...tab.staged }, handoff: tab.pendingHandoff || tab.handoff, handoffBackend: tab.handoffBackend,
      isolated: tab.sending || tab.isolated,
    })
  }
  if (drafts.length) memoryDrafts.set(connection.url, { drafts, viewed: sessions.activeId })
}

// Only actual composer input (non-empty text or images) counts as a draft.
export const hasWorkspaceDraft = computed(() => {
  if (pinned.value) return pinned.value.hasDraft
  const current = freshDraft.value
  return !!current && editable(current) && (!!current.draft.trim() || hasDraftImages())
})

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
  return projectSavedDraft(tab, routeOwner, previous)
}

function persist(removed?: Set<string>, parent?: string): void {
  if (restoring || !connection.url || !daemon.info) return
  const drafts = { ...stash.drafts }
  for (const tab of sessions.tabs) {
    const key = identity(tab)
    if (key) {
      const data = savedDraft(tab, previousViews?.drafts[key])
      if (hasDraft(data)) drafts[key] = data
      else delete drafts[key]
    }
  }
  const views: SavedViews = {
    v: 3,
    logicalTabs: sessions.tabs.filter(x => x.logicalId && (x.id === sessions.activeId || x.receipt))
      .map(x => ({ logicalId: x.logicalId!, cwd: x.cwd, file: x.file || undefined, delegatedBy: x.delegatedBy })),
    viewed: activeTab.value?.logicalId,
    drafts: newestDrafts(drafts),
  }
  // Retry all local edits since the last successful write on quota recovery.
  const pending = unsavedViews.get(connection.url)
  const base = pending ? pending.base : previousViews
  if (pending?.removed) {
    for (const key of pending.removed) (removed ??= new Set()).add(key)
  }
  const merged = mergeSavedViews(base, views, loadPref<unknown>(VIEWS_KEY, null, 'daemon'), removed, parent)
  previousViews = views
  if (!tryWriteJSON(prefKey(VIEWS_KEY, 'daemon'), merged)) {
    remember(unsavedViews, connection.url, { base, local: views, removed }, 8)
    return
  }
  unsavedViews.delete(connection.url)
}

/** Restore this page's tabs on a switch; reload only the viewed session and pending operations. */
function restore(info: DaemonInfo): void {
  restoring = true
  try {
    const saved = decodeViews(unsavedViews.get(connection.url)?.local ?? loadPref<unknown>(VIEWS_KEY, null, 'daemon'))
    previousViews = saved
    stash.drafts = { ...saved?.drafts }
    const host = [...activeHosts.values()].find(h => h.url === connection.url)
    const list = host?.list
    if (host && list) {
      host.list = undefined
      checkInstance(list, info)
      for (const row of list.rows) {
        const viewed = workKey(row) === list.viewed
        if (row.delegatedBy && !viewed) continue
        // Reopen saved identities, never a stale background handle. A
        // handle-only session is usable only in this same daemon process.
        const tab = addTab({
          logicalId: row.logicalId, delegatedBy: row.delegatedBy, source: row.source, file: row.file, cwd: row.cwd,
          sessionProjectCwd: row.projectCwd, session: viewed && !identity(row) ? row.session : '', phase: 'parked',
          summary: viewed ? undefined : row.live,
          listTitle: pickTitle(row), unread: row.unread, at: row.at,
        }, takeSaved(stash.drafts, identity(row)))
        if (viewed) {
          sessions.activeId = tab.id
          tab.unread = false
        }
      }
    }
    for (const ref of saved?.logicalTabs ?? []) {
      // Recover pending receipts without reopening their sessions or replaying input.
      const viewed = !list && ref.logicalId === saved?.viewed
      const key = identity(ref)
      if ((!viewed && !stash.drafts[key]?.receipt) || tabByLogicalId(ref.logicalId)) continue
      const tab = addTab({ ...ref, phase: 'parked' }, takeSaved(stash.drafts, key))
      if (viewed) sessions.activeId = tab.id
    }
  } finally {
    restoring = false
  }
}

// Called after restoring real views and after unpinning a workspace. Never
// materialize its parked drafts on a temporary guest connection.
export function restoreWorkspaceDrafts() {
  if (pinned.value) return
  const parked = memoryDrafts.get(connection.url)
  if (parked) {
    memoryDrafts.delete(connection.url)
    for (const draft of parked.drafts) {
      const tab = addTab(draft)
      if (!activeTab.value && tab.id === parked.viewed) activate(tab.id)
    }
  }
  fallbackDraft()
}

// ---- wiring ----

/** installSessionStore wires events and reconnect handling (idempotent). */
export const installSessionStore = once(() => {
  watchSyncEffect(() => {
    for (const tab of sessions.tabs) {
      if (!tab.previewKey || tab.previewKey === commandSource(tab)?.key) continue
      tab.previewKey = undefined
      tab.previewVersion = ++actionVersion
    }
  })

  watch([initialLive, () => connection.generation, () => connection.state, () => daemon.historyVersion,
    () => sessions.tabs.filter(tab => tab.logicalId).map(tab => tab.logicalId).join('\0')], (_, __, cleanup) => {
    if (!initialLive.value || !isOpen()) return
    let current = true
    const timer = setTimeout(() => void refreshTabTitles(() => current), 150)
    cleanup(() => { current = false; clearTimeout(timer) })
  })

  // Wait for the initial live handles and restored drafts. Follow later transitions
  // too: work may start in another client while this page stays open.
  watch(() => daemon.info && initialLive.value && daemon.live, (list) => {
    if (!list || !isOpen()) return
    for (const tab of [...sessions.tabs]) {
      if (isDraft(tab)) continue
      const s = tabLive(tab)
      if (s?.delegatedBy) tab.delegatedBy = s.delegatedBy
      if (s?.projectCwd) tab.sessionProjectCwd = s.projectCwd
      if (s?.hidden) {
        if (tab.summary && !hasUnresolvedInput(tab)) closeSession(tab.id)
        else {
          // A hidden writer may leave the live feed. Don't re-list the view
          // as an unread completion or turn a retained summary into one.
          tab.unread = false
          tab.summary = undefined
        }
        continue
      }
      if (s?.logicalId && !tab.logicalId) {
        // An overflow summary may resolve to an existing view with a draft or
        // pending receipt. Keep that view as the sole owner of the live update.
        if (tab.summary && tabByLogicalId(s.logicalId)) {
          removeTab(tab.id)
          continue
        }
        identify(tab, s.logicalId)
      }
      tab.at = activity(s, tab.at)
      if (s || tab.summary) tab.listTitle = pickTitle(s, tab.summary, tab.listTitle)
      if (!tab.summary) continue
      if (s && isLiveWork(s)) {
        tab.summary = s
        tab.file = s.file || tab.file
      } else if (identity(tab)) {
        tab.summary = undefined
        tab.unread = !tab.delegatedBy
      } else removeTab(tab.id)
    }
    let slots = MAX_BACKGROUND - sessions.tabs.filter(tab => tab.id !== sessions.activeId && tab.session).length
    for (const s of list) {
      if (s.hidden || s.delegatedBy || !isLiveWork(s)) continue
      const tab = liveTab(s)
      if (!tab?.session && (slots <= 0 || s.phase === Phases.Starting)) {
        const row = tab ?? addTab({
          logicalId: s.logicalId, sessionProjectCwd: s.projectCwd, cwd: s.cwd || '', file: s.file || '', phase: 'parked', at: activity(s),
        }, takeSaved(stash.drafts, identity(s)))
        if (row.phase === 'parked') row.summary = s
        continue
      }
      const needsWindow = !tab?.session
      const opened = openSession(s, true)
      if (!tab && opened) opened.listTitle = pickTitle(s)
      if (needsWindow && opened?.session) slots--
    }
    queueSweep() // the final idle live update may arrive after the last patch
  })
  onEvent(Events.SessionOperationChanged, op => {
    const tab = tabByLogicalId(op.logicalId)
      || sessions.tabs.find(x => x.operations?.has(op.operationId))
    if (!tab) return
    mergeOperation(tab, op, 'event')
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
    if (tab && (tab.snapshot?.meta?.bindingEpoch ?? 0) <= 1) setDraft(tab.id, plainLines(v.text ?? ''))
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
        if (tab.draft.trim() || tab.pending || memoryImages.has(attachmentKey(tab))) gone++
        lost(tab, true)
      } else if (canOpen(tab)) {
        release(tab, true)
      }
    }
    restoreWorkspaceDrafts()
    if (!first) {
      if (restarted && gone > 0) toast('warning', t('The daemon restarted · unsaved sessions are gone; unsent input was kept as drafts', 'daemon 已重启 · 未保存的会话已不存在，未发送的输入已保留为草稿'))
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
    previousViews = null
    runtime.clear()
    readonlyViewports.clear()
    stash.drafts = {}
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

  // Reset the checkout, not the input. Never redirect an outstanding send.
  watch(chatCwd, cwd => {
    if (!cwd || pinned.value) return
    const tab = freshDraft.value
    if (tab) targetProject(tab, cwd)
  })

  // Save drafts and the viewed session (debounced) whenever they change, and
  // at once when leaving a daemon (a switch or a disconnect), before its
  // state is reset.
  let timer: ReturnType<typeof setTimeout> | undefined
  onLeave(() => {
    clearTimeout(timer)
    if (connection.url) {
      for (const tab of sessions.tabs) preserveSendingInput(tab)
      parkDrafts()
    }
    persist()
  })
  watch(
    () => [sessions.activeId, sessions.tabs.filter(t => t.logicalId).map(t => [
      t.logicalId, t.session, t.file, t.cwd, t.projectCwd, t.draft, t.pending, t.handoffBackend, t.handoff,
      t.delegatedBy, t.receipt?.operationId, t.receipt?.state, t.receipt?.seq, t.receipt?.reason,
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
