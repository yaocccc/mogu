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
  return { draft, staged, receipt, worktree, owner: str(o.owner) || undefined, at: typeof o.at === 'number' ? o.at : 0 }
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
      // An image-only draft can survive a daemon switch, never a page reload.
      const data = draftOf(c.data, allOwners, hasCreationImages(c.id))
      return data ? [{ cwd: c.cwd, projectCwd: str(c.projectCwd) || undefined, id: c.id, released: c.released === true && !data.receipt, data }] : []
    }) : [],
    viewed: str(o.viewed),
    draftViewed: o.draftViewed === true || undefined,
    drafts: draftsOf(o.drafts, allOwners),
    fresh: draftsOf(o.fresh, allOwners),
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

// Apply only edits since this page's own last save. A page may still show an
// old draft after another page has cleared it, or have never loaded it at all.
function mergeDrafts(previous: SavedViews['drafts'], local: SavedViews['drafts'], stored: SavedViews['drafts']) {
  for (const key of new Set([...Object.keys(previous), ...Object.keys(local)])) {
    const before = previous[key], next = local[key], current = stored[key]
    if (before === next) continue
    if (!current && before?.worktree) {
      // Another page consumed the slot. Only a real edit can reclaim it;
      // a text-only edit must bring its checkout and staged choice with it.
      if (next && (next.draft !== before.draft || next.worktree !== before.worktree || !same(next.staged, before.staged))) {
        stored[key] = next
      }
      continue
    }
    // Never apply a stale target to another page's text, or merge edits
    // across different checkouts.
    if (before?.worktree !== current?.worktree) continue
    if (before?.worktree !== next?.worktree) {
      if (before?.draft !== current?.draft ||
          !same(before?.staged, current?.staged) || !same(before?.receipt, current?.receipt)) continue
      if (next) stored[key] = next
      else delete stored[key]
      continue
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
  const fresh = mergeDrafts(previous?.fresh ?? {}, local.fresh, stored.fresh)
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
  return { ...local, drafts, fresh, creations: [...creations.values()], logicalTabs: [...tabs.values()] }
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
