import type { PlanStep, Project, ProjectRef, SessionInfo, SessionSummary } from '@/protocol/types'
import { oneLine } from '@/lib/format'
import { autoName, hostPort, isLoopbackURL } from '@/lib/daemonurl'

/**
 * Pure helpers of the sidebar (no store access), so they are unit tested
 * directly: RECENTS threads with live state, project identity and Todo.
 * Plan usage lives in src/lib/quota.ts.
 */

export type RowState = 'working' | 'waiting' | ''

/** An entry of a row's ⋯ menu (RowMenu.vue). */
export interface MenuEntry {
  id: string
  label: string
  icon: string
  run: () => void
}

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
export function threadRows(list: SessionSummary[], live: SessionInfo[]): HistoryRow[] {
  const byFile = new Map(list.map((s) => [s.file, s]))
  const liveByFile = new Map(live.filter((l) => l.file).map((l) => [l.file, l]))
  const children = new Map<string, SessionSummary[]>()
  const roots: SessionSummary[] = []
  for (const s of list) {
    if (s.parentFile && s.parentFile !== s.file && byFile.has(s.parentFile)) {
      const arr = children.get(s.parentFile) ?? []
      arr.push(s)
      children.set(s.parentFile, arr)
    } else roots.push(s)
  }
  const out: HistoryRow[] = []
  const seen = new Set<string>()
  const walk = (s: SessionSummary, depth: number) => {
    if (seen.has(s.file)) return
    seen.add(s.file)
    const l = liveByFile.get(s.file)
    out.push({
      summary: s,
      depth: Math.min(depth, MAX_DEPTH),
      state: stateOf(l ? l.status : s.status),
      session: l?.session ?? s.session ?? '',
    })
    for (const c of children.get(s.file) ?? []) walk(c, depth + 1)
  }
  for (const r of roots) walk(r, 0)
  for (const s of list) walk(s, 0) // cycles: never lose a row
  return out
}

/**
 * unsavedLive lists running sessions of a directory that have no file yet
 * (another page's first run, before Pi saved it), so they can be attached.
 */
export function unsavedLive(live: SessionInfo[], cwd: string): SessionInfo[] {
  const dir = cwd.replace(/\/+$/, '')
  return live.filter((l) => !l.file && l.session && l.cwd.replace(/\/+$/, '') === dir)
}

/** The part of an open tab the RECENTS list needs (no store access here). */
export interface OpenTabRef {
  id: string
  session: string
  /** Session file, from the snapshot or the tab; empty for drafts. */
  file: string
}

/**
 * One row of the unified RECENTS list: an open tab, a history row, or both
 * (a saved session open here), or a running session of another client that
 * has no file yet.
 */
export interface RecentEntry {
  key: string
  /** Local id of the open tab showing this session, or "". */
  tab: string
  row: HistoryRow | null
  live: SessionInfo | null
}

/**
 * mergeRecents builds the single RECENTS list. A tab whose session is in
 * the project's history takes that row's place (same thread and indent);
 * the other tabs (drafts, sessions not saved yet, sessions of other
 * projects) are pinned on top, newest first; running sessions of other
 * clients without a file follow them. A session never appears twice.
 */
export function mergeRecents(tabs: OpenTabRef[], rows: HistoryRow[], fresh: SessionInfo[]): RecentEntry[] {
  const byFile = new Map(rows.map((r) => [r.summary.file, r]))
  const bySession = new Map(rows.filter((r) => r.session).map((r) => [r.session, r]))
  const tabOf = new Map<HistoryRow, string>()
  const pinned: RecentEntry[] = []
  for (const tab of tabs) {
    const row = (tab.file && byFile.get(tab.file)) || (tab.session && bySession.get(tab.session)) || null
    if (row && !tabOf.has(row)) tabOf.set(row, tab.id)
    else pinned.push({ key: 'tab:' + tab.id, tab: tab.id, row: null, live: null })
  }
  pinned.reverse()
  const taken = new Set(tabs.map((x) => x.session).filter(Boolean))
  const others: RecentEntry[] = []
  for (const l of fresh) {
    if (!l.session || taken.has(l.session) || bySession.has(l.session)) continue
    taken.add(l.session)
    others.push({ key: 'live:' + l.session, tab: '', row: null, live: l })
  }
  const listed = rows.map<RecentEntry>((r) => ({ key: 'file:' + r.summary.file, tab: tabOf.get(r) ?? '', row: r, live: null }))
  return [...pinned, ...others, ...listed]
}

export function summaryTitle(s: SessionSummary): string {
  return oneLine(s.name || s.firstMessage || s.file.replace(/^.*[\\/]/, ''))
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

// ---- Todo ----

/** planVisible: the steps are shown while any of them is not completed. */
export function planVisible(plan: PlanStep[] | undefined | null): boolean {
  return !!plan && plan.length > 0 && plan.some((s) => s.status !== 'completed')
}

/**
 * stepTone styles a Todo step's text: completed steps are faded (never
 * struck through), the step in progress is at full strength and pending
 * steps use the secondary color.
 */
export function stepTone(status: string): string {
  if (status === 'completed') return 'text-dim'
  if (status === 'in_progress') return 'text-fg font-medium'
  return 'text-muted'
}

// ---- daemon footer ----

/** isLoopback reports a daemon reached on this machine (127.0.0.0/8, ::1, localhost). */
export const isLoopback = isLoopbackURL

/**
 * daemonDisplayName names the daemon in the footer: "localhost" for a
 * loopback address, else the daemon's host name, else the URL's host.
 */
export const daemonDisplayName = autoName

/**
 * daemonAddress is the URL's host and port only: never the scheme's
 * credentials, path, query or fragment (a token may travel in the query).
 */
export const daemonAddress = hostPort

// ---- plan usage rings ----

/** Size of a plan usage ring (its SVG view box and CSS pixels). */
export const RING_SIZE = 28
/** Radius of a plan usage ring, in SVG units of its RING_SIZE view box. */
export const RING_RADIUS = 11.5

/**
 * visibleRings is how many rings fit beside the daemon name in a footer of
 * the given width (CSS px): a ring and its gap take 30px, and when some
 * plans are left out one slot becomes the "+N" ring.
 */
export function visibleRings(count: number, footerWidth: number): number {
  if (count <= 0) return 0
  // Footer padding, the settings button and at least 84px for the daemon name.
  const room = Math.max(0, footerWidth - 16 - 32 - 84)
  const slots = Math.max(1, Math.floor((room + 4) / 32))
  return count <= slots ? count : Math.max(0, slots - 1)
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
