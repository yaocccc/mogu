import type { Project, ProjectRef, SessionInfo, SessionSummary } from '@/protocol/types'
import { t } from '@/lib/i18n'
import { oneLine, knownSummaryTitle } from '@/lib/format'

/**
 * Pure helpers of the sidebar (no store access), so they are unit tested
 * directly: RECENTS threads with live state and project identity.
 * Plan usage lives in src/lib/quota.ts.
 */

export const RECENT_PREVIEW = 5
export type RowState = 'working' | 'waiting' | ''

export interface HistoryRow {
  summary: SessionSummary
  depth: number
  /** From sessions.live when the session runs, else the summary's own status. */
  state: RowState
  /** Handle of the running session, if any. */
  session: string
}

/** The maximum indent of a fork thread (deeper forks keep this depth). */
export const MAX_DEPTH = 4

/** stateOf maps a session status to the RECENTS marker; idle shows none. */
export function stateOf(status: string | undefined, dialogs = 0): RowState {
  if (status === 'waiting' || dialogs > 0) return 'waiting'
  if (status === 'working') return 'working'
  return ''
}

/**
 * threadRows orders a project's history so forks follow their parent
 * (indented by depth, at most MAX_DEPTH), keeping the daemon's order (most
 * recent first) otherwise, and merges the state of running sessions. A
 * parent missing from the list makes its child a root; cycles never drop a
 * row.
 */
export const keyOf = (s: { logicalId?: string; file: string }) => s.logicalId ? 'id:' + s.logicalId : s.file

export function threadRows(list: SessionSummary[], live: SessionInfo[] | null, hidden = false): HistoryRow[] {
  const hiddenKeys = new Set(live?.filter(x => x.hidden).map(keyOf))
  if (!hidden && hiddenKeys.size) list = list.filter(x => !hiddenKeys.has(keyOf(x)))
  const byFile = new Map(list.map((s) => [keyOf(s), s]))
  const liveByFile = new Map((live ?? []).filter(keyOf).map((l) => [keyOf(l), l]))
  const children = new Map<string, SessionSummary[]>()
  const roots: SessionSummary[] = []
  for (const s of list) {
    const parent = s.parentLogicalId ? 'id:' + s.parentLogicalId : s.parentFile
    if (parent && parent !== keyOf(s) && byFile.has(parent)) {
      const arr = children.get(parent) ?? []
      arr.push(s)
      children.set(parent, arr)
    } else roots.push(s)
  }
  const out: HistoryRow[] = []
  const seen = new Set<string>()
  const walk = (s: SessionSummary, depth: number) => {
    const key = keyOf(s)
    if (seen.has(key)) return
    seen.add(key)
    const l = liveByFile.get(key)
    out.push({
      summary: s,
      depth: Math.min(depth, MAX_DEPTH),
      state: stateOf(l?.status ?? (live === null ? s.status : undefined)),
      session: l?.session ?? (live === null ? s.session : '') ?? '',
    })
    for (const c of children.get(key) ?? []) walk(c, depth + 1)
  }
  for (const r of roots) walk(r, 0)
  for (const s of list) walk(s, 0) // cycles: never lose a row
  return out
}

// A draft can reserve a logical ID before publication. A published owner
// need not expose either a file path or permission to delete it.
export function savedLive(s: SessionInfo): boolean {
  return !!(s.file || (s.logicalId && (s.source || s.availability || s.nativeDelete)))
}

/** Include unpublished sessions in this directory so they can be attached. */
export function unsavedLive(live: SessionInfo[], cwd: string): SessionInfo[] {
  const dir = cwd.replace(/\/+$/, '')
  return live.filter((l) => !l.hidden && !savedLive(l) && l.session && l.cwd.replace(/\/+$/, '') === dir)
}

/** The part of a session view of this page the RECENTS list needs (no store access here). */
export interface OpenTabRef {
  logicalId?: string
  id: string
  session: string
  /** Session file, from the snapshot or the view; empty while unsaved. */
  file: string
}

/**
 * One row of RECENTS: a history row of the project, or a running session of
 * the project that is not published yet; `tab` is this page's view of it, if any.
 */
export interface RecentEntry {
  key: string
  /** Local id of this page's view of the session, or "". */
  tab: string
  row: HistoryRow | null
  live: SessionInfo | null
}

/**
 * mergeRecents builds RECENTS: the project's unpublished sessions, then
 * its history rows. Views of this page are only matched onto
 * them (for the highlight and the live state); nothing else is added, and a
 * session never appears twice.
 */
export function mergeRecents(tabs: OpenTabRef[], rows: HistoryRow[], fresh: SessionInfo[]): RecentEntry[] {
  const byFile = new Map(rows.map((r) => [keyOf(r.summary), r]))
  const bySession = new Map(rows.filter((r) => r.session).map((r) => [r.session, r]))
  const tabOf = new Map<HistoryRow, string>()
  const tabBySession = new Map<string, string>()
  const seen = new Set<string>() // handles already shown by a history row
  for (const tab of tabs) {
    const row = (keyOf(tab) && byFile.get(keyOf(tab))) || (tab.session && bySession.get(tab.session)) || null
    if (row && tab.session) seen.add(tab.session)
    else if (tab.session) tabBySession.set(tab.session, tab.id)
    if (row && !tabOf.has(row)) tabOf.set(row, tab.id)
  }
  const others: RecentEntry[] = []
  for (const l of fresh) {
    if (!l.session || seen.has(l.session) || bySession.has(l.session)) continue
    seen.add(l.session)
    others.push({ key: 'live:' + l.session, tab: tabBySession.get(l.session) ?? '', row: null, live: l })
  }
  const listed = rows.map<RecentEntry>((r) => ({ key: r.summary.logicalId ? keyOf(r.summary) : 'file:' + r.summary.file, tab: tabOf.get(r) ?? '', row: r, live: null }))
  return [...others, ...listed]
}

export function summaryTitle(s: SessionSummary): string {
  return knownSummaryTitle(s) || (!s.logicalId && oneLine(s.file.replace(/^.*[\\/]/, ''))) || t('Untitled session', '未命名会话')
}

// ---- projects ----

export function sameProject(a: ProjectRef | null | undefined, b: ProjectRef | null | undefined): boolean {
  return !!a && !!b && a.name === b.name && a.cwd === b.cwd
}

/** projectIndex finds a project by name and directory; -1 when gone. */
export function projectIndex(list: Project[], ref: ProjectRef | null | undefined): number {
  return ref ? list.findIndex((p) => sameProject(p, ref)) : -1
}

/**
 * keepHighlight returns the index of the highlighted project after the list
 * changed (another client used, pinned or renamed one): the same project by
 * identity, else the same position clamped to the list.
 */
export function keepHighlight(list: Project[], ref: ProjectRef | null, fallback: number): number {
  const i = projectIndex(list, ref)
  if (i >= 0) return i
  return Math.max(0, Math.min(fallback, list.length - 1))
}

/** baseName of a directory, for a new project's default name. */
export function dirName(path: string): string {
  const p = path.replace(/[\\/]+$/, '')
  return p.slice(p.lastIndexOf('/') + 1) || p
}

/** A path typed on the daemon host: absolute or "~"-relative. */
export function typedPath(s: string): boolean {
  return s.startsWith('/') || s === '~' || s.startsWith('~/')
}

/**
 * dirCandidates turns an fs.dirs result into completions of the typed path,
 * hiding dot directories unless the typed name starts with a dot.
 */
export function dirCandidates(typed: string, dir: string, entries: string[], home = ''): string[] {
  const prefix = typed.endsWith('/') ? '' : typed.slice(typed.lastIndexOf('/') + 1)
  const base = dir.replace(/\/+$/, '')
  const tilde = typed.startsWith('~') && home ? home.replace(/\/+$/, '') : ''
  const out: string[] = []
  for (const e of entries) {
    if (e.startsWith('.') && !prefix.startsWith('.')) continue
    let full = (base === '/' ? '' : base) + '/' + e
    if (tilde && (full === tilde || full.startsWith(tilde + '/'))) full = '~' + full.slice(tilde.length)
    out.push(full + '/')
  }
  return out.filter((c) => c !== typed).slice(0, 50)
}

// ---- plan usage rings ----

/** Size of a plan usage ring (its SVG view box and CSS pixels). */
export const RING_SIZE = 28
/** Radius of a plan usage ring, in SVG units of its RING_SIZE view box. */
export const RING_RADIUS = 11.5

/** Up to three slots, reserving the last for "+N" only when needed.
 * A slot includes the 4px gap. Keep the settings and connection controls
 * usable even if the drawer is narrower than the desktop minimum. */
export function visibleRings(count: number, footerWidth: number): number {
  const slots = Math.min(3, Math.max(1, Math.floor((footerWidth - 104) / (RING_SIZE + 4))))
  return count <= slots ? count : slots - 1
}

/**
 * ringDash draws the remaining share as a circular stroke: the dash covers
 * remaining% of the circumference, starting at 12 o'clock (the circle is
 * rotated by -90°). Values are clamped to 0–100.
 */
export function ringDash(remaining: number, radius = RING_RADIUS): { length: number; offset: number } {
  const length = 2 * Math.PI * radius
  const share = Math.min(100, Math.max(0, Number.isFinite(remaining) ? remaining : 0)) / 100
  return { length, offset: length * (1 - share) }
}
