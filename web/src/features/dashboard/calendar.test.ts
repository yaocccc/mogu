// @vitest-environment node
import { describe, expect, it } from 'vitest'
import type { ActivityWindow, Dashboard, DashboardStats } from '@/protocol/types'
import {
  activityGrid,
  activityLevel,
  addDays,
  dashboardNumber,
  heatmapWeeks,
  modelSegments,
  projectRows,
  statsOf,
  tokenValue,
  totalsForWeeks,
  validWindow,
  weeklyCounts,
  windowToday,
  zonedDay,
} from './calendar'

function stats(over: Partial<DashboardStats> = {}): DashboardStats {
  return {
    todaySessions: 1,
    todayTurns: 2,
    todayProjects: 1,
    todayTools: 3,
    input: 0,
    output: 0,
    cacheRead: 0,
    cacheWrite: 0,
    usageRecorded: true,
    tokenKnown: 0,
    ...over,
  }
}

// 2026-03-23 is a Monday; today (index 250) is Saturday 2026-11-28.
function win(over: Partial<ActivityWindow> = {}): ActivityWindow {
  const counts = new Array(36 * 7).fill(0)
  counts[0] = 4
  counts[249] = 1
  counts[250] = 9
  counts[251] = 99 // after today: never shown
  return { start: '2026-03-23', todayIndex: 250, counts, asOf: 0, zone: 'UTC', ...over }
}

describe('activity calendar', () => {
  it('maps the window onto Monday-first weeks of daemon calendar days', () => {
    const w = win()
    expect(windowToday(w)).toBe('2026-11-28')
    const grid = activityGrid(w)
    expect(grid).toHaveLength(36)
    expect(grid[0][0]).toMatchObject({ index: 0, day: '2026-03-23', count: 4, future: false })
    expect(new Date(grid[3][0].day + 'T00:00:00Z').getUTCDay()).toBe(1) // every column starts on a Monday
    const last = grid[35]
    expect(last.map((c) => c.day)).toEqual(['2026-11-23', '2026-11-24', '2026-11-25', '2026-11-26', '2026-11-27', '2026-11-28', '2026-11-29'])
    expect(last[5]).toMatchObject({ index: 250, count: 9, future: false })
    expect(last[6]).toMatchObject({ index: 251, count: 0, level: 0, future: true })
  })

  it('shows the newest weeks that fit and ranks levels within them', () => {
    const w = win()
    const grid = activityGrid(w, 4)
    expect(grid).toHaveLength(4)
    expect(grid[0][0].index).toBe(32 * 7)
    // Only 1 and 9 are shown: the old 4 does not take part in the ranking.
    expect(grid[3][4].level).toBe(1)
    expect(grid[3][5].level).toBe(4)
    expect(activityLevel(0, [1, 2])).toBe(0)
    expect(activityLevel(5, [5])).toBe(2)
    expect(heatmapWeeks(0, 11, 3)).toBe(1)
    expect(heatmapWeeks(14 * 10 - 3, 11, 3)).toBe(10)
    expect(activityGrid(w, heatmapWeeks(5000, 11, 3))).toHaveLength(36)
  })

  it('counts only the displayed weeks, including the current partial week', () => {
    const w = win({ counts: new Array(10 * 7).fill(0), todayIndex: 63 })
    expect(activityGrid(w, 40)).toHaveLength(10)
    const grid = activityGrid(w, 6)
    expect(grid).toHaveLength(6)
    expect(grid[0][0].index).toBe(28)
    expect(grid[5][0].day).toBe(windowToday(w))
    expect(grid[5][1].future).toBe(true)
  })

  it('rejects malformed windows and reads the last seven days', () => {
    expect(validWindow(win({ start: '2026-02-30' }))).toBe(false)
    expect(validWindow(win({ todayIndex: 7, counts: new Array(7).fill(0) }))).toBe(false)
    expect(validWindow(win())).toBe(true)
    const days = weeklyCounts(win())!
    expect(days.map((d) => d.count)).toEqual([0, 0, 0, 0, 0, 1, 9])
    expect(days[6].day).toBe('2026-11-28')
    expect(weeklyCounts(win({ todayIndex: 3 }))).toBeNull()
    expect(addDays('2026-12-31', 1)).toBe('2027-01-01')
  })

  it('looks totals up in the cumulative byWeeks list instead of adding them', () => {
    const s = stats({ byWeeks: [{ sessions: 2, projects: 1 }, { sessions: 3, projects: 1 }, { sessions: 3, projects: 2 }], activityTotals: { sessions: 9, projects: 4 } })
    expect(totalsForWeeks(s, 2)).toEqual({ sessions: 3, projects: 1 })
    expect(totalsForWeeks(s, 3)).toEqual({ sessions: 3, projects: 2 })
    expect(totalsForWeeks(s, 16)).toEqual({ sessions: 9, projects: 4 })
    expect(totalsForWeeks(s, 20)).toBeNull()
  })
})

describe('stale rule', () => {
  const noon = Date.UTC(2026, 10, 28, 12) // 2026-11-28 in UTC
  it('keeps statistics of a fresh or same-day cached snapshot', () => {
    const d: Dashboard = { revision: 1, window: win({ stats: stats() }) }
    expect(statsOf(d, noon)).not.toBeNull()
    expect(statsOf({ ...d, stale: true }, noon)).not.toBeNull()
  })
  it('keeps only the heatmap of a cached snapshot from an earlier day', () => {
    const d: Dashboard = { revision: 1, stale: true, window: win({ stats: stats() }) }
    expect(statsOf(d, noon + 86_400_000)).toBeNull()
    // The daemon's zone decides the day: 16:00 UTC on the 28th is already the 29th in Tokyo.
    expect(statsOf({ ...d, window: win({ stats: stats(), zone: 'Asia/Tokyo' }) }, Date.UTC(2026, 10, 28, 16))).toBeNull()
    expect(statsOf({ ...d, window: win({ stats: stats(), zone: 'Asia/Tokyo' }) }, Date.UTC(2026, 10, 28, 10))).not.toBeNull()
  })
  it('has no statistics without a window or when the daemon dropped them', () => {
    expect(statsOf(null, noon)).toBeNull()
    expect(statsOf({ revision: 1, loading: true }, noon)).toBeNull()
    expect(statsOf({ revision: 1, stale: true, window: win() }, noon)).toBeNull()
    expect(zonedDay(noon, 'Not/AZone')).toBe('')
    expect(zonedDay(noon, 'UTC')).toBe('2026-11-28')
  })
})

describe('widget data', () => {
  it('formats compact numbers like the terminal client', () => {
    expect(['999', '1K', '1.2K', '1M', '3.5M', '1B'].join()).toBe(
      [999, 1000, 1234, 999_960, 3_456_789, 1_000_000_000].map(dashboardNumber).join(),
    )
  })
  it('shows only known token amounts', () => {
    const s = stats({ input: 1500, output: 20, tokenKnown: 1 })
    expect(tokenValue(s, s.input, 1)).toBe('1.5K')
    expect(tokenValue(s, s.output, 2)).toBe('—')
  })
  it('ranks projects and models with an Other bucket', () => {
    const rows = projectRows(
      [
        { name: '/a/web', count: 6 },
        { name: '/b/web', count: 2 },
        { name: '/c/api', count: 1 },
        { name: '/d/cli', count: 1 },
        { name: '/e/doc', count: 1 },
        { name: '/f/x', count: 1 },
      ],
      'Other',
    )
    expect(rows.map((r) => r.name)).toEqual(['/a/web', '/b/web', 'api', 'cli', 'Other'])
    expect(rows.map((r) => r.share)).toEqual(['50%', '17%', '8%', '8%', '17%'])
    const segs = modelSegments(
      [
        { name: 'b', count: 5 },
        { name: 'a', count: 3 },
        { name: 'c', count: 1 },
        { name: 'd', count: 1 },
        { name: 'e', count: 1 },
      ],
      'Other',
    )
    expect(segs.map((s) => [s.name, s.tone])).toEqual([
      ['b', 1],
      ['a', 0],
      ['Other', -1],
      ['c', 2],
    ])
    expect(modelSegments([{ name: 'x', count: 0 }], 'Other')).toEqual([])
  })
})
