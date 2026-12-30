import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flush } from '../../../tests/helpers'

async function setup() {
  vi.resetModules()
  localStorage.clear()
  sessionStorage.clear()
  const i18n = await import('@/lib/i18n')
  const ui = await import('@/stores/ui')
  const prefs = await import('@/stores/prefs')
  const ext = await import('@/ext')
  const { installFeatures } = await import('@/features')
  i18n.language.value = 'en'
  ui.loadUIPrefs()
  installFeatures()
  return { i18n, ui, prefs, ext }
}

async function dialog() {
  const env = await setup()
  const { mount } = await import('@vue/test-utils')
  const Modal = (await import('./SettingsModal.vue')).default
  const w = mount(Modal, { attachTo: document.body })
  await flush()
  const option = (row: string, label: string) =>
    w.findAll(row + ' [role="radio"]').find((b) => b.text() === label)!
  return { ...env, w, option }
}

beforeEach(() => vi.useRealTimers())

describe('settings dialog', () => {

  it('saves each choice the moment it is clicked; closing keeps it', async () => {
    const { i18n, ui, prefs, w, option } = await dialog()
    expect(w.find('[data-testid="settings-cancel"]').exists()).toBe(false)
    expect(w.find('[data-testid="settings-done"]').exists()).toBe(false)
    expect(w.findAll('footer')).toHaveLength(0)

    await option('[data-testid="setting-thinking"]', 'Hide').trigger('click')
    expect(ui.ui.showThinking).toBe(false)
    expect(prefs.loadPref('showThinking', null)).toBe(false)
    await w.get('[data-testid="settings-tab-sidebar"]').trigger('click')
    expect(w.find('[data-testid="sidebar-order-panel"]').exists()).toBe(true)
    expect(w.findAll('[data-testid="settings-sidebar"] [role="radio"]')).toHaveLength(0)
    await w.get('[data-testid="settings-tab-appearance"]').trigger('click')
    await w.find('[data-theme-option="nord"]').trigger('click')
    expect(prefs.loadPref('theme', null)).toBe('nord')
    expect(document.documentElement.dataset.palette).toBe('nord')
    expect(ui.ui.columnWidth).toBe(900)
    await option('[data-testid="setting-width"]', '1200').trigger('click')
    expect(prefs.loadPref('columnWidth', null)).toBe(1200)
    expect(document.documentElement.style.getPropertyValue('--mg-column')).toBe('1200px')
    await option('', '简体中文').trigger('click')
    expect(i18n.language.value).toBe('zh')
    expect(prefs.loadPref('language', null)).toBe('zh')

    // The × (like Esc and the backdrop) only closes.
    await w.find('[data-close]').trigger('click')
    expect(w.emitted('close')).toHaveLength(1)
    w.unmount()
    expect([i18n.language.value, ui.ui.theme, ui.ui.showThinking]).toEqual(['zh', 'nord', false])

    // A fresh page load reads the saved values and ignores an obsolete sidebarSide.
    prefs.savePref('sidebarSide', 'right')
    vi.resetModules()
    const i18n2 = await import('@/lib/i18n')
    const ui2 = await import('@/stores/ui')
    i18n2.language.value = 'en'
    ui2.loadUIPrefs()
    expect([i18n2.language.value, ui2.ui.theme, ui2.ui.showThinking, ui2.ui.columnWidth]).toEqual(['zh', 'nord', false, 1200])
    expect('sidebarSide' in ui2.ui).toBe(false)
  })

  it('Esc closes without undoing anything', async () => {
    const { ui, prefs, w } = await dialog()
    await w.find('[data-theme-option="dracula"]').trigger('click')
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    expect(w.emitted('close')).toHaveLength(1)
    w.unmount()
    expect(ui.ui.theme).toBe('dracula')
    expect(prefs.loadPref('theme', null)).toBe('dracula')
  })

  it('shows one group at a time and switches using tabs', async () => {
    const { w } = await dialog()
    const tabs = w.findAll('[role="tab"]')
    const ids = tabs.map((b) => b.attributes('data-testid')!.replace('settings-tab-', ''))
    expect(ids.slice(0, 1)).toEqual(['appearance'])
    expect(ids).toContain('connection')
    expect(tabs.map((b) => b.attributes('data-testid'))).toEqual(ids.map((id) => 'settings-tab-' + id))
    const shown = () => w.findAll('[data-section]').map((s) => s.attributes('data-section'))
    expect(shown()).toEqual(['appearance'])
    expect(w.get('[data-testid="settings-tab-appearance"]').attributes('aria-selected')).toBe('true')
    expect(w.find('[data-testid="settings-connection"]').exists()).toBe(false)

    await w.get('[data-testid="settings-tab-connection"]').trigger('click')
    expect(shown()).toEqual(['connection'])
    expect(w.find('[data-testid="settings-connection"]').exists()).toBe(true)
    expect(w.find('[data-testid="setting-thinking"]').exists()).toBe(false)
    expect(w.get('[data-testid="settings-tab-connection"]').attributes('aria-selected')).toBe('true')
    expect(w.get('[data-testid="settings-tab-appearance"]').attributes('tabindex')).toBe('-1')

    // Arrow keys and Home/End do not switch groups.
    for (const key of ['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown', 'Home', 'End']) {
      await w.get('[data-testid="settings-tab-connection"]').trigger('keydown', { key })
      expect(shown()).toEqual(['connection'])
    }

    // Shift+Tab and Tab switch groups without trapping at either end.
    await w.get('[data-testid="settings-tab-connection"]').trigger('keydown', { key: 'Tab', shiftKey: true })
    expect(shown()).toEqual([ids[ids.length - 2]])
    await w.get(`[data-testid="settings-tab-${ids[ids.length - 2]}"]`).trigger('keydown', { key: 'Tab' })
    expect(shown()).toEqual(['connection'])

    // At the last tab, Tab is not prevented (flows naturally to panel content).
    const lastTabEvent = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
    w.get('[data-testid="settings-tab-connection"]').element.dispatchEvent(lastTabEvent)
    expect(lastTabEvent.defaultPrevented).toBe(false)
    expect(shown()).toEqual(['connection'])

    // At the first tab, Shift+Tab is not prevented (flows naturally out of tablist).
    await w.get('[data-testid="settings-tab-appearance"]').trigger('click')
    const firstShiftTab = new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true, cancelable: true })
    w.get('[data-testid="settings-tab-appearance"]').element.dispatchEvent(firstShiftTab)
    expect(firstShiftTab.defaultPrevented).toBe(false)
    expect(shown()).toEqual(['appearance'])

    // Enter on an active tab enters the panel content, and Tab inside the panel is not hijacked.
    await w.get('[data-testid="settings-tab-appearance"]').trigger('keydown', { key: 'Enter' })
    expect(w.get('[role="tabpanel"]').element.contains(document.activeElement)).toBe(true)
    const panelTab = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
    document.activeElement!.dispatchEvent(panelTab)
    expect(panelTab.defaultPrevented).toBe(false)
    expect(shown()).toEqual(['appearance'])
    w.unmount()
  })

  it('defaults the language to the browser language', async () => {
    const { i18n } = await setup()
    expect(i18n.detectLanguage(['zh-CN', 'en'])).toBe('zh')
    expect(i18n.detectLanguage(['en-US', 'zh-CN'])).toBe('en')
    expect(i18n.detectLanguage([])).toBe('en')
  })
})

describe('settings commands', () => {
  it('registers only /setting; theme, language and width live in the dialog', async () => {
    const { ext } = await setup()
    const names = ext.commands().map((c) => c.name)
    expect(names).toContain('setting')
    expect(ext.findCommand('setting')?.args).toBeUndefined()
    for (const n of ['theme', 'language', 'width']) expect(names).not.toContain(n)
  })

  it('the width setting saves 760, 900 or 1200', async () => {
    const { ui, prefs } = await setup()
    ui.setColumnWidth(760)
    expect(ui.ui.columnWidth).toBe(760)
    expect(prefs.loadPref('columnWidth', null)).toBe(760)
    // A broken saved value falls back to the default.
    localStorage.setItem(prefs.prefKey('columnWidth'), '123')
    ui.loadUIPrefs()
    expect(ui.ui.columnWidth).toBe(900)
  })

  it('/setting opens a single dialog without section parameters', async () => {
    const { ext, ui } = await setup()
    ext.runCommand('/setting', null)
    await flush()
    expect(ui.ui.layers).toHaveLength(1)
    expect(ui.ui.layers[0].props).toEqual({})
    ext.runCommand('/setting', null)
    expect(ui.ui.layers).toHaveLength(1)
  })

  it('/setting delegates opens the Subagents group in the regular dialog', async () => {
    const { ext, ui, i18n } = await setup()
    expect(ext.runCommand('/setting delegates', null)).toBe(true)
    const { mount } = await import('@vue/test-utils')
    const [{ component, props }] = ui.ui.layers
    const w = mount(component, { props })
    expect(w.get('[role="tabpanel"] h3').text()).toBe('Subagents')
    i18n.language.value = 'zh'
    await flush()
    expect(w.get('[role="tabpanel"] h3').text()).toBe('子会话')
    w.unmount()
  })

  it('the theme picker switches to any theme', async () => {
    const { ui, w } = await dialog()
    const { THEMES } = await import('@/styles/themes')
    for (const th of THEMES) {
      await w.find(`[data-theme-option="${th.id}"]`).trigger('click')
      expect(ui.ui.theme).toBe(th.id)
      expect(document.documentElement.dataset.theme).toBe(th.id)
      expect(document.documentElement.dataset.palette).toBe(th.id)
    }
    w.unmount()
  })
})

describe('system theme', () => {
  function fakeOS(dark: boolean) {
    const listeners: (() => void)[] = []
    const mq = { matches: dark, addEventListener: (_: string, fn: () => void) => listeners.push(fn) }
    window.matchMedia = vi.fn(() => mq) as unknown as typeof window.matchMedia
    return {
      set(d: boolean) {
        mq.matches = d
        for (const fn of listeners) fn()
      },
    }
  }

  it('resolves to the chosen light and dark themes and follows the OS', async () => {
    const os = fakeOS(false)
    const { ui } = await setup()
    ui.setTheme('system')
    expect(document.documentElement.dataset.theme).toBe('system')
    expect(document.documentElement.dataset.palette).toBe('light')
    ui.setSystemThemes('github-light', 'tokyo-night')
    expect(document.documentElement.dataset.palette).toBe('github-light')
    os.set(true)
    expect(document.documentElement.dataset.palette).toBe('tokyo-night')
    expect(ui.ui.palette).toBe('tokyo-night')
    // A dark theme is not accepted for the light side, and the reverse.
    ui.setSystemThemes('nord', 'solarized-light')
    expect([ui.ui.systemLight, ui.ui.systemDark]).toEqual(['github-light', 'tokyo-night'])
    // The pair is saved at once; a reload reads it.
    vi.resetModules()
    const ui2 = await import('@/stores/ui')
    ui2.loadUIPrefs()
    expect([ui2.ui.theme, ui2.ui.systemLight, ui2.ui.systemDark]).toEqual(['system', 'github-light', 'tokyo-night'])
  })

  it('falls back to system for an unknown saved theme', async () => {
    fakeOS(true)
    const { ui, prefs } = await setup()
    prefs.savePref('theme', 'no-such-theme')
    prefs.savePref('systemThemes', 'garbage')
    ui.loadUIPrefs()
    expect(ui.ui.theme).toBe('system')
    expect(document.documentElement.dataset.palette).toBe('dark')
  })

  it('does not hijack ArrowDown inside ThemePicker OS selects', async () => {
    const { ui } = await setup()
    ui.setTheme('system')
    const { mount } = await import('@vue/test-utils')
    const ThemePicker = (await import('./ThemePicker.vue')).default
    const picker = mount(ThemePicker)
    try {
      await picker.get('[data-testid="system-light"]').trigger('keydown', { key: 'ArrowDown' })
      expect(ui.ui.theme).toBe('system')
      expect(picker.find('[data-testid="system-light"]').exists()).toBe(true)
    } finally {
      picker.unmount()
    }
  })
})
