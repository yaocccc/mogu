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
    const l = layout.normalizeLayout([
      { id: 'project-activity' }, { id: 'worktree' }, { id: 'meter:demo', hidden: true }, { id: 'bogus' },
      { id: 'model-usage' }, { id: 'meter:demo' }, { id: 'today', hidden: true }, { id: 'weekly-activity' },
      { id: 'activity' }, { id: 'token-usage' }, { id: 'overview', hidden: true },
    ])
    expect(l.map((w) => w.id)).toEqual(['meter:demo', 'overview', 'keyboard-shortcuts'])
    expect(l[0].hidden).toBe(true)
    expect(l[1].hidden).toBe(true)
    expect(layout.normalizeLayout('garbage').map(w => w.id)).toEqual(['overview', 'keyboard-shortcuts'])
  })

  it('saves order, visibility and the welcome message, and reads them back', async () => {
    const { prefs, layout } = await setup()
    layout.toggleWidget('overview')
    layout.moveWidget('keyboard-shortcuts', -10)
    layout.setWelcome('Hello\nthere')
    expect(prefs.loadPref<{ id: string }[]>('dashboard', [])[0].id).toBe('keyboard-shortcuts')
    layout.dashPrefs.layout = layout.normalizeLayout(null)
    layout.dashPrefs.welcome = null
    layout.loadDashboardPrefs()
    expect(layout.visibleWidgets()[0]).toBe('keyboard-shortcuts')
    expect(layout.enabled('overview')).toBe(false)
    expect(layout.welcomeText(layout.dashPrefs.welcome)).toBe('Hello\nthere')
    expect(layout.welcomeText('   ')).toBe('')
    expect(layout.welcomeText(null)).toBe('A quiet place to work.')
    layout.resetDashboardPrefs()
    expect(layout.enabled('overview')).toBe(true)
    expect(layout.dashPrefs.welcome).toBeNull()
  })

  it('restores individual meters without reviving hidden items, and keeps dormant positions', async () => {
    const { prefs, layout } = await setup()
    const { daemon } = await import('@/stores/daemon')
    const { info } = await import('../../../tests/helpers')
    prefs.savePref('dashboard', [{ id: 'overview' }, { id: 'meter:build', hidden: true }, { id: 'meter:demo', hidden: true }, { id: 'keyboard-shortcuts' }, { id: 'card:other.work', hidden: true }])
    layout.loadDashboardPrefs()
    const pluginWidgets = [
      { kind: 'meter', id: 'build', title: 'Build' },
      { kind: 'meter', id: 'demo', title: 'Plan' },
      { kind: 'card', id: 'todo.tasks', title: 'Todo' },
      { kind: 'card', id: 'todo.tasks', title: 'Duplicate' },
      { kind: 'sidebar', id: 'todo.tasks', title: 'Sidebar' },
      { kind: 'meter', id: 'bad.id', title: 'Invalid' },
      { kind: 'card', id: 'invalid', title: 'Invalid' },
    ]
    daemon.info = info({ pluginWidgets })
    const ids = () => layout.activeLayout.value.map(row => row.id)
    expect(ids().slice(0, 4)).toEqual(['overview', 'meter:build', 'meter:demo', 'keyboard-shortcuts'])
    expect(ids().length).toBe(5)
    expect(ids().at(-1)).toBe('card:todo.tasks')
    expect(layout.enabled('meter:build')).toBe(false)
    expect(layout.enabled('meter:demo')).toBe(false)
    layout.toggleWidget('meter:demo')
    layout.placeWidget('card:todo.tasks', 0)
    expect(layout.dashPrefs.layout[4]).toEqual({ id: 'card:other.work', hidden: true })
    daemon.info = info({ pluginWidgets: [] })
    expect(ids()).toHaveLength(2)
    layout.moveWidget('overview', 1)
    layout.loadDashboardPrefs()
    daemon.info = info({ pluginWidgets })
    expect(ids()[0]).toBe('card:todo.tasks')
    expect(layout.enabled('meter:build')).toBe(false)
    expect(layout.enabled('meter:demo')).toBe(true)
    expect(layout.enabled('meter:new')).toBe(true)
  })

  it('needs history only while the overview is shown', async () => {
    const { layout } = await setup()
    expect(layout.HISTORY_WIDGETS).toEqual(['overview'])
    expect(layout.needsHistory()).toBe(true)
    layout.toggleWidget('overview')
    expect(layout.needsHistory()).toBe(false)
  })

  it('does not inherit a dormant planUsage meter’s position or visibility for native quota', async () => {
    const { layout, prefs } = await setup()
    const { daemon } = await import('@/stores/daemon')
    const { info } = await import('../../../tests/helpers')
    prefs.savePref('dashboard', [{ id: 'overview' }, { id: 'meter:planUsage', hidden: true }, { id: 'keyboard-shortcuts' }])
    layout.loadDashboardPrefs()
    daemon.info = info({ pluginWidgets: [{ kind: 'meter', id: 'quota', title: 'QUOTA' }] })
    expect(layout.activeLayout.value[2]).toEqual({ id: 'keyboard-shortcuts' })
    expect(layout.activeLayout.value.at(-2)).toEqual({ id: 'meter:quota' })
    expect(layout.enabled('meter:quota')).toBe(true)
    layout.toggleWidget('meter:quota')
    layout.loadDashboardPrefs()
    expect(layout.enabled('meter:quota')).toBe(false)
    expect(layout.dashPrefs.layout[1]).toEqual({ id: 'meter:planUsage', hidden: true })
  })

  it('disambiguates duplicate translated titles and ignores unknown kinds', async () => {
    const { i18n, layout } = await setup()
    const { daemon } = await import('@/stores/daemon')
    const { info } = await import('../../../tests/helpers')
    daemon.info = info({ pluginWidgets: [
      { kind: 'meter', id: 'build', title: 'Build status', titleZh: '进度' },
      { kind: 'meter', id: 'storage', title: 'Capacity', titleZh: '进度' },
      { kind: 'card', id: 'build.overview', title: '概览' },
      { kind: 'future', id: 'build', title: 'Unknown' },
    ] })
    expect(layout.activeLayout.value).toHaveLength(5)
    expect(layout.widgetName('meter:build')).toBe('Build status')
    i18n.language.value = 'zh'
    expect(layout.widgetName('meter:build')).toBe('build · 进度')
    expect(layout.widgetName('meter:storage')).toBe('storage · 进度')
    expect(layout.widgetName('card:build.overview')).toBe('build.overview · 概览')
  })
})

describe('dashboard settings section', () => {
  it('saves each change at once; closing the dialog keeps it', async () => {
    const { layout, prefs } = await setup()
    const ext = await import('@/ext')
    const { installFeatures } = await import('@/features')
    installFeatures()
    const ui = await import('@/stores/ui')
    expect(ext.commands().map((c) => c.name)).not.toContain('dashboard')
    expect(ext.runCommand('/setting', null)).toBe(true)
    const Modal = ui.ui.layers[0].component
    ui.closeAllLayers()

    const w = mount(Modal, { attachTo: document.body })
    await w.get('[data-testid="settings-tab-dashboard"]').trigger('click')
    await flush()
    expect(w.find('[data-testid="settings-cancel"]').exists()).toBe(false)
    expect(w.find('[data-testid="settings-done"]').exists()).toBe(false)
    await w.find('[data-widget="overview"] input[type="checkbox"]').setValue(false)
    expect(layout.enabled('overview')).toBe(false)
    const saved = () => prefs.loadPref<{ id: string; hidden?: boolean }[]>('dashboard', [])
    expect(saved().find((x) => x.id === 'overview')?.hidden).toBe(true)
    await w.find('[data-widget="overview"] [data-testid="move-down"]').trigger('click')
    expect(saved().map((x) => x.id).indexOf('overview')).toBe(layout.dashPrefs.layout.findIndex((x) => x.id === 'overview'))
    await w.find('[data-close]').trigger('click')
    expect(w.emitted('close')).toHaveLength(1)
    w.unmount()
    expect(layout.enabled('overview')).toBe(false)
    expect(saved().find((x) => x.id === 'overview')?.hidden).toBe(true)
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
    await grip('overview').trigger('keydown', { key: 'ArrowDown', altKey: true })
    expect(ids().indexOf('overview')).toBe(1)
    expect(w.find('[data-testid="order-status"]').text()).toContain('position 2')
    await grip('overview').trigger('keydown', { key: ' ' })
    expect(grip('overview').attributes('aria-pressed')).toBe('true')
    await grip('overview').trigger('keydown', { key: 'ArrowUp' })
    await grip('overview').trigger('keydown', { key: 'ArrowUp' })
    expect(ids().indexOf('overview')).toBe(0)
    await grip('overview').trigger('keydown', { key: 'Escape' })
    expect(ids().indexOf('overview')).toBe(1)
    // Plain arrows do nothing unless picked up.
    await grip('overview').trigger('keydown', { key: 'ArrowUp' })
    expect(ids().indexOf('overview')).toBe(1)
    await w.find('[data-widget="overview"] [data-testid="move-up"]').trigger('click')
    expect(ids().indexOf('overview')).toBe(0)
    w.unmount()
  })
})

