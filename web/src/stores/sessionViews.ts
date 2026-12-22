import type { OperationStatus, SessionNewParams } from '@/protocol/types'
import { obj, str } from '@/lib/values'
import { identity, routeOwner, terminal } from './routes'
import { hasCreationImages } from './attachments'

/** The next model and thinking level for a draft or a native session. */
const stagedFields = ['routeId', 'thinking'] as const
export interface Staged extends Partial<Pick<SessionNewParams, typeof stagedFields[number]>> {}

/** A draft kept for a session not loaded now, or for a project's New session. */
export interface SavedDraft {
  /** Execution directory of a New session saved under another project. */
  worktree?: string
  owner?: string
  receipt?: OperationStatus
  draft: string
  staged?: Staged
  at: number
}

/** Unsent drafts per daemon, by logical session or project directory. */
export interface SavedViews {
  creations?: {cwd: string; projectCwd?: string; id: string; released?: boolean; data: SavedDraft}[]
  logicalTabs?: { logicalId: string; cwd: string; file?: string }[]
  viewed?: string
  draftViewed?: boolean
  v: 2
  drafts: Record<string, SavedDraft>
  fresh: Record<string, SavedDraft>
  /** Only simultaneous edits to different checkouts need extra slots. */
  alternates?: { project: string; data: SavedDraft }[]
}

/** Drafts kept on disk beyond the ones in loaded views. */
export const MAX_SAVED_DRAFTS = 100

export function stagedOf(v: unknown): Staged | undefined {
  const m = obj(v)
  if (!m) return
  const st: Staged = {}
  for (const key of stagedFields) {
    const value = str(m[key])
    if (value) st[key] = value
  }
  return Object.keys(st).length ? st : undefined
}

function draftOf(raw: unknown, allOwners: boolean, keepEmpty = false): SavedDraft | undefined {
  const o = obj(raw)
  if (!o) return
  const draft = str(o.draft)
  const include = !o.owner || o.owner === routeOwner || (allOwners && typeof o.owner === 'string')
  const staged = include ? stagedOf(o.staged) : undefined
  const r = o.receipt as OperationStatus | undefined
  const receipt = include && r && typeof r.operationId === 'string' && typeof r.state === 'string' && !terminal(r) ? r : undefined
  const worktree = str(o.worktree) || undefined
  if (!keepEmpty && !draft.trim() && !staged && !receipt && !worktree) return
  return { draft, staged, receipt, worktree, owner: include ? str(o.owner) || undefined : undefined, at: typeof o.at === 'number' ? o.at : 0 }
}

function draftsOf(v: unknown, allOwners: boolean): Record<string, SavedDraft> {
  const out: Record<string, SavedDraft> = {}
  const m = obj(v)
  if (!m) return out
  for (const [key, value] of Object.entries(m)) {
    const data = draftOf(value, allOwners)
    if (data) out[key] = data
  }
  return out
}

export function decodeViews(o: unknown): SavedViews | null {
  return readViews(o, false)
}

function readViews(raw: unknown, allOwners: boolean): SavedViews | null {
  const o = obj(raw)
  if (!o || o.v !== 2) return null
  return {
    v: 2,
    logicalTabs: Array.isArray(o.logicalTabs) ? o.logicalTabs
      .flatMap(rawTab => {
        const x = obj(rawTab)
        return x && typeof x.logicalId === 'string' && x.logicalId && typeof x.cwd === 'string'
          ? [{ logicalId: x.logicalId, cwd: x.cwd, file: str(x.file) }] : []
      })
      .slice(0, MAX_SAVED_DRAFTS) : [],
    creations: Array.isArray(o.creations) ? o.creations.flatMap(rawCreation => {
      const c = obj(rawCreation)
      if (!c || typeof c.cwd !== 'string' || typeof c.id !== 'string') return []
      // Never query another page's creation or expose it as a sendable draft.
      const owner = obj(c.data)?.owner
      if (!allOwners && owner && owner !== routeOwner && !c.released) return []
      // An image-only draft can survive a daemon switch, never a page reload.
      const data = draftOf(c.data, allOwners, hasCreationImages(c.id))
      return data ? [{ cwd: c.cwd, projectCwd: str(c.projectCwd) || undefined, id: c.id, released: c.released === true && !data.receipt, data }] : []
    }) : [],
    viewed: str(o.viewed),
    draftViewed: o.draftViewed === true || undefined,
    drafts: draftsOf(o.drafts, allOwners),
    fresh: draftsOf(o.fresh, allOwners),
    alternates: Array.isArray(o.alternates) ? o.alternates.flatMap(row => {
      const entry = obj(row), project = str(entry?.project)
      const data = draftOf(entry?.data, allOwners)
      return project && data?.draft.trim() && !data.receipt ? [{ project, data }] : []
    }).slice(0, MAX_SAVED_DRAFTS) : undefined,
  }
}


export function newestDrafts(map: Record<string, SavedDraft>): Record<string, SavedDraft> {
  const entries = Object.entries(map)
  if (entries.length <= MAX_SAVED_DRAFTS) return map
  return Object.fromEntries(entries.sort(([, a], [, b]) => b.at - a.at).slice(0, MAX_SAVED_DRAFTS))
}

type DraftSource = Pick<SavedDraft, 'draft' | 'staged' | 'receipt'> & { pending: string }

export function hasDraft(data: SavedDraft) {
  return !!(data.draft.trim() || data.staged || data.receipt || data.worktree)
}

const same = (a: unknown, b: unknown) => a === b || JSON.stringify(a) === JSON.stringify(b)

type Alternates = NonNullable<SavedViews['alternates']>

// The local page still edits its own checkout, even if another page has
// claimed the primary. Only new text can create an alternate; later edits,
// clears and sends must match the copy this page last saw.
function mergeAlternate(rows: Alternates, project: string, before: SavedDraft | undefined, next: SavedDraft | undefined) {
  const index = rows.findIndex(row => row.project === project && row.data.worktree === before?.worktree)
  const matched = index >= 0 && rows[index].data.draft === before?.draft
  if (next?.draft.trim() && !next.receipt) {
    if (!matched && next.draft === before?.draft) return
    if (rows.some((row, i) => i !== index && row.project === project && row.data.worktree === next.worktree)) return
    if (!matched && index >= 0 && next.worktree === before?.worktree) return
    // A text-only edit must not replace another page's private choices
    // with this page's sanitized copy.
    const data = matched && same(before?.staged, next.staged)
      ? { ...next, staged: rows[index].data.staged, owner: rows[index].data.owner }
      : next
    rows.push({ project, data })
  }
  if (matched) rows.splice(index, 1)
}

// Apply only edits since this page's own last save. A page may still show an
// old draft after another page has cleared it, or have never loaded it at all.
function mergeDrafts(previous: SavedViews['drafts'], local: SavedViews['drafts'], stored: SavedViews['drafts'], alternates?: Alternates) {
  for (const key of new Set([...Object.keys(previous), ...Object.keys(local)])) {
    const before = previous[key], next = local[key], current = stored[key]
    if (before === next) continue
    if (alternates) {
      if (!current) {
        // A consumed slot cannot be reclaimed by changing only the target.
        if (next && (!before?.draft || before.draft !== next.draft)) stored[key] = next
        continue
      }
      const moved = before?.worktree !== next?.worktree
      // Never move another page's newer text or receipt to a stale target.
      if (before?.worktree !== current.worktree || (moved && before?.draft !== current.draft)) {
        if (!next || next.worktree !== current.worktree) mergeAlternate(alternates, key, before, next)
        continue
      }
      if (moved || !next) {
        if (current.receipt || current.draft !== before?.draft) continue
        if (next) stored[key] = next
        else {
          const index = alternates.findIndex(row => row.project === key)
          if (index < 0) delete stored[key]
          else stored[key] = alternates.splice(index, 1)[0].data
        }
        continue
      }
    }
    const text = next?.draft ?? ''
    const edited = text !== (before?.draft ?? '')
    const optionsChanged = !same(before?.staged, next?.staged) || !same(before?.receipt, next?.receipt)
    if (!edited && !optionsChanged) continue
    // A stale clear must not discard newer text. A text-only edit must
    // preserve the submitting page's private model choice and receipt.
    const replace = edited && (!!text || current?.draft === before?.draft)
    const otherPending = current?.receipt && current.receipt.operationId !== before?.receipt?.operationId && !next?.receipt
    const data = {
      ...(optionsChanged && !otherPending ? next : current ?? { owner: next?.owner }),
      draft: replace ? text : current?.draft ?? '',
      at: Math.max(next?.at ?? 0, current?.at ?? 0),
    }
    if (hasDraft(data)) stored[key] = data
    else delete stored[key]
  }
  return newestDrafts(stored)
}

/** Preserve other pages' edits only on disk. Never hydrate their private
 * choices and receipts into this page or use them as its edit baseline. */
export function mergeSavedViews(previous: SavedViews | null, local: SavedViews, raw: unknown, removed?: ReadonlySet<string>): SavedViews {
  const stored = readViews(raw, true)
  if (!stored) return local
  // A confirmed permanent deletion also removes drafts this page never saw.
  if (removed) for (const key of removed) delete stored.drafts[key]
  const drafts = mergeDrafts(previous?.drafts ?? {}, local.drafts, stored.drafts)
  const alternates = stored.alternates ?? []
  const fresh = mergeDrafts(previous?.fresh ?? {}, local.fresh, stored.fresh, alternates)
  const creations = new Map(stored.creations?.map(c => [c.id, c]))
  const before = new Map(previous?.creations?.map(c => [c.id, c]))
  for (const row of local.creations ?? []) {
    const prior = before.get(row.id)
    if (prior?.cwd !== row.cwd || prior.projectCwd !== row.projectCwd || prior.released !== row.released || !same(prior.data, row.data)) creations.set(row.id, row)
    before.delete(row.id)
  }
  for (const id of before.keys()) creations.delete(id)
  const tabs = new Map(local.logicalTabs?.map(tab => [tab.logicalId, tab]))
  for (const tab of stored.logicalTabs ?? []) {
    if (drafts[identity(tab)]?.receipt && !tabs.has(tab.logicalId)) tabs.set(tab.logicalId, tab)
  }
  return { ...local, drafts, fresh, alternates: alternates.length ? alternates.slice(-MAX_SAVED_DRAFTS) : undefined,
    creations: [...creations.values()], logicalTabs: [...tabs.values()] }
}

/** Swap on disk, then expose only choices owned by this page. */
export function selectSavedDraft(views: SavedViews, project: string, cwd: string): SavedDraft | undefined {
  const primary = views.fresh[project]
  if (!primary || primary.receipt) return
  if ((primary.worktree ?? project) !== cwd) {
    const rows = views.alternates
    const index = rows?.findIndex(a => a.project === project && (a.data.worktree ?? project) === cwd) ?? -1
    if (!rows || index < 0) return
    views.fresh[project] = rows[index].data
    if (primary.draft.trim()) rows[index].data = primary
    else rows.splice(index, 1)
  }
  return draftOf(views.fresh[project], false)
}

function textOf(tab: DraftSource): string {
  return [tab.pending, tab.draft].filter(Boolean).join('\n')
}

export function projectSavedDraft(tab: DraftSource, owner: SavedDraft['owner'], previous?: SavedDraft, worktree?: string): SavedDraft {
  const draft = textOf(tab), staged = stagedOf(tab.staged), receipt = tab.receipt && !terminal(tab.receipt) ? tab.receipt : undefined
  if (previous && previous.worktree === worktree && previous.draft === draft && same(previous.staged, staged)) {
    return same(previous.receipt, receipt) ? previous : { ...previous, receipt, owner }
  }
  return { draft, staged, receipt, worktree, owner, at: Date.now() }
}
