import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { ACTIVITY_DAYS } from '@/protocol/types'
import type { DashboardStats } from '@/protocol/types'
import { flush } from '../../../tests/helpers'

const DAY = 86_400_000

async function setup() {
  vi.resetModules()
  localStorage.clear()
  const i18n = await import('@/lib/i18n')
  i18n.language.value = 'en'
  const daemon = await import('@/stores/daemon')
  const layout = await import('./layout')
  const state = await import('./state')
  const view = await import('./view')
  const calendar = await import('./calendar')
  layout.loadDashboardPrefs()
  const EmptyMain = (await import('./EmptyMain.vue')).default
  return { i18n, daemon, layout, state, view, calendar, EmptyMain }
}

/** A window whose last day is the browser's today (UTC calendar). */
function windowFor(now: number, calendar: typeof import('./calendar'), stats?: DashboardStats) {
  const today = calendar.formatDay(Math.floor(now / DAY) * DAY)
  const weekday = (new Date(today + 'T00:00:00Z').getUTCDay() + 6) % 7
  const todayIndex = 25 * 7 + weekday
  const counts = new Array(ACTIVITY_DAYS).fill(0)
  counts[todayIndex] = 3
  counts[todayIndex - 1] = 1
  return { start: calendar.addDays(today, -todayIndex), todayIndex, counts, asOf: now, zone: 'UTC', stats }
}

const stats: DashboardStats = {
  todaySessions: 2,
  todayTurns: 5,
  todayProjects: 1,
  todayTools: 0,
  models: [{ name: 'fixture-model', count: 4 }],
  projects: [{ name: '/home/u/proj', count: 5 }],
  byWeeks: Array.from({ length: 26 }, (_, i) => ({ sessions: 3 + i, projects: 1 })),
  input: 1200,
  output: 300,
  cacheRead: 0,
  cacheWrite: 0,
  usageRecorded: true,
  tokenKnown: 3,
  cacheHit: 0.25,
}

beforeEach(() => vi.useRealTimers())

describe('dashboard view', () => {
  it('renders all nine widgets with the daemon data', async () => {
    const { state, daemon, view, calendar, EmptyMain } = await setup()
    const now = Date.now()
    view.now.value = now
    state.dash.data = { revision: 1, window: windowFor(now, calendar, stats) }
    daemon.daemon.usage = [{ label: 'Codex', remainingPercent: 56, resetAt: now + 3 * 3_600_000 }, { label: 'Claude' }]
    const w = mount(EmptyMain, { props: { tab: null } })
    await flush()
    for (const id of ['activity', 'today', 'worktree', 'model-usage', 'token-usage', 'project-activity', 'weekly-activity', 'plan-usage', 'keyboard-shortcuts']) {
      expect(w.find(`[data-testid="widget-${id}"]`).exists(), id).toBe(true)
    }
    const text = w.text()
    expect(w.findAll('[data-day]').length).toBeGreaterThan(150)
    expect(text).toContain('A quiet place to work.')
    expect(text).toContain('fixture-model')
    expect(text).toContain('1.2K') // known input
    expect(text).toContain('25.0%') // cache hit
    expect(text).toContain('Codex')
    expect(text).not.toContain('Claude') // unknown share: hidden
    expect(text).toMatch(/\d+ sessions · 1 active project/)
    w.unmount()
  })

  it('keeps only the heatmap of a snapshot cached on an earlier day', async () => {
    const { state, view, calendar, EmptyMain } = await setup()
    const now = Date.now()
    view.now.value = now
    state.dash.data = { revision: 1, stale: true, window: windowFor(now - 2 * DAY, calendar, stats) }
    const w = mount(EmptyMain, { props: { tab: null } })
    await flush()
    expect(w.findAll('[data-day]').length).toBeGreaterThan(150)
    expect(w.find('[data-testid="widget-today"]').text()).toContain('history scan')
    expect(w.text()).not.toContain('fixture-model')
    w.unmount()
  })

  it('follows the layout and hides the heading for an empty welcome', async () => {
    const { layout, EmptyMain } = await setup()
    layout.setWelcome('')
    layout.moveWidget('plan-usage', -20)
    layout.toggleWidget('activity')
    const w = mount(EmptyMain, { props: { tab: null } })
    await flush()
    const ids = w.findAll('[data-testid^="widget-"]').map((e) => e.attributes('data-testid'))
    expect(ids[0]).toBe('widget-plan-usage')
    expect(ids).not.toContain('widget-activity')
    expect(w.find('[data-testid="dashboard-welcome"]').exists()).toBe(false)
    w.unmount()
  })
})
