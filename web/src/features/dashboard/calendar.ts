import { ACTIVITY_DAYS, ACTIVITY_WEEKS } from '@/protocol/types'
import type { ActivityTotals, ActivityWindow, Dashboard, DashboardStats } from '@/protocol/types'

/**
 * Pure helpers of the dashboard: the daemon's activity window on a calendar,
 * the rules for showing statistics, and number formats. Ported from the
 * terminal client (internal/tui/render/dashboard*.go, activity_heatmap.go).
 * Dates are the daemon's calendar days ("YYYY-MM-DD"), never converted to
 * the browser's time zone.
 */

const DAY_MS = 86_400_000

/** parseDay reads "YYYY-MM-DD" as UTC midnight; NaN when malformed. */
export function parseDay(s: string): number {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s ?? '')
  if (!m) return NaN
  const ms = Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]))
  const d = new Date(ms)
  return d.getUTCFullYear() === Number(m[1]) && d.getUTCMonth() === Number(m[2]) - 1 && d.getUTCDate() === Number(m[3]) ? ms : NaN
}

export function formatDay(ms: number): string {
  return new Date(ms).toISOString().slice(0, 10)
}

/** addDays moves a "YYYY-MM-DD" day; '' when malformed. */
export function addDays(day: string, n: number): string {
  const ms = parseDay(day)
  return Number.isNaN(ms) ? '' : formatDay(ms + n * DAY_MS)
}

/** validWindow reports whether a wire window can be shown (like WireActivityWindow). */
export function validWindow(w: ActivityWindow | undefined | null): w is ActivityWindow {
  return (
    !!w &&
    !Number.isNaN(parseDay(w.start)) &&
    Number.isInteger(w.todayIndex) &&
    w.todayIndex >= 0 &&
    w.todayIndex < ACTIVITY_DAYS &&
    Array.isArray(w.counts)
  )
}

/** windowToday is the daemon's calendar day of the window's last day. */
export function windowToday(w: ActivityWindow): string {
  return addDays(w.start, w.todayIndex)
}

/**
 * zonedDay is the calendar day of `ms` in an IANA zone ('' when the zone is
 * unknown to this browser). The daemon reports its zone for information.
 */
export function zonedDay(ms: number, zone: string | undefined): string {
  if (!zone) return ''
  try {
    const parts = new Intl.DateTimeFormat('en-CA', { timeZone: zone, year: 'numeric', month: '2-digit', day: '2-digit' }).formatToParts(new Date(ms))
    const get = (type: string) => parts.find((p) => p.type === type)?.value ?? ''
    const day = `${get('year')}-${get('month')}-${get('day')}`
    return Number.isNaN(parseDay(day)) ? '' : day
  } catch {
    return ''
  }
}

/**
 * statsOf returns the statistics to show, or null. The daemon drops
 * statistics that are not for its current day; a stale (cached) snapshot of
 * the same day keeps them. A stale window from an earlier day (the cache
 * survived midnight) only keeps its heatmap.
 */
export function statsOf(d: Dashboard | null | undefined, nowMs: number): DashboardStats | null {
  const w = d?.window
  if (!validWindow(w) || !w.stats) return null
  if (d!.stale) {
    const today = zonedDay(nowMs, w.zone)
    if (today && today !== windowToday(w)) return null
  }
  return w.stats
}

// ---- heatmap ----

export interface ActivityCell {
  /** Index in window.counts. */
  index: number
  day: string
  count: number
  /** 0 = no activity, 1–4 = shade. */
  level: number
  /** After today: drawn blank. */
  future: boolean
}

export const ACTIVITY_SHADES = 5

/**
 * activityLevel ranks distinct nonzero counts within the shown days, so a
 * busy month doesn't become one colour and an outlier can't wash out the
 * ordinary days (pi-goui / TUI activityLevel).
 */
export function activityLevel(count: number, levels: number[]): number {
  if (count <= 0) return 0
  if (levels.length <= 1) return 2
  let i = 0
  while (i < levels.length && levels[i] < count) i++
  return 1 + Math.floor((i * (ACTIVITY_SHADES - 2) + Math.floor((levels.length - 1) / 2)) / (levels.length - 1))
}

/** heatmapWeeks is how many of the newest weeks fit `width` px of cells. */
export function heatmapWeeks(width: number, cell: number, gap: number): number {
  if (!(width > 0)) return ACTIVITY_WEEKS
  return Math.max(1, Math.min(ACTIVITY_WEEKS, Math.floor((width + gap) / (cell + gap))))
}

/**
 * activityGrid lays out the newest `weeks` weeks (oldest on the left) as
 * columns of seven days, Monday first. Cells after today are future.
 */
export function activityGrid(w: ActivityWindow, weeks: number = ACTIVITY_WEEKS): ActivityCell[][] {
  weeks = Math.max(1, Math.min(ACTIVITY_WEEKS, Math.floor(weeks)))
  const today = Math.min(w.todayIndex, ACTIVITY_DAYS - 1)
  const first = (ACTIVITY_WEEKS - weeks) * 7
  const start = parseDay(w.start)
  const shown: number[] = []
  for (let i = first; i <= today; i++) {
    const n = Number(w.counts[i] ?? 0)
    if (n > 0) shown.push(n)
  }
  const levels = [...new Set(shown)].sort((a, b) => a - b)
  const grid: ActivityCell[][] = []
  for (let col = 0; col < weeks; col++) {
    const column: ActivityCell[] = []
    for (let weekday = 0; weekday < 7; weekday++) {
      const index = first + col * 7 + weekday
      const future = index > today
      const count = future ? 0 : Math.max(0, Number(w.counts[index] ?? 0) || 0)
      column.push({ index, day: formatDay(start + index * DAY_MS), count, level: future ? 0 : activityLevel(count, levels), future })
    }
    grid.push(column)
  }
  return grid
}

/** weeklyCounts are the last seven days ending today, with their days. */
export function weeklyCounts(w: ActivityWindow): { day: string; count: number }[] | null {
  if (w.todayIndex < 6 || w.todayIndex >= ACTIVITY_DAYS) return null
  const out = []
  for (let i = w.todayIndex - 6; i <= w.todayIndex; i++) out.push({ day: addDays(w.start, i), count: Math.max(0, Number(w.counts[i] ?? 0) || 0) })
  return out
}

/**
 * totalsForWeeks are the unique sessions and projects of the newest `weeks`
 * weeks. byWeeks is cumulative (entry i covers the newest i+1 weeks), so
 * entries are looked up, never added together.
 */
export function totalsForWeeks(s: DashboardStats, weeks: number): ActivityTotals | null {
  if (weeks > 0 && s.byWeeks && weeks <= s.byWeeks.length) return s.byWeeks[weeks - 1]
  if (weeks === 16) return s.activityTotals ?? null
  return null
}

// ---- numbers ----

/** dashboardNumber is a compact count: 999, 1K, 1.2K, 3.4M, 1B. */
export function dashboardNumber(n: number): string {
  n = Math.max(0, Math.floor(Number(n) || 0))
  if (n < 1000) return String(n)
  for (const [scale, suffix] of [
    [1000, 'K'],
    [1_000_000, 'M'],
    [1_000_000_000, 'B'],
  ] as const) {
    if (n < 1000 * scale - scale / 20) {
      const tenths = Math.floor((n + scale / 20) / (scale / 10))
      return String(Math.floor(tenths / 10)) + (tenths % 10 ? '.' + (tenths % 10) : '') + suffix
    }
  }
  return n.toPrecision(3)
}

/** share is a percentage of a total: "42%", "<1%" for a small nonzero part. */
export function share(n: number, total: number): string {
  if (!(total > 0)) return '—'
  const pct = `${Math.round((100 * n) / total)}%`
  return pct === '0%' && n > 0 ? '<1%' : pct
}

// Token field bits of DashboardStats.tokenKnown.
export const TOKEN_INPUT = 1
export const TOKEN_OUTPUT = 2
export const TOKEN_CACHE_READ = 4
export const TOKEN_CACHE_WRITE = 8

/** tokenValue is the amount when its bit is known, else "—". */
export function tokenValue(s: DashboardStats, n: number, bit: number): string {
  return (Number(s.tokenKnown) & bit) !== 0 ? dashboardNumber(n) : '—'
}

// ---- projects ----

export interface ProjectRow {
  name: string
  count: number
  share: string
  other: boolean
}

/**
 * projectRows are the four busiest projects plus "Other". Names are base
 * names unless two of them collide, then the full path.
 */
export function projectRows(counts: { name: string; count: number }[] | undefined, otherLabel: string): ProjectRow[] {
  const list = counts ?? []
  if (!list.length) return []
  const top = list.slice(0, 4)
  const base = (p: string) => p.replace(/[\\/]+$/, '').split(/[\\/]/).pop() || p
  const rows: ProjectRow[] = top.map((c) => {
    const collides = top.some((peer) => peer.name !== c.name && base(peer.name) === base(c.name))
    return { name: collides ? c.name : base(c.name), count: Math.max(0, c.count), share: '', other: false }
  })
  if (list.length > top.length) rows.push({ name: otherLabel, count: list.slice(top.length).reduce((a, c) => a + Math.max(0, c.count), 0), share: '', other: true })
  const total = rows.reduce((a, r) => a + r.count, 0)
  for (const r of rows) r.share = share(r.count, total)
  return rows
}

export interface ModelSegment {
  name: string
  count: number
  share: string
  /** 0–3: accent strength by name order; -1: Other. */
  tone: number
}

/**
 * modelSegments ranks models by responses: at most four segments, the last
 * being "Other" when more models exist. Tones follow the name order so an
 * unchanged set of models keeps its colours.
 */
export function modelSegments(models: { name: string; count: number }[] | undefined, otherLabel: string): ModelSegment[] {
  const list = models ?? []
  const named = (list.length > 4 ? list.slice(0, 3) : list.slice()).sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0))
  const segs: ModelSegment[] = named.map((m, i) => ({ name: m.name, count: Math.max(0, m.count), share: '', tone: i }))
  if (named.length < list.length) segs.push({ name: otherLabel, count: list.slice(named.length).reduce((a, m) => a + Math.max(0, m.count), 0), share: '', tone: -1 })
  const total = segs.reduce((a, s) => a + s.count, 0)
  if (total === 0) return []
  for (const s of segs) s.share = share(s.count, total)
  return segs.sort((a, b) => b.count - a.count)
}
