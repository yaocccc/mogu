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
    const l = layout.normalizeLayout([{ id: 'plan-usage', hidden: true }, { id: 'bogus' }, { id: 'plan-usage' }, { id: 'today' }])
    expect(l.map((w) => w.id)).toEqual(['plan-usage', 'today', 'activity', 'worktree', 'model-usage', 'token-usage', 'project-activity', 'weekly-activity', 'keyboard-shortcuts'])
    expect(l[0].hidden).toBe(true)
    expect(layout.normalizeLayout('garbage')).toHaveLength(9)
  })

  it('saves order, visibility and the welcome message, and reads them back', async () => {
    const { prefs, layout } = await setup()
    layout.toggleWidget('today')
    layout.moveWidget('plan-usage', -10)
    layout.setWelcome('Hello\nthere')
    expect(prefs.loadPref<{ id: string }[]>('dashboard', [])[0].id).toBe('plan-usage')
    layout.dashPrefs.layout = layout.normalizeLayout(null)
    layout.dashPrefs.welcome = null
    layout.loadDashboardPrefs()
    expect(layout.visibleWidgets()[0]).toBe('plan-usage')
    expect(layout.enabled('today')).toBe(false)
    expect(layout.welcomeText(layout.dashPrefs.welcome)).toBe('Hello\nthere')
    expect(layout.welcomeText('   ')).toBe('')
    expect(layout.welcomeText(null)).toBe('A quiet place to work.')
    layout.resetDashboardPrefs()
    expect(layout.enabled('today')).toBe(true)
    expect(layout.dashPrefs.welcome).toBeNull()
  })

  it('needs history only while a history widget is shown', async () => {
    const { layout } = await setup()
    for (const id of ['activity', 'today', 'model-usage', 'token-usage', 'project-activity'] as const) layout.toggleWidget(id)
    expect(layout.needsHistory()).toBe(true)
    layout.toggleWidget('weekly-activity')
    expect(layout.needsHistory()).toBe(false)
  })
})

describe('dashboard settings section', () => {
  it('previews changes and rolls them back on Cancel', async () => {
    const { layout } = await setup()
    const ext = await import('@/ext')
    ;(await import('../settings/index')).install()
    ;(await import('./index')).install()
    const ui = await import('@/stores/ui')
    expect(ext.runCommand('/dashboard', null)).toBe(true)
    expect(ui.ui.layers[0].props).toEqual({ section: 'dashboard' })
    const Modal = ui.ui.layers[0].component
    ui.closeAllLayers()

    const open = () => mount(Modal, { props: { section: 'dashboard' }, attachTo: document.body })
    let w = open()
    await flush()
    const row = () => w.find('[data-widget="today"] input[type="checkbox"]')
    await row().setValue(false)
    expect(layout.enabled('today')).toBe(false) // preview at once
    await w.find('[data-testid="settings-cancel"]').trigger('click')
    expect(layout.enabled('today')).toBe(true)
    expect(w.emitted('close')).toHaveLength(1)
    w.unmount()

    w = open()
    await flush()
    await row().setValue(false)
    await w.find('[data-testid="settings-done"]').trigger('click')
    w.unmount()
    expect(layout.enabled('today')).toBe(false)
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
    layout.placeWidget('plan-usage', 0)
    expect(layout.visibleWidgets()[0]).toBe('plan-usage')
    layout.placeWidget('plan-usage', 99)
    expect(layout.dashPrefs.layout.at(-1)?.id).toBe('plan-usage')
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

