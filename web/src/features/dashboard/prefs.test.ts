import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { flush } from '../../../tests/helpers'

async function setup() {
  vi.resetModules()
  localStorage.clear()
  const i18n = await import('@/lib/i18n')
  i18n.language.value = 'en'
  const prefs = await import('@/stores/prefs')
  const layout = await import('./layout')
  layout.loadDashboardPrefs()
  return { prefs, layout, i18n }
}

beforeEach(() => vi.useRealTimers())

describe('dashboard preferences', () => {
  it('normalizes stored layouts: unknown and repeated ids dropped, missing widgets appended', async () => {
    const { layout } = await setup()
    const l = layout.normalizeLayout([{ id: 'plugin-meters', hidden: true }, { id: 'bogus' }, { id: 'plugin-meters' }, { id: 'today' }])
    expect(l.map((w) => w.id)).toEqual(['plugin-meters', 'today', 'activity', 'worktree', 'model-usage', 'token-usage', 'project-activity', 'weekly-activity', 'keyboard-shortcuts'])
    expect(l[0].hidden).toBe(true)
    expect(layout.normalizeLayout('garbage')).toHaveLength(8)
  })

  it('saves order, visibility and the welcome message, and reads them back', async () => {
    const { prefs, layout } = await setup()
    layout.toggleWidget('today')
    layout.moveWidget('keyboard-shortcuts', -10)
    layout.setWelcome('Hello\nthere')
    expect(prefs.loadPref<{ id: string }[]>('dashboard', [])[0].id).toBe('keyboard-shortcuts')
    layout.dashPrefs.layout = layout.normalizeLayout(null)
    layout.dashPrefs.welcome = null
    layout.loadDashboardPrefs()
    expect(layout.visibleWidgets()[0]).toBe('keyboard-shortcuts')
    expect(layout.enabled('today')).toBe(false)
    expect(layout.welcomeText(layout.dashPrefs.welcome)).toBe('Hello\nthere')
    expect(layout.welcomeText('   ')).toBe('')
    expect(layout.welcomeText(null)).toBe('A quiet place to work.')
    layout.resetDashboardPrefs()
    expect(layout.enabled('today')).toBe(true)
    expect(layout.dashPrefs.welcome).toBeNull()
  })

  it('expands an old meter slot without reviving hidden items, and keeps dormant positions', async () => {
    const { prefs, layout } = await setup()
    const { daemon } = await import('@/stores/daemon')
    const { info } = await import('../../../tests/helpers')
    prefs.savePref('dashboard', [{ id: 'today' }, { id: 'plugin-meters', hidden: true }, { id: 'activity' }, { id: 'card:other.work', hidden: true }])
    prefs.savePref('hiddenPluginMeters', ['planUsage', 'planUsage', 'bad.id'])
    layout.loadDashboardPrefs()
    const pluginWidgets = [
      { kind: 'meter', id: 'build', title: 'Build' },
      { kind: 'meter', id: 'planUsage', title: 'Plan' },
      { kind: 'card', id: 'todo.tasks', title: 'Todo' },
      { kind: 'card', id: 'todo.tasks', title: 'Duplicate' },
      { kind: 'sidebar', id: 'todo.tasks', title: 'Sidebar' },
      { kind: 'meter', id: 'bad.id', title: 'Invalid' },
      { kind: 'card', id: 'invalid', title: 'Invalid' },
    ]
    daemon.info = info({ pluginWidgets })
    const ids = () => layout.activeLayout.value.map(row => row.id)
    expect(ids().slice(0, 4)).toEqual(['today', 'meter:planUsage', 'meter:build', 'activity'])
    expect(ids().length).toBe(11)
    expect(ids().at(-1)).toBe('card:todo.tasks')
    expect(layout.enabled('meter:build')).toBe(false)
    expect(layout.enabled('meter:planUsage')).toBe(false)
    layout.toggleWidget('meter:planUsage')
    layout.placeWidget('card:todo.tasks', 0)
    expect(prefs.loadPref('hiddenPluginMeters', null)).toBeNull()
    expect(layout.dashPrefs.layout.some(w => w.id === 'plugin-meters')).toBe(false)
    expect(layout.dashPrefs.layout[4]).toEqual({ id: 'card:other.work', hidden: true })
    daemon.info = info({ pluginWidgets: [] })
    expect(ids()).toHaveLength(8)
    layout.moveWidget('today', 1)
    layout.loadDashboardPrefs()
    daemon.info = info({ pluginWidgets })
    expect(ids()[0]).toBe('card:todo.tasks')
    expect(layout.enabled('meter:build')).toBe(false)
    expect(layout.enabled('meter:planUsage')).toBe(true)
    expect(layout.enabled('meter:new')).toBe(true)
  })

  it('needs history only while a history widget is shown', async () => {
    const { layout } = await setup()
    for (const id of ['activity', 'today', 'model-usage', 'token-usage', 'project-activity'] as const) layout.toggleWidget(id)
    expect(layout.needsHistory()).toBe(true)
    layout.toggleWidget('weekly-activity')
    expect(layout.needsHistory()).toBe(false)
  })

  it('inherits the old quota position and visibility once, then keeps IDs independent', async () => {
    const { layout, prefs } = await setup()
    const { daemon } = await import('@/stores/daemon')
    const { info } = await import('../../../tests/helpers')
    prefs.savePref('dashboard', [{ id: 'today' }, { id: 'meter:planUsage', hidden: true }, { id: 'worktree' }])
    layout.loadDashboardPrefs()
    daemon.info = info({ pluginWidgets: [{ kind: 'meter', id: 'quota', title: 'QUOTA' }] })
    expect(layout.activeLayout.value[1]).toEqual({ id: 'meter:quota', hidden: true })
    expect(layout.enabled('meter:quota')).toBe(false)
    layout.toggleWidget('meter:quota')
    layout.loadDashboardPrefs()
    expect(layout.enabled('meter:quota')).toBe(true)
    expect(layout.enabled('meter:planUsage')).toBe(false)
    expect(layout.activeLayout.value[1].id).toBe('meter:quota')
  })

  it('disambiguates duplicate translated titles and ignores unknown kinds', async () => {
    const { i18n, layout } = await setup()
    const { daemon } = await import('@/stores/daemon')
    const { info } = await import('../../../tests/helpers')
    daemon.info = info({ pluginWidgets: [
      { kind: 'meter', id: 'build', title: 'Build status', titleZh: '进度' },
      { kind: 'meter', id: 'storage', title: 'Capacity', titleZh: '进度' },
      { kind: 'card', id: 'build.today', title: '今日' },
      { kind: 'future', id: 'build', title: 'Unknown' },
    ] })
    expect(layout.activeLayout.value).toHaveLength(11)
    expect(layout.widgetName('meter:build')).toBe('Build status')
    i18n.language.value = 'zh'
    expect(layout.widgetName('meter:build')).toBe('build · 进度')
    expect(layout.widgetName('meter:storage')).toBe('storage · 进度')
    expect(layout.widgetName('card:build.today')).toBe('build.today · 今日')
  })
})

describe('dashboard settings section', () => {
  it('saves each change at once; closing the dialog keeps it', async () => {
    const { layout, prefs } = await setup()
    const ext = await import('@/ext')
    ;(await import('../settings/index')).install()
    ;(await import('./index')).install()
    const ui = await import('@/stores/ui')
    expect(ext.commands().map((c) => c.name)).not.toContain('dashboard')
    expect(ext.runCommand('/setting dashboard', null)).toBe(true)
    expect(ui.ui.layers[0].props).toEqual({ section: 'dashboard' })
    const Modal = ui.ui.layers[0].component
    ui.closeAllLayers()

    const w = mount(Modal, { props: { section: 'dashboard' }, attachTo: document.body })
    await flush()
    expect(w.find('[data-testid="settings-cancel"]').exists()).toBe(false)
    expect(w.find('[data-testid="settings-done"]').exists()).toBe(false)
    await w.find('[data-widget="today"] input[type="checkbox"]').setValue(false)
    expect(layout.enabled('today')).toBe(false)
    const saved = () => prefs.loadPref<{ id: string; hidden?: boolean }[]>('dashboard', [])
    expect(saved().find((x) => x.id === 'today')?.hidden).toBe(true)
    await w.find('[data-widget="today"] [data-testid="move-down"]').trigger('click')
    expect(saved().map((x) => x.id).indexOf('today')).toBe(layout.dashPrefs.layout.findIndex((x) => x.id === 'today'))
    await w.find('[data-close]').trigger('click')
    expect(w.emitted('close')).toHaveLength(1)
    w.unmount()
    expect(layout.enabled('today')).toBe(false)
    expect(saved().find((x) => x.id === 'today')?.hidden).toBe(true)
  })
})

describe('dashboard order', () => {
  it('dropIndex passes a row once the dragged centre crosses its middle', async () => {
    const { layout } = await setup()
    const h = [40, 40, 40, 40]
    // Row 1 (centre 60) dragged.
    expect(layout.dropIndex(h, 1, 60)).toBe(1)
    expect(layout.dropIndex(h, 1, 99)).toBe(1) // not yet past row 2's middle (100)
    expect(layout.dropIndex(h, 1, 101)).toBe(2)
    expect(layout.dropIndex(h, 1, 150)).toBe(3)
    expect(layout.dropIndex(h, 1, 21)).toBe(1)
    expect(layout.dropIndex(h, 1, 19)).toBe(0)
    expect(layout.dropIndex([30, 60, 30], 2, 10)).toBe(0)
    layout.placeWidget('keyboard-shortcuts', 0)
    expect(layout.visibleWidgets()[0]).toBe('keyboard-shortcuts')
    layout.placeWidget('keyboard-shortcuts', 99)
    expect(layout.dashPrefs.layout.at(-1)?.id).toBe('keyboard-shortcuts')
  })

  it('keyboard on the grip: Alt+arrows move, Space picks up, Esc puts back', async () => {
    const { layout } = await setup()
    const Section = (await import('./DashboardSection.vue')).default
    const w = mount(Section, { attachTo: document.body })
    await flush()
    const ids = () => layout.dashPrefs.layout.map((x) => x.id)
    const grip = (id: string) => w.find(`[data-widget="${id}"] [data-grip]`)
    await grip('today').trigger('keydown', { key: 'ArrowDown', altKey: true })
    expect(ids().indexOf('today')).toBe(2)
    expect(w.find('[data-testid="order-status"]').text()).toContain('position 3')
    await grip('today').trigger('keydown', { key: ' ' })
    expect(grip('today').attributes('aria-pressed')).toBe('true')
    await grip('today').trigger('keydown', { key: 'ArrowUp' })
    await grip('today').trigger('keydown', { key: 'ArrowUp' })
    expect(ids().indexOf('today')).toBe(0)
    await grip('today').trigger('keydown', { key: 'Escape' })
    expect(ids().indexOf('today')).toBe(2)
    // Plain arrows do nothing unless picked up.
    await grip('today').trigger('keydown', { key: 'ArrowUp' })
    expect(ids().indexOf('today')).toBe(2)
    await w.find('[data-widget="today"] [data-testid="move-up"]').trigger('click')
    expect(ids().indexOf('today')).toBe(1)
    w.unmount()
  })
})

