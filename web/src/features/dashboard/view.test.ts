import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { DashboardStats, PluginWidget } from '@/protocol/types'
import { flush, info } from '../../../tests/helpers'

const DAY = 86_400_000
const FIXTURE_WEEKS = 36

async function setup(pluginWidgets: PluginWidget[] = []) {
  vi.resetModules()
  localStorage.clear()
  const i18n = await import('@/lib/i18n')
  i18n.language.value = 'en'
  const daemon = await import('@/stores/daemon')
  daemon.daemon.info = info({ pluginWidgets })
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
  const todayIndex = (FIXTURE_WEEKS - 1) * 7 + weekday
  const counts = new Array(FIXTURE_WEEKS * 7).fill(0)
  counts[todayIndex] = 3
  counts[todayIndex - 1] = 1
  return { start: calendar.addDays(today, -todayIndex), todayIndex, counts, asOf: now, zone: 'UTC', stats }
}

const stats: DashboardStats = {
  todaySessions: 2,
  todayTurns: 5,
  todayProjects: 1,
  todayTools: 0,
  byWeeks: Array.from({ length: FIXTURE_WEEKS }, (_, i) => ({ sessions: 3 + i, projects: 1 })),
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
  it('shows plugin cards as plain text without history or visible built-in widgets', async () => {
    const { state, layout, EmptyMain } = await setup([
      { kind: 'card', id: 'demo.first', title: 'Example' },
      { kind: 'card', id: 'demo.second', title: 'More' },
    ])
    for (const id of layout.WIDGET_IDS) layout.toggleWidget(id)
    state.dash.data = { revision: 1, failed: true, pluginCards: [
      { id: 'demo.first', title: '\x1b[31m<b>Example</b>', text: '**raw**\n<img src=x>\u202e' },
      { id: 'demo.second', title: 'More', text: '第二张' },
      { id: 'demo.removed', title: 'Unregistered', text: 'Stale snapshot' },
    ] }
    const w = mount(EmptyMain, { props: { tab: null } })
    await flush()
    const cards = w.findAll('[data-testid^="widget-card:"]')
    expect(cards).toHaveLength(2)
    expect(cards[0].get('h3').text()).toBe('<b>Example</b>')
    expect(cards[0].get('p').text()).toBe('**raw**\n<img src=x>')
    expect(cards[0].find('img, b, strong').exists()).toBe(false)
    expect(cards[1].text()).toContain('第二张')
    state.dash.data = { revision: 2 }
    await flush()
    expect(w.find('[data-testid^="widget-card:"]').exists()).toBe(false)
    w.unmount()
  })

  it('renders only built-ins when the dashboard has no plugin meters', async () => {
    const { state, view, calendar, EmptyMain } = await setup()
    const now = Date.now()
    view.now.value = now
    state.dash.data = { revision: 1, window: windowFor(now, calendar, stats) }
    const w = mount(EmptyMain, { props: { tab: null } })
    await flush()
    expect(w.findAll('[data-testid^="widget-"]')).toHaveLength(2)
    for (const id of ['overview', 'keyboard-shortcuts']) {
      expect(w.find(`[data-testid="widget-${id}"]`).exists(), id).toBe(true)
    }
    const text = w.text()
    expect(w.findAll('[data-day]').length).toBeGreaterThan(150)
    expect(text).toContain('A quiet place to work.')
    const overview = w.get('[data-testid="widget-overview"]')
    expect(overview.get('h3').text()).toBe('Overview')
    expect(overview.get('[data-testid="dashboard-date"]').text()).not.toBe('')
    expect(w.findAll('[data-testid="dashboard-date"]')).toHaveLength(1)
    expect(overview.text()).toContain('Sessions')
    expect(overview.text()).toContain('1.2K') // known input
    expect(overview.text()).toContain('25.0%') // cache hit
    expect(overview.find('[data-testid="heatmap"]').exists()).toBe(true)
    expect(overview.get('[data-testid="overview-tokens"] .bg-activity').attributes('style')).toContain('width: 25%')
    expect(w.find('[data-testid^="widget-meter:"]').exists()).toBe(false)
    expect(text).toContain('36 weeks')
    expect(text).toContain('38 sessions · 1 active project')
    w.unmount()
  })

  it('labels the daemon day and distinguishes zero from unknown usage', async () => {
    const { state, calendar, i18n, EmptyMain } = await setup()
    i18n.language.value = 'zh'
    state.dash.data = { revision: 1, window: windowFor(Date.UTC(2026, 11, 27), calendar, {
      ...stats, input: 0, cacheHit: 0,
    }) }
    const w = mount(EmptyMain, { props: { tab: null } })
    await flush()
    const card = w.get('[data-testid="widget-overview"]')
    expect(card.get('h3').text()).toBe('概览')
    expect(card.get('time').attributes('datetime')).toBe('2026-12-27')
    expect(card.get('time').text()).toBe('12 月 27 日 · 周日')
    const usage = card.get('[data-testid="overview-tokens"]')
    expect(usage.findAll('dd').map(row => row.text())).toEqual(['0', '—', '300'])
    expect(usage.get('strong').text()).toBe('0.0%')
    state.dash.data = { revision: 2, window: windowFor(Date.now(), calendar, { ...stats, cacheHit: undefined }), stale: true }
    await flush()
    expect(card.text()).toContain('缓存的历史统计')
    expect(usage.get('strong').text()).toBe('—')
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
    expect(w.find('[data-testid="widget-overview"]').text()).toContain('history scan')
    expect(w.get('[data-testid="widget-overview"]').text()).not.toContain('1.2K')
    w.unmount()
  })

  it('keeps bars passive by default and opens only the selected meter group’s own details', async () => {
    const { state, layout, daemon, EmptyMain } = await setup([
      { kind: 'meter', id: 'bars', title: 'Bars' },
      { kind: 'meter', id: 'small', title: 'Small' },
    ])
    for (const id of layout.WIDGET_IDS) layout.toggleWidget(id)
    const resetAt = daemon.daemonNow() + 29.5 * 60_000
    const meters = [{ label: 'Requests', percent: 57, resetAt }, { label: 'Space', percent: 1 }]
    state.dash.data = { revision: 1, pluginMeters: [
      { id: 'bars', title: 'Bars', meters, details: [{ label: 'Not this one', value: 'Secret' }] },
      { id: 'small', title: '\x1b[31mSmall\u202e', variant: 'compact', popover: 'click', meters, details: [
        { label: 'Cost', value: '12', spans: [{ text: '12', tone: 'danger' }], resetAt },
        { label: 'Tier', value: 'Trial', spans: [{ text: 'Different', code: true }] },
      ] },
    ] }
    const w = mount(EmptyMain, { props: { tab: null }, attachTo: document.body })
    const detail = () => document.querySelector('[data-testid="plugin-meter-detail"]')
    try {
      await flush()
      const bars = w.get('[data-testid="widget-meter:bars"]')
      expect(bars.findAll('.bg-accent')).toHaveLength(2)
      expect(bars.find('button').exists()).toBe(false)
      const compact = w.get('[data-testid="widget-meter:small"]')
      expect(compact.find('.bg-accent').exists()).toBe(false)
      expect(compact.text()).toContain('Requests57%30m')
      expect(compact.text()).not.toContain('Cost')
      await compact.get('button').trigger('click', { detail: 1 })
      expect(detail()!.querySelector('h3')!.textContent).toBe('Small')
      expect(detail()!.getAttribute('aria-label')).toBe('Small')
      expect(detail()!.querySelectorAll('.bg-meter-track')).toHaveLength(2)
      expect(detail()!.querySelectorAll('[data-testid="plugin-meter-detail-row"]')).toHaveLength(2)
      expect(detail()!.querySelector('.text-danger')!.textContent).toBe('12')
      expect(detail()!.textContent!.match(/30m/g)).toHaveLength(2)
      expect(detail()!.textContent).toContain('Trial')
      expect(detail()!.textContent).not.toMatch(/Secret|Different/)
      expect(detail()!.querySelector('code')).toBeNull()
      document.body.dispatchEvent(new Event('touchstart', { bubbles: true }))
      await flush()
      expect(detail()).toBeNull()
    } finally {
      w.unmount()
    }
  })

  it('shows plugin meters only when present and visible, with plugin colors and the daemon clock', async () => {
    const { state, daemon, layout, i18n, EmptyMain } = await setup([
      { kind: 'meter', id: 'first', title: 'Build', titleZh: '编译' },
      { kind: 'meter', id: 'second', title: 'Other' },
      { kind: 'meter', id: 'empty', title: 'Empty' },
      { kind: 'meter', id: 'bad', title: 'Invalid' },
    ])
    for (const id of layout.WIDGET_IDS) layout.toggleWidget(id)
    daemon.daemon.skew = 3_600_000
    const w = mount(EmptyMain, { props: { tab: null } })
    const cards = () => w.findAll('[data-testid^="widget-meter:"]')
    await flush()
    expect(w.text()).toContain('All widgets are hidden')
    state.dash.data = { revision: 1, failed: true, pluginMeters: [
      { id: 'first', title: '\x1b[31mBuild <b>', titleZh: '编译\u202e', meters: [
        { label: '\x1b[31mTests\u202e', percent: 83, tone: 'danger', resetAt: daemon.daemonNow() + 29.5 * 60_000 },
        { label: 'Untinted', percent: 1 },
      ] },
      { id: 'second', title: 'Other', meters: [{ label: 'Cache', percent: 0, tone: 'warning' }] },
      { id: 'empty', title: 'Empty', meters: [] },
      { id: 'bad', title: 'Invalid', meters: [{ label: 'x', percent: 101 }] },
    ] }
    await flush()
    expect(cards()).toHaveLength(2)
    expect(cards()[0].find('h3').text()).toBe('Build <b>')
    expect(cards()[0].find('[title="Tests"]').text()).toBe('Tests')
    expect(cards()[0].find('.text-danger').text()).toBe('83%')
    expect(cards()[0].find('.bg-danger').attributes('style')).toContain('83%')
    expect(cards()[0].find('.bg-accent').attributes('style')).toContain('1%')
    expect(cards()[0].text()).toContain('30m')
    expect(cards()[1].find('.text-warning').text()).toBe('0%')
    i18n.language.value = 'zh'
    await flush()
    expect(cards().map(card => card.find('h3').text())).toEqual(['编译', 'Other'])
    layout.toggleWidget('meter:first')
    await flush()
    expect(cards().map(card => card.find('h3').text())).toEqual(['Other'])
    layout.toggleWidget('meter:first')
    await flush()
    expect(cards()).toHaveLength(2)
    state.dash.data = { revision: 2 }
    await flush()
    expect(cards()).toHaveLength(0)
    expect(w.text()).toContain('所有组件都已隐藏')
    w.unmount()
  })

  it('hides one plugin\'s meters locally without touching the snapshot, and reports meter plugins', async () => {
    const { state, layout, EmptyMain } = await setup([
      { kind: 'meter', id: 'quota', title: 'Plan' },
      { kind: 'meter', id: 'other', title: 'Other' },
    ])
    const { pluginWidgets } = await import('@/stores/pluginWidgets')
    ;(await import('@/features')).installFeatures()
    for (const id of layout.WIDGET_IDS) layout.toggleWidget(id)
    const w = mount(EmptyMain, { props: { tab: null } })
    const cards = () => w.findAll('[data-testid^="widget-meter:"]')
    const snapshot = { revision: 1, pluginMeters: [
      { id: 'quota', title: 'Plan', meters: [{ label: 'Week', percent: 10 }] },
      { id: 'other', title: 'Other', meters: [{ label: 'Load', percent: 5 }] },
    ] }
    state.dash.data = snapshot
    await flush()
    expect([...pluginWidgets.value.keys()]).toEqual(['meter:quota', 'meter:other'])
    expect(cards()).toHaveLength(2)
    layout.toggleWidget('meter:quota')
    await flush()
    expect(cards().map((c) => c.find('h3').text())).toEqual(['Other'])
    expect(state.dash.data.pluginMeters).toHaveLength(2)
    expect([...pluginWidgets.value.keys()]).toEqual(['meter:quota', 'meter:other'])
    expect(layout.enabled('meter:other')).toBe(true)
    layout.toggleWidget('meter:other')
    await flush()
    expect(cards()).toHaveLength(0)
    expect(w.text()).toContain('All widgets are hidden')
    w.unmount()

    // The preference survives a reload.
    vi.resetModules()
    const again = await import('./layout')
    again.loadDashboardPrefs()
    expect(again.enabled('meter:quota')).toBe(false)
    expect(again.enabled('meter:other')).toBe(false)
  })

  it('follows the layout and hides the heading for an empty welcome', async () => {
    const { state, layout, EmptyMain } = await setup([{ kind: 'meter', id: 'test', title: 'Meters' }])
    state.dash.data = { revision: 1, pluginMeters: [{ id: 'test', title: 'Meters', meters: [{ label: 'Load', percent: 5 }] }] }
    layout.setWelcome('')
    layout.moveWidget('meter:test', -20)
    layout.toggleWidget('overview')
    const w = mount(EmptyMain, { props: { tab: null } })
    await flush()
    const ids = w.findAll('[data-testid^="widget-"]').map((e) => e.attributes('data-testid'))
    expect(ids[0]).toBe('widget-meter:test')
    expect(ids).not.toContain('widget-overview')
    expect(w.find('[data-testid="dashboard-welcome"]').exists()).toBe(false)
    w.unmount()
  })
})
