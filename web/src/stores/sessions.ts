import { computed, markRaw, reactive, watch } from 'vue'
import { applyPatch, normalizeSnapshot } from '@/protocol/apply'
import { Codes, Events, Methods } from '@/protocol/types'
import type { Behavior, DaemonInfo, Image, Patch, SessionInfo, SessionMeta, Snapshot } from '@/protocol/types'
import { LocalCodes, MoguError, errorCode, errorMessage } from '@/protocol/errors'
import { t } from '@/lib/i18n'
import { localId } from '@/lib/id'
import { call, connection, isOpen, onEvent, onLeave, onReady, onReset } from './connection'
import { daemon } from './daemon'
import { loadPref, savePref } from './prefs'
import { toast } from './ui'
import { workspace } from './workspace'

/**
 * Tabs and their sessions. Which sessions are open and unsent drafts are
 * client state; the daemon owns everything inside a session.
 *
 * Life of a tab:
 *   draft ──first send──▶ session.new → session.subscribe → session.prompt
 *   file  ──────────────▶ session.open → session.subscribe
 *   live handle ────────▶ session.subscribe
 * A subscribed tab applies session.patch in revision order; a gap or a
 * mismatched item resubscribes. A handle the daemon no longer knows
 * (not_found, daemon restart) is reopened by file, or kept as a draft when
 * the session was never saved. Closing a tab unsubscribes; it never stops a
 * running task. A send whose outcome is unknown is never retried: the text
 * goes back into the draft.
 */

export type TabPhase = 'draft' | 'opening' | 'subscribing' | 'ready'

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
  /** Finished in the background since last focused. */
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
})

export const activeTab = computed<Tab | null>(() => sessions.tabs.find((t) => t.id === sessions.activeId) ?? null)

// Per-tab bookkeeping that the UI never renders.
interface Runtime {
  subToken: number
  openToken: number
  buffer: Patch[]
  wasWorking: boolean
  /**
   * User messages in the transcript when the pending text was sent; -1 while
   * unknown. The pending bubble goes once the transcript has one more, so
   * the message is never shown twice while the prompt reply is on its way;
   * `delivered` then records that the text is in the session already.
   */
  pendingUsers: number
  delivered: boolean
}
const runtime = new Map<string, Runtime>()
function rt(tab: Tab): Runtime {
  let r = runtime.get(tab.id)
  if (!r) runtime.set(tab.id, (r = { subToken: 0, openToken: 0, buffer: [], wasWorking: false, pendingUsers: -1, delivered: false }))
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
  return tab.phase === 'ready' && (tab.snapshot?.items.length ?? 0) === 0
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

function userCount(s: Snapshot | null): number {
  return s ? s.items.reduce((n, i) => n + (i.role === 'user' ? 1 : 0), 0) : 0
}

// ---- tab management ----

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

export function activate(id: string): void {
  const tab = getTab(id)
  if (!tab) return
  sessions.activeId = id
  tab.unread = false
}

/** newDraft focuses an empty draft in the current project, creating one if needed. */
export function newDraft(cwd = workspace.cwd): Tab {
  const empty = sessions.tabs.find((t) => isDraft(t) && !t.draft && !t.sending && !t.pending)
  if (empty) {
    empty.cwd = cwd || empty.cwd
    activate(empty.id)
    return sessions.tabs.find((t) => t.id === empty.id)!
  }
  const tab = makeTab({ cwd })
  sessions.tabs.push(tab)
  activate(tab.id)
  return sessions.tabs[sessions.tabs.length - 1]
}

export interface OpenTarget {
  /** A running session's handle. */
  session?: string
  /** A session file (history). */
  file?: string
  cwd?: string
}

/** openSession focuses the tab of a session, opening it when needed. */
export function openSession(target: OpenTarget): Tab | null {
  const existing = tabBySession(target.session ?? '') ?? tabByFile(target.file ?? '')
  if (existing) {
    activate(existing.id)
    if (existing.session && existing.phase !== 'ready' && existing.phase !== 'subscribing') void resubscribe(existing)
    return existing
  }
  if (!target.session && !target.file) return null
  sessions.tabs.push(makeTab({ session: target.session ?? '', file: target.file ?? '', cwd: target.cwd ?? '', phase: 'opening' }))
  const tab = sessions.tabs[sessions.tabs.length - 1]
  activate(tab.id)
  if (tab.session) void resubscribe(tab)
  else void reopen(tab)
  return tab
}

/**
 * closeTab removes a tab and unsubscribes from its session. A running task
 * keeps running in the background.
 */
export function closeTab(id: string): void {
  const i = sessions.tabs.findIndex((t) => t.id === id)
  if (i < 0) return
  const [tab] = sessions.tabs.splice(i, 1)
  runtime.delete(tab.id)
  if (tab.session && isOpen()) {
    const busy = isBusy(tab)
    call(Methods.SessionUnsubscribe, { session: tab.session }).catch(() => {})
    if (busy) toast('info', t('The task keeps running in the background', '任务仍在后台运行'))
  }
  if (sessions.activeId === id) {
    const next = sessions.tabs[Math.min(i, sessions.tabs.length - 1)]
    if (next) activate(next.id)
    else newDraft()
  }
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
  const raw = await call(Methods.SessionSubscribe, { session: handle })
  const cur = getTab(tab.id)
  if (!cur || r.subToken !== token || cur.session !== handle) return // closed or rebound meanwhile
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
  setSnapshot(cur, snap)
  cur.phase = 'ready'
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
      // Another tab already shows it: keep one tab per session.
      const wasActive = sessions.activeId === cur.id
      closeTab(cur.id)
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
      cur.file = ''
      cur.snapshot = null
      cur.phase = 'draft'
      return
    }
    if (errorCode(e) === Codes.Unknown || errorCode(e) === LocalCodes.NotConnected) return // reopened on reconnect
    toast('error', t('Opening the session failed: ', '打开会话失败：') + errorMessage(e))
  }
}

/** lost: the daemon no longer knows the handle. Reopen by file, or keep a draft. */
function lost(tab: Tab, quiet = false): void {
  tab.session = ''
  rt(tab).subToken++
  if (tab.file) {
    void reopen(tab)
    return
  }
  if (tab.pending) {
    tab.draft = tab.draft ? tab.pending + '\n' + tab.draft : tab.pending
    tab.pending = ''
  }
  tab.sending = false
  tab.snapshot = null
  tab.phase = 'draft'
  if (!quiet) {
    toast('warning', t('The session no longer runs on the daemon and was never saved; kept as a draft', '会话已不在 daemon 上运行且尚未保存，已保留为草稿'))
  }
}

function setSnapshot(tab: Tab, snap: Snapshot): void {
  tab.snapshot = markRaw(snap)
  const m = snap.meta
  if (m?.file) tab.file = m.file
  if (m?.cwd) tab.cwd = m.cwd
  const r = rt(tab)
  const working = !!m?.working?.active
  if (r.wasWorking && !working && sessions.activeId !== tab.id) tab.unread = true
  r.wasWorking = working
  if (tab.pending && r.pendingUsers >= 0 && userCount(snap) > r.pendingUsers) {
    tab.pending = ''
    r.pendingUsers = -1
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
  rt(tab).pendingUsers = tab.session ? userCount(tab.snapshot) : -1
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
    // The tab was closed meanwhile: nobody will use the new session.
    call(Methods.SessionClose, { session: info.session, force: false }).catch(() => {})
    return false
  }
  cur.session = info.session
  cur.staged = {}
  if (info.cwd) cur.cwd = info.cwd
  try {
    await subscribeTab(cur)
    if (getTab(id)?.session !== info.session) return false
    rt(cur).pendingUsers = userCount(cur.snapshot)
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

interface SavedTab {
  session: string
  file: string
  cwd: string
  draft: string
  staged?: Staged
}
interface SavedTabs {
  daemon: { pid: number; startedAt: number } | null
  active: number
  tabs: SavedTab[]
}

let restoring = false

function persist(): void {
  if (restoring || !connection.url || !daemon.info) return
  const tabs = sessions.tabs
    .filter((t) => t.session || t.file || t.draft.trim() || t.pending)
    .map<SavedTab>((t) => ({ session: t.session, file: t.file, cwd: t.cwd, draft: t.pending ? (t.draft ? t.pending + '\n' + t.draft : t.pending) : t.draft, staged: t.staged }))
  const active = Math.max(0, sessions.tabs.filter((t) => t.session || t.file || t.draft.trim() || t.pending).findIndex((t) => t.id === sessions.activeId))
  savePref('tabs', { daemon: { pid: daemon.info.pid, startedAt: daemon.info.startedAt }, active, tabs } satisfies SavedTabs, 'daemon')
}

function restore(info: DaemonInfo): void {
  const saved = loadPref<SavedTabs | null>('tabs', null, 'daemon')
  restoring = true
  try {
    const same = !!saved?.daemon && saved.daemon.pid === info.pid && saved.daemon.startedAt === info.startedAt
    const restored: Tab[] = []
    for (const s of saved?.tabs ?? []) {
      if (!s || typeof s !== 'object') continue
      const session = same && typeof s.session === 'string' ? s.session : ''
      const file = typeof s.file === 'string' ? s.file : ''
      const draft = typeof s.draft === 'string' ? s.draft : ''
      if (!session && !file && !draft.trim()) continue
      if ((session && restored.some((t) => t.session === session)) || (file && restored.some((t) => t.file === file))) continue
      restored.push(makeTab({ session, file, cwd: typeof s.cwd === 'string' ? s.cwd : '', draft, staged: s.staged ?? {}, phase: session || file ? 'opening' : 'draft' }))
    }
    if (restored.length === 0) return
    sessions.tabs.splice(0, sessions.tabs.length, ...restored)
    const active = sessions.tabs[Math.min(Math.max(0, saved?.active ?? 0), sessions.tabs.length - 1)]
    activate(active.id)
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

  onReady((info, { restarted, first }) => {
    if (first) restore(info)
    let lostDrafts = 0
    for (const tab of [...sessions.tabs]) {
      if (tab.session && !restarted) {
        void resubscribe(tab)
      } else if (tab.session && !tab.file) {
        lostDrafts++
        lost(tab, true)
      } else if (tab.file) {
        tab.session = ''
        void reopen(tab)
      }
    }
    if (sessions.tabs.length === 0) newDraft()
    if (!getTab(sessions.activeId)) activate(sessions.tabs[0].id)
    if (!first) {
      if (restarted && lostDrafts > 0) toast('warning', t('The daemon restarted · unsaved sessions were kept as drafts; the others were reopened', 'daemon 已重启 · 未保存的会话已保留为草稿，其余会话已重新打开'))
      else if (restarted) toast('info', t('The daemon restarted · sessions reopened', 'daemon 已重启 · 已重新打开会话'))
      else toast('success', t('Reconnected to the daemon', '已重新连接 daemon'))
    }
    persist()
  })

  onReset(() => {
    sessions.tabs.splice(0)
    sessions.activeId = ''
    runtime.clear()
  })

  // Drafts follow the selected project.
  watch(
    () => workspace.cwd,
    (cwd) => {
      if (!cwd) return
      for (const tab of sessions.tabs) if (isDraft(tab) && !tab.sending) tab.cwd = cwd
    },
  )

  // Save tabs and drafts (debounced) whenever they change, and at once when
  // leaving a daemon (a switch or a disconnect), before its state is reset.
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
  if (typeof window !== 'undefined') window.addEventListener('pagehide', persist)
}

/** For tests: the patches buffered while a tab subscribes. */
export function _bufferedPatches(id: string): Patch[] {
  const tab = getTab(id)
  return tab ? [...rt(tab).buffer] : []
}

/** Session identity check used by features: is this snapshot's session the tab's? */
export function snapshotOf(tab: Tab | null | undefined): Snapshot | null {
  return tab?.snapshot ?? null
}

export { userCount as _userCount }
