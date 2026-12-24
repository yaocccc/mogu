import type { OperationStatus, SessionNewParams } from '@/protocol/types'
import { obj, str } from '@/lib/values'
import { identity, routeOwner, terminal } from './routes'
import { hasCreationImages } from './attachments'

/** The next model and thinking level for a draft or a native session. */
const stagedFields = ['routeId', 'thinking'] as const
export interface Staged extends Partial<Pick<SessionNewParams, typeof stagedFields[number]>> {}

/** A saved session input or the daemon's single New session input. */
export interface SavedDraft {
  /** A checkout is meaningful only within the project where it was chosen. */
  projectCwd?: string
  worktree?: string
  owner?: string
  receipt?: OperationStatus
  draft: string
  handoff?: boolean
  handoffBackend?: string
  staged?: Staged
  at: number
}

/** Per daemon: one New session draft, plus inputs by logical session. */
export interface SavedViews {
  creations?: {cwd: string; projectCwd?: string; id: string; released?: boolean; data: SavedDraft}[]
  logicalTabs?: { logicalId: string; cwd: string; file?: string }[]
  viewed?: string
  draftViewed?: boolean
  v: 3
  drafts: Record<string, SavedDraft>
  fresh?: SavedDraft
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
  const handoff = o.handoff === true && !!draft.trim() ? true : undefined
  const handoffBackend = draft.trim() ? str(o.handoffBackend) || undefined : undefined
  if (!keepEmpty && !draft.trim() && !staged && !receipt && !worktree) return
  return {
    draft,
    ...(handoff ? { handoff } : {}),
    ...(handoffBackend ? { handoffBackend } : {}),
    staged, receipt, worktree, projectCwd: str(o.projectCwd) || undefined, owner: include ? str(o.owner) || undefined : undefined, at: typeof o.at === 'number' ? o.at : 0,
  }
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
  if (!o || o.v !== 3) return null
  const creations = Array.isArray(o.creations) ? o.creations : []
  return {
    v: 3,
    logicalTabs: Array.isArray(o.logicalTabs) ? o.logicalTabs
      .flatMap(rawTab => {
        const x = obj(rawTab)
        return x && typeof x.logicalId === 'string' && x.logicalId && typeof x.cwd === 'string'
          ? [{ logicalId: x.logicalId, cwd: x.cwd, file: str(x.file) }] : []
      })
      .slice(0, MAX_SAVED_DRAFTS) : [],
    creations: creations.flatMap(rawCreation => {
      const c = obj(rawCreation)
      if (!c || typeof c.cwd !== 'string' || typeof c.id !== 'string') return []
      // Never query another page's creation or expose it as a sendable draft.
      const owner = obj(c.data)?.owner
      if (!allOwners && owner && owner !== routeOwner && !c.released) return []
      // An image-only draft can survive a daemon switch, never a page reload.
      const data = draftOf(c.data, allOwners, hasCreationImages(c.id))
      if (!data) return []
      const released = c.released === true && !data.receipt
      // Drop legacy standalone handoff drafts and empty released shells.
      if (released && (str(c.handoffBackend) || (c.id.startsWith('draft-') && data.handoff) ||
          (!data.draft.trim() && !hasCreationImages(c.id)))) return []
      return [{
        cwd: c.cwd, projectCwd: str(c.projectCwd) || undefined, id: c.id, data,
        released,
      }]
    }),
    viewed: str(o.viewed),
    draftViewed: o.draftViewed === true || undefined,
    drafts: draftsOf(o.drafts, allOwners),
    fresh: draftOf(o.fresh, allOwners),
  }
}

export function newestDrafts(map: Record<string, SavedDraft>): Record<string, SavedDraft> {
  const entries = Object.entries(map)
  if (entries.length <= MAX_SAVED_DRAFTS) return map
  return Object.fromEntries(entries.sort(([, a], [, b]) => b.at - a.at).slice(0, MAX_SAVED_DRAFTS))
}

type DraftSource = Pick<SavedDraft, 'draft' | 'staged' | 'receipt' | 'handoff' | 'handoffBackend'> & { pending: string; pendingHandoff?: boolean }

export function hasDraft(data: SavedDraft) {
  return !!(data.draft.trim() || data.staged || data.receipt || data.worktree)
}

const same = (a: unknown, b: unknown) => a === b || JSON.stringify(a) === JSON.stringify(b)

// A stale clear, send or checkout change cannot move or remove newer input.
// A text-only edit must not expose or overwrite another page's private choice.
function mergeFresh(before?: SavedDraft, next?: SavedDraft, current?: SavedDraft): SavedDraft | undefined {
  if (before === next) return current
  const textChanged = (before?.draft ?? '') !== (next?.draft ?? '')
  if (!current) return !before || (textChanged && next?.draft) ? next : undefined
  const stale = before?.draft !== current.draft || before?.worktree !== current.worktree || before?.projectCwd !== current.projectCwd
  if (current.receipt || (stale && (!textChanged || !next?.draft))) return current
  if (current.owner && current.owner !== routeOwner && same(before?.staged, next?.staged)) {
    const data = { ...next, draft: next?.draft ?? '', at: next?.at ?? current.at, staged: current.staged, owner: current.owner }
    return hasDraft(data) ? data : undefined
  }
  return next
}

// Apply only edits since this page's own last save. A page may still show an
// old draft after another page has cleared it, or have never loaded it at all.
function mergeDrafts(previous: SavedViews['drafts'], local: SavedViews['drafts'], stored: SavedViews['drafts']) {
  for (const key of new Set([...Object.keys(previous), ...Object.keys(local)])) {
    const before = previous[key], next = local[key], current = stored[key]
    if (before === next) continue
    const text = next?.draft ?? ''
    const edited = text !== (before?.draft ?? '')
    const handoffChanged = (before?.handoff ?? false) !== (next?.handoff ?? false)
    const optionsChanged = !same(before?.staged, next?.staged) || !same(before?.receipt, next?.receipt)
    if (!edited && !handoffChanged && !optionsChanged) continue
    // A stale clear must not discard newer text, and draft text and handoff
    // metadata must come from the same winning copy.
    const replace = edited ? (!!text || current?.draft === before?.draft) : (handoffChanged && !!text && current?.draft === before?.draft)
    const source = replace ? next : current
    const otherPending = current?.receipt && current.receipt.operationId !== before?.receipt?.operationId && !next?.receipt
    const draft = source?.draft ?? ''
    const data: SavedDraft = {
      ...(optionsChanged && !otherPending ? next : current ?? { owner: next?.owner }),
      draft,
      at: Math.max(next?.at ?? 0, current?.at ?? 0),
    }
    if (draft.trim() && source?.handoff) data.handoff = true
    else delete data.handoff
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
  const fresh = mergeFresh(previous?.fresh, local.fresh, stored.fresh)
  const creations = new Map(stored.creations?.map(c => [c.id, c]))
  const before = new Map(previous?.creations?.map(c => [c.id, c]))
  for (const row of local.creations ?? []) {
    const prior = before.get(row.id)
    if (prior?.cwd !== row.cwd || prior.projectCwd !== row.projectCwd ||
        prior.released !== row.released || !same(prior.data, row.data)) creations.set(row.id, row)
    before.delete(row.id)
  }
  for (const id of before.keys()) creations.delete(id)
  const tabs = new Map(local.logicalTabs?.map(tab => [tab.logicalId, tab]))
  for (const tab of stored.logicalTabs ?? []) {
    if (drafts[identity(tab)]?.receipt && !tabs.has(tab.logicalId)) tabs.set(tab.logicalId, tab)
  }
  return { ...local, drafts, fresh,
    creations: [...creations.values()], logicalTabs: [...tabs.values()] }
}

function textOf(tab: DraftSource): string {
  return [tab.pending, tab.draft].filter(Boolean).join('\n')
}

export function projectSavedDraft(tab: DraftSource, owner: SavedDraft['owner'], previous?: SavedDraft, worktree?: string, projectCwd?: string): SavedDraft {
  const draft = textOf(tab), staged = stagedOf(tab.staged), receipt = tab.receipt && !terminal(tab.receipt) ? tab.receipt : undefined
  const handoff = (tab.pendingHandoff || tab.handoff) && draft.trim() ? true : undefined
  const handoffBackend = draft.trim() && tab.handoffBackend ? tab.handoffBackend : undefined
  if (previous && previous.projectCwd === projectCwd && previous.worktree === worktree && previous.draft === draft &&
      previous.handoff === handoff && previous.handoffBackend === handoffBackend && same(previous.staged, staged)) {
    return same(previous.receipt, receipt) ? previous : { ...previous, receipt, owner }
  }
  return { draft, ...(handoff ? { handoff } : {}), ...(handoffBackend ? { handoffBackend } : {}), staged, receipt, worktree, projectCwd, owner, at: Date.now() }
}
