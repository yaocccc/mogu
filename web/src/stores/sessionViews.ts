import type { OperationStatus, SessionNewParams } from '@/protocol/types'
import { str, type Obj } from '@/lib/values'
import { nativeSpeeds, routeOwner, terminal } from './routes'
import { hasCreationImages } from './attachments'

/** The next model and thinking level for a draft or a native session. */
const stagedFields = ['routeId', 'provider', 'modelId', 'thinking'] as const
export interface Staged extends Pick<SessionNewParams, typeof stagedFields[number]> {}

/** A draft kept for a session not loaded now, or for a project's New session. */
export interface SavedDraft {
  owner?: string
  receipt?: OperationStatus
  draft: string
  staged?: Staged
  /** The Codex native speed chosen for the next turn on one route. */
  speed?: { routeId: string; level: string }
  at: number
}

/**
 * Saved per daemon (key "views"): the unsent drafts of sessions by file and
 * of projects by directory. `active` is always written empty now (older
 * pages saved the viewed session there; it is no longer restored). Version 1
 * ("tabs", a list of open tabs) is migrated once.
 */
export interface SavedViews {
  creations?: {cwd: string; id: string; released?: boolean; data: SavedDraft}[]
  logicalTabs?: { logicalId: string; cwd: string; file?: string }[]
  viewed?: string
  v: 2
  daemon: { pid: number; startedAt: number } | null
  active: { file: string; session: string; cwd: string } | null
  drafts: Record<string, SavedDraft>
  fresh: Record<string, SavedDraft>
}

/** Drafts kept on disk beyond the ones in loaded views. */
export const MAX_SAVED_DRAFTS = 100

// Older lists can contain arrays. Keep their positions when translating
// the active index, and validate every field read from browser storage.
const storedObject = (v: unknown): v is Obj => v !== null && typeof v === 'object'

export function stagedOf(v: unknown): Staged | undefined {
  if (!storedObject(v)) return
  const st: Staged = {}
  for (const key of stagedFields) {
    const value = str(v[key])
    if (value) st[key] = value
  }
  return Object.keys(st).length ? st : undefined
}

export function speedOf(v: unknown): SavedDraft['speed'] {
  if (!storedObject(v)) return
  const routeId = str(v.routeId), level = str(v.level)
  return routeId && nativeSpeeds.includes(level) ? { routeId, level } : undefined
}

function draftOf(o: unknown, keepEmpty = false): SavedDraft | undefined {
  if (!storedObject(o)) return
  const draft = str(o.draft)
  const mine = !o.owner || o.owner === routeOwner
  const staged = mine ? stagedOf(o.staged) : undefined
  const r = o.receipt as OperationStatus | undefined
  const receipt = mine && r && typeof r.operationId === 'string' && typeof r.state === 'string' && !terminal(r) ? r : undefined
  const speed = mine ? speedOf(o.speed) : undefined
  if (!keepEmpty && !draft.trim() && !staged && !receipt && !speed) return
  return { draft, staged, receipt, speed, owner: str(o.owner) || undefined, at: typeof o.at === 'number' ? o.at : 0 }
}

function draftsOf(v: unknown): Record<string, SavedDraft> {
  const out: Record<string, SavedDraft> = {}
  if (!storedObject(v)) return out
  for (const [key, value] of Object.entries(v)) {
    const data = draftOf(value)
    if (data) out[key] = data
  }
  return out
}

function viewHeader(daemon: unknown, active: unknown): Pick<SavedViews, 'v' | 'daemon' | 'active'> {
  return {
    v: 2,
    daemon: storedObject(daemon) && typeof daemon.pid === 'number' && typeof daemon.startedAt === 'number'
      ? { pid: daemon.pid, startedAt: daemon.startedAt } : null,
    active: storedObject(active) ? { file: str(active.file), session: str(active.session), cwd: str(active.cwd) } : null,
  }
}

export function decodeViews(o: unknown): SavedViews | null {
  if (!storedObject(o) || o.v !== 2) return null
  return {
    ...viewHeader(o.daemon, o.active),
    logicalTabs: Array.isArray(o.logicalTabs) ? o.logicalTabs
      .filter(x => x && typeof x.logicalId === 'string' && x.logicalId && typeof x.cwd === 'string')
      .slice(0, MAX_SAVED_DRAFTS)
      .map(x => ({ logicalId: x.logicalId, cwd: x.cwd, file: str(x.file) })) : [],
    creations: Array.isArray(o.creations) ? o.creations.flatMap(c => {
      if (!c || typeof c.cwd !== 'string' || typeof c.id !== 'string') return []
      // An image-only draft can survive a daemon switch, never a page reload.
      const data = draftOf(c.data, hasCreationImages(c.id))
      return data ? [{ cwd: c.cwd, id: c.id, released: c.released === true && !data.receipt, data }] : []
    }) : [],
    viewed: str(o.viewed),
    drafts: draftsOf(o.drafts),
    fresh: draftsOf(o.fresh),
  }
}

/** migrateTabs turns a version 1 list of open tabs into drafts by file and by project. */
export function migrateTabs(old: unknown): SavedViews | null {
  if (!storedObject(old) || !Array.isArray(old.tabs)) return null
  const drafts: Record<string, SavedDraft> = {}
  const fresh: Record<string, SavedDraft> = {}
  const now = Date.now()
  const tabs = old.tabs.filter(storedObject)
  for (const s of tabs) {
    const draft = str(s.draft)
    const staged = stagedOf(s.staged)
    if (!draft.trim() && !staged) continue
    const file = str(s.file)
    // A session that was never saved cannot be found again: its draft goes.
    if (file) drafts[file] ??= { draft, staged, at: now }
    else if (!str(s.session)) fresh[str(s.cwd)] ??= { draft, staged, at: now }
  }
  const i = typeof old.active === 'number' ? old.active : 0
  const a = tabs[Math.min(Math.max(0, i), tabs.length - 1)]
  return { ...viewHeader(old.daemon, a), drafts, fresh }
}

export function newestDrafts(map: Record<string, SavedDraft>): Record<string, SavedDraft> {
  const entries = Object.entries(map)
  if (entries.length <= MAX_SAVED_DRAFTS) return map
  return Object.fromEntries(entries.sort(([, a], [, b]) => b.at - a.at).slice(0, MAX_SAVED_DRAFTS))
}

type DraftSource = Pick<SavedDraft, 'draft' | 'staged' | 'receipt' | 'speed'> & { pending: string }

function textOf(tab: DraftSource): string {
  return tab.pending ? (tab.draft ? tab.pending + '\n' + tab.draft : tab.pending) : tab.draft
}

export function projectSavedDraft(tab: DraftSource, owner: SavedDraft['owner'], previous?: SavedDraft): SavedDraft {
  const draft = textOf(tab), staged = stagedOf(tab.staged), receipt = tab.receipt && !terminal(tab.receipt) ? tab.receipt : undefined
  const speed = speedOf(tab.speed)
  const same = previous && previous.draft === draft && JSON.stringify(previous.staged) === JSON.stringify(staged) && JSON.stringify(previous.speed) === JSON.stringify(speed)
  return { draft, staged, receipt, speed, owner, at: same ? previous.at : Date.now() }
}
