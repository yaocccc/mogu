import type { OperationStatus, SessionNewParams } from '@/protocol/types'
import { obj, str } from '@/lib/values'
import { identity, routeOwner, terminal } from './routes'

/** The next model and thinking level for a draft or a native session. */
const stagedFields = ['routeId', 'thinking'] as const
export interface Staged extends Partial<Pick<SessionNewParams, typeof stagedFields[number]>> {}

/** A saved session input. The New session draft is memory-only. */
export interface SavedDraft {
  /** For local draft cleanup only, never session addressing or authorization. */
  delegatedBy?: string
  owner?: string
  receipt?: OperationStatus
  draft: string
  handoff?: boolean
  staged?: Staged
  at: number
}

/** Per daemon: persisted session inputs and open logical tabs. */
export interface SavedViews {
  logicalTabs?: { logicalId: string; cwd: string; file?: string; delegatedBy?: string }[]
  viewed?: string
  v: 3
  drafts: Record<string, SavedDraft>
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
  const handoff = o.handoff === true && !!draft.trim() ? true : undefined
  if (!keepEmpty && !draft.trim() && !staged && !receipt) return
  return {
    draft,
    delegatedBy: str(o.delegatedBy) || undefined,
    ...(handoff ? { handoff } : {}),
    staged, receipt, owner: include ? str(o.owner) || undefined : undefined, at: typeof o.at === 'number' ? o.at : 0,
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
  return {
    v: 3,
    logicalTabs: Array.isArray(o.logicalTabs) ? o.logicalTabs
      .flatMap(rawTab => {
        const x = obj(rawTab)
        return x && typeof x.logicalId === 'string' && x.logicalId && typeof x.cwd === 'string'
          ? [{ logicalId: x.logicalId, cwd: x.cwd, file: str(x.file), delegatedBy: str(x.delegatedBy) }] : []
      })
      .slice(0, MAX_SAVED_DRAFTS) : [],
    viewed: str(o.viewed),
    drafts: draftsOf(o.drafts, allOwners),
  }
}

export function newestDrafts(map: Record<string, SavedDraft>): Record<string, SavedDraft> {
  const entries = Object.entries(map)
  if (entries.length <= MAX_SAVED_DRAFTS) return map
  return Object.fromEntries(entries.sort(([, a], [, b]) => b.at - a.at).slice(0, MAX_SAVED_DRAFTS))
}

type DraftSource = Pick<SavedDraft, 'draft' | 'delegatedBy' | 'staged' | 'receipt' | 'handoff'> & { pending: string; pendingHandoff?: boolean }

export function hasDraft(data: SavedDraft) {
  return !!(data.draft.trim() || data.staged || data.receipt)
}

export function delegatedDraftId(key: string, draft: SavedDraft, parent: string) {
  if (draft.delegatedBy === parent && !draft.receipt && key.startsWith('logical:')) return key.slice('logical:'.length)
}

const same = (a: unknown, b: unknown) => a === b || JSON.stringify(a) === JSON.stringify(b)

// Apply only edits since this page's own last save. A page may still show an
// old draft after another page has cleared it, or have never loaded it at all.
function mergeDrafts(previous: SavedViews['drafts'], local: SavedViews['drafts'], stored: SavedViews['drafts'], removed?: ReadonlySet<string>) {
  for (const key of new Set([...Object.keys(previous), ...Object.keys(local), ...(removed ?? [])])) {
    const before = previous[key], next = local[key], current = stored[key]
    // A different page may have attached a pending receipt since our last save.
    if (removed?.has(key) && !next?.receipt) {
      if (!current?.receipt) delete stored[key]
      continue
    }
    if (before === next) continue
    const text = next?.draft ?? ''
    const edited = text !== (before?.draft ?? '')
    const handoffChanged = (before?.handoff ?? false) !== (next?.handoff ?? false)
    const optionsChanged = !same(before?.staged, next?.staged) || !same(before?.receipt, next?.receipt)
    if (!edited && !handoffChanged && !optionsChanged && next?.delegatedBy === before?.delegatedBy) continue
    // A stale clear must not discard newer text, and draft text and handoff
    // metadata must come from the same winning copy.
    const replace = edited ? (!!text || current?.draft === before?.draft) : (handoffChanged && !!text && current?.draft === before?.draft)
    const source = replace ? next : current
    const otherPending = current?.receipt && current.receipt.operationId !== before?.receipt?.operationId && !next?.receipt
    const draft = source?.draft ?? ''
    const data: SavedDraft = {
      ...(optionsChanged && !otherPending ? next : current ?? { owner: next?.owner }),
      draft,
      delegatedBy: next?.delegatedBy || current?.delegatedBy,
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
export function mergeSavedViews(previous: SavedViews | null, local: SavedViews, raw: unknown, removed?: Set<string>, parent?: string): SavedViews {
  const stored = readViews(raw, true)
  if (!stored) return local
  // A confirmed permanent deletion also removes drafts this page never saw.
  if (parent && removed) for (const [key, draft] of Object.entries(stored.drafts)) {
    if (!local.drafts[key] && delegatedDraftId(key, draft, parent)) removed.add(key)
  }
  const drafts = mergeDrafts(previous?.drafts ?? {}, local.drafts, stored.drafts, removed)
  const tabs = new Map(local.logicalTabs?.map(tab => [tab.logicalId, tab]))
  for (const tab of stored.logicalTabs ?? []) {
    if (drafts[identity(tab)]?.receipt && !tabs.has(tab.logicalId)) tabs.set(tab.logicalId, tab)
  }
  return { ...local, drafts, logicalTabs: [...tabs.values()] }
}

function textOf(tab: DraftSource): string {
  return [tab.pending, tab.draft].filter(Boolean).join('\n')
}

export function projectSavedDraft(tab: DraftSource, owner: SavedDraft['owner'], previous?: SavedDraft): SavedDraft {
  const draft = textOf(tab), staged = stagedOf(tab.staged), receipt = tab.receipt && !terminal(tab.receipt) ? tab.receipt : undefined
  const handoff = (tab.pendingHandoff || tab.handoff) && draft.trim() ? true : undefined
  const delegatedBy = tab.delegatedBy || previous?.delegatedBy
  if (previous && previous.delegatedBy === delegatedBy && previous.draft === draft && previous.handoff === handoff && same(previous.staged, staged)) {
    return same(previous.receipt, receipt) ? previous : { ...previous, receipt, owner }
  }
  return { draft, delegatedBy, ...(handoff ? { handoff } : {}), staged, receipt, owner, at: Date.now() }
}
