import { computed, markRaw, reactive, watch } from 'vue'
import { applyPatch, normalizeSnapshot } from '@/protocol/apply'
import { Codes, Events, Methods, Statuses } from '@/protocol/types'
import type { Behavior, Image, Patch, SessionInfo, SessionMeta, Snapshot } from '@/protocol/types'
import { LocalCodes, MoguError, errorCode, errorMessage } from '@/protocol/errors'
import { t } from '@/lib/i18n'
import { localId } from '@/lib/id'
import { call, connection, isOpen, onEvent, onLeave, onReady, onReset } from './connection'
import { daemon } from './daemon'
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
 * in memory only: a reload or another daemon starts with it empty and shows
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
export type TabPhase = 'draft' | 'opening' | 'subscribing' | 'ready' | 'parked'

/** Model settings chosen for a draft, applied by its first send. */
export interface Staged {
  provider?: string
  modelId?: string
  thinking?: string
}

export interface Tab {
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
  sending: boolean
  /** Finished, or began waiting for an answer, while viewed elsewhere. */
  unread: boolean
  staged: Staged
}

export interface SendOptions {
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
  return !!tab && !tab.session && !tab.file
}

/** A tab without any message: drafts and empty sessions (shows the Dashboard). */
export function isEmptyTab(tab: Tab | null | undefined): boolean {
  if (!tab) return true
  if (tab.pending) return false
  if (isDraft(tab)) return true
  return tab.phase === 'ready' && transcriptEnd(tab.snapshot) === 0
}

export function tabTitle(tab: Tab): string {
  const m = tabMeta(tab)
  const name = m?.name || m?.title
  if (name) return name
  const live = daemon.live.find((s) => s.session === tab.session)
  if (live?.name || live?.title) return live.name || live.title
  const first = tab.snapshot?.items.find((i) => i.role === 'user')?.text
  if (first) return first.slice(0, 80)
  if (tab.pending) return tab.pending.slice(0, 80)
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
  if (tab.file && (tab.draft.trim() || staged)) stash.drafts[tab.file] = { draft: tab.draft, staged, at: Date.now() }
  removeTab(id)
}

/** projectDraft is the project's New session draft, if it has one. */
function projectDraft(cwd: string): Tab | undefined {
  return sessions.tabs.find((t) => isDraft(t) && !t.sending && !t.pending && t.cwd === cwd)
}

function ensureProjectDraft(cwd: string): Tab {
  const found = projectDraft(cwd)
  if (found) return found
  const saved = takeSaved(stash.fresh, cwd)
  sessions.tabs.push(makeTab({ cwd, draft: saved?.draft ?? '', staged: saved?.staged ?? {} }))
  return sessions.tabs[sessions.tabs.length - 1]
}

/**
 * newDraft views the project's New session: one draft per project, which
 * keeps its text, attachments and staged model until its first send.
 */
export function newDraft(cwd = workspace.cwd): Tab {
  const tab = ensureProjectDraft(cwd)
  activate(tab.id)
  return getTab(tab.id)!
}

export interface OpenTarget {
  /** A running session's handle. */
  session?: string
  /** A session file (history). */
  file?: string
  cwd?: string
}

/** openSession views a session, loading it when needed. */
export function openSession(target: OpenTarget): Tab | null {
  const existing = tabBySession(target.session ?? '') ?? tabByFile(target.file ?? '')
  if (existing) {
    activate(existing.id)
    if (existing.session && existing.phase !== 'ready' && existing.phase !== 'subscribing') void resubscribe(existing)
    return existing
  }
  if (!target.session && !target.file) return null
  const saved = target.file ? takeSaved(stash.drafts, target.file) : undefined
  sessions.tabs.push(
    makeTab({
      session: target.session ?? '',
      file: target.file ?? '',
      cwd: target.cwd ?? '',
      phase: 'opening',
      draft: saved?.draft ?? '',
      staged: saved?.staged ?? {},
    }),
  )
  const tab = sessions.tabs[sessions.tabs.length - 1]
  activate(tab.id)
  if (tab.session) void resubscribe(tab)
  else void reopen(tab)
  return tab
}

/** wake reloads a parked view by its file. */
function wake(tab: Tab): void {
  if (!tab.file) return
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
export function forgetSession(target: { file?: string; session?: string }): void {
  if (target.file) delete stash.drafts[target.file]
  for (const tab of [...sessions.tabs]) {
    if ((target.file && (tab.file === target.file || tab.snapshot?.meta.file === target.file)) || (target.session && tab.session === target.session)) removeTab(tab.id)
  }
}

// ---- background subscriptions ----

/** held: a view that must stay subscribed while it is in the background. */
function held(tab: Tab): boolean {
  if (tab.id === sessions.activeId || tab.sending || tab.pending || !tab.file) return true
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
  const r = rt(tab)
  const token = ++r.subToken
  r.buffer = []
  tab.phase = 'subscribing'
  const raw = await call(Methods.SessionSubscribe, { session: handle, maxBytes: HISTORY_BYTES })
  const cur = getTab(tab.id)
  if (!cur || r.subToken !== token || cur.session !== handle) {
    // Released, removed or rebound meanwhile: nobody shows this handle now.
    if (!tabBySession(handle) && isOpen()) call(Methods.SessionUnsubscribe, { session: handle }).catch(() => {})
    return
  }
  if (raw?.meta?.session && raw.meta.session !== handle) throw new MoguError(LocalCodes.BadReply, 'snapshot handle mismatch', { local: true })
  let snap = normalizeSnapshot(raw)
  const buffered = r.buffer.sort((a, b) => a.revision - b.revision)
  r.buffer = []
  for (const p of buffered) {
    if (p.revision <= snap.revision) continue
    const res = applyPatch(snap, p)
    if (!res.ok) return subscribeTab(cur)
    snap = res.snapshot
  }
  r.primed = true
  setSnapshot(cur, snap)
  cur.phase = 'ready'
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
  if (!tab.file || !isOpen()) return
  const file = tab.file
  const r = rt(tab)
  const token = ++r.openToken
  tab.phase = 'opening'
  tab.session = ''
  try {
    const v = await call(Methods.SessionOpen, { file })
    const cur = getTab(tab.id)
    if (!cur || r.openToken !== token || cur.file !== file || cur.session) return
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
    if (v.session.cwd) cur.cwd = v.session.cwd
    await resubscribe(cur)
  } catch (e) {
    const cur = getTab(tab.id)
    if (!cur || r.openToken !== token) return
    if (errorCode(e) === Codes.NotFound) {
      toast('warning', t('Session file no longer exists · ', '会话文件已不存在 · ') + errorMessage(e))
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
  if (tab.file) {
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

function setSnapshot(tab: Tab, snap: Snapshot): void {
  tab.snapshot = markRaw(snap)
  const m = snap.meta
  if (m?.file) tab.file = m.file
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
  if (tab.pending && r.pendingFrom >= 0 && snap.items.some((it, i) => i + (snap.itemBase ?? 0) >= r.pendingFrom && it.role === 'user')) {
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
    rt(tab).buffer.push(p)
    return
  }
  if (tab.phase !== 'ready' || !tab.snapshot) return
  const res = applyPatch(tab.snapshot, p)
  if (!res.ok) {
    void resubscribe(tab)
    return
  }
  setSnapshot(tab, res.snapshot)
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
  if (!tab.session && tab.file) {
    toast('warning', t('Opening the session, please wait', '正在打开会话，请稍候'))
    return false
  }
  if (tab.session && tab.phase !== 'ready') {
    toast('warning', t('Syncing the session, please wait', '正在同步会话，请稍候'))
    return false
  }
  const meta = tabMeta(tab)
  if (meta?.readOnly) {
    toast('warning', t(`Read-only: ${meta.owner || 'another process'} is writing this session; cannot send`, `只读：会话正被 ${meta.owner || '其他进程'} 写入，不能发送`))
    return false
  }
  tab.sending = true
  tab.pending = text
  tab.draft = ''
  rt(tab).pendingFrom = tab.session ? transcriptEnd(tab.snapshot) : -1
  rt(tab).delivered = false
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

/** abort stops the current run of the tab's session. */
export async function abort(id: string): Promise<void> {
  const tab = getTab(id)
  if (!tab?.session) return
  try {
    await call(Methods.SessionAbort, { session: tab.session })
  } catch (e) {
    toast('error', t('Abort failed: ', '中止失败：') + errorMessage(e))
  }
}

// ---- persistence ----

/** A draft kept for a session not loaded now, or for a project's New session. */
interface SavedDraft {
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
    const staged = stagedOf(o.staged)
    if (!draft.trim() && !staged) continue
    out[k] = { draft, staged, at: typeof o.at === 'number' ? o.at : 0 }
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

function persist(): void {
  if (restoring || !connection.url || !daemon.info) return
  const now = Date.now()
  const drafts = { ...stash.drafts }
  const fresh = { ...stash.fresh }
  for (const tab of sessions.tabs) {
    const draft = textOf(tab)
    const staged = stagedOf(tab.staged)
    const keep = !!draft.trim() || !!staged
    if (tab.file) {
      if (keep) drafts[tab.file] = { draft, staged, at: now }
      else delete drafts[tab.file]
    } else if (isDraft(tab) && !tab.sending) {
      if (keep) fresh[tab.cwd] = { draft, staged, at: now }
      else if (projectDraft(tab.cwd) === tab) delete fresh[tab.cwd]
    }
  }
  const views: SavedViews = {
    v: 2,
    daemon: { pid: daemon.info.pid, startedAt: daemon.info.startedAt },
    // The viewed session is not kept: a reload starts on the New session.
    active: null,
    drafts: newest(drafts),
    fresh: newest(fresh),
  }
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
    stash.drafts = saved?.drafts ?? {}
    stash.fresh = saved?.fresh ?? {}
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

  onEvent(Events.SessionPatch, onPatch)
  onEvent(Events.SessionClosed, (v) => {
    const tab = tabBySession(v?.session)
    if (tab) lost(tab)
  })
  onEvent(Events.SessionEditor, (v) => {
    const tab = tabBySession(v?.session)
    if (tab) tab.draft = v.text ?? ''
  })

  onReady((_info, { restarted, first }) => {
    if (first) restore()
    let gone = 0
    for (const tab of [...sessions.tabs]) {
      const viewed = tab.id === sessions.activeId
      if (tab.phase === 'parked') continue
      if (tab.session && !restarted) {
        void resubscribe(tab)
      } else if (tab.session && !tab.file) {
        if (tab.draft.trim() || tab.pending) gone++
        lost(tab, true)
      } else if (tab.file && viewed) {
        tab.session = ''
        void reopen(tab)
      } else if (tab.file) {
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
    () => [sessions.activeId, sessions.tabs.map((t) => [t.session, t.file, t.cwd, t.draft, t.pending, t.staged.modelId, t.staged.thinking].join('\u0000')).join('\u0001')],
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
