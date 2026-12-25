import type { Project, ProjectRef, SessionInfo, SessionSummary } from '@/protocol/types'
import { sameProject } from '@/stores/workspace'
import { t } from '@/lib/i18n'
import { oneLine, knownSummaryTitle, trimDir } from '@/lib/format'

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

/** A checkout can be browsed directly and via its recorded project. */
export function inProject(info: Pick<SessionInfo, 'cwd' | 'projectCwd'>, cwd: string): boolean {
  const dir = trimDir(cwd)
  return trimDir(info.cwd) === dir || (!!info.projectCwd && trimDir(info.projectCwd) === dir)
}

export function unsavedLive(live: SessionInfo[], cwd: string): SessionInfo[] {
  return live.filter(l => !l.hidden && !savedLive(l) && l.session && inProject(l, cwd))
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
  const base = trimDir(dir)
  const tilde = typed.startsWith('~') && home ? trimDir(home) : ''
  const out: string[] = []
  for (const e of entries) {
    if (e.startsWith('.') && !prefix.startsWith('.')) continue
    let full = (base === '/' ? '' : base) + '/' + e
    if (tilde && (full === tilde || full.startsWith(tilde + '/'))) full = '~' + full.slice(tilde.length)
    out.push(full + '/')
  }
  return out.filter((c) => c !== typed).slice(0, 50)
}

// ---- plan usage footer gauges ----

/** Minimum width of each branded footer gauge (icon + percentage), in CSS px. */
export const GAUGE_WIDTH = 22
/** Gap between adjacent branded footer gauges, in CSS px. */
export const GAUGE_GAP = 10
/** Maximum branded gauges shown before folding overflow into "+N". */
export const GAUGE_MAX = 6

/** Width of each unbranded vertical micro-bar, in CSS px. */
export const BAR_WIDTH = 3
/** Height of each unbranded vertical micro-bar, in CSS px. */
export const BAR_HEIGHT = 14
/** Gap between adjacent unbranded vertical micro-bars, in CSS px. */
export const BAR_GAP = 3
/** Maximum unbranded vertical bars shown before folding overflow into "+N". */
export const BAR_MAX = 10

/**
 * Computes how many footer quota items fit beside the daemon switcher and
 * settings button, reserving space for "+N" only when overflowing.
 */
export function visibleBars(count: number, footerWidth: number, branded = false): number {
  if (count <= 0) return 0
  const max = branded ? GAUGE_MAX : BAR_MAX
  const width = branded ? GAUGE_WIDTH : BAR_WIDTH
  const gap = branded ? GAUGE_GAP : BAR_GAP
  const reserved = branded ? 124 : 156
  const avail = footerWidth - reserved
  const stride = width + gap
  const slots = Math.min(max, Math.max(0, Math.floor((avail + gap) / stride)))
  if (count <= slots) return count
  const moreReserve = 22
  return Math.min(Math.max(0, max - 1), Math.max(0, Math.floor((avail - moreReserve + gap) / stride)))
}

/** Clamps a quota percentage into 0–100 (non-finite values become 0). */
export function barFillPercent(remaining: number): number {
  return Math.min(100, Math.max(0, Number.isFinite(remaining) ? remaining : 0))
}
