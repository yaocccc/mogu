import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import * as ext from '@/ext'
import { installFeatures } from '@/features'
import * as i18n from '@/lib/i18n'
import * as prefs from '@/stores/prefs'
import * as ui from '@/stores/ui'
import { THEMES } from '@/styles/themes'
import { flush, resetTestPage } from '../../../tests/helpers'
import SettingsModal from './SettingsModal.vue'
import ThemePicker from './ThemePicker.vue'

async function setup() {
  resetTestPage()
  i18n.language.value = 'en'
  ui.loadUIPrefs()
  installFeatures()
  return { i18n, ui, prefs, ext }
}

async function dialog() {
  const env = await setup()
  const w = mount(SettingsModal, { attachTo: document.body })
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
    resetTestPage(true)
    i18n.language.value = 'en'
    ui.loadUIPrefs()
    expect([i18n.language.value, ui.ui.theme, ui.ui.showThinking, ui.ui.columnWidth]).toEqual(['zh', 'nord', false, 1200])
    expect('sidebarSide' in ui.ui).toBe(false)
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

    // Arrow keys move between groups.
    await w.get('[role="tablist"]').trigger('keydown', { key: 'Home' })
    expect(shown()).toEqual(['appearance'])
    await w.get('[role="tablist"]').trigger('keydown', { key: 'ArrowUp' })
    expect(shown()).toEqual([ids[ids.length - 1]])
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

  it('the theme picker switches to any theme', async () => {
    const { ui, w } = await dialog()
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
    resetTestPage(true)
    ui.loadUIPrefs()
    expect([ui.ui.theme, ui.ui.systemLight, ui.ui.systemDark]).toEqual(['system', 'github-light', 'tokyo-night'])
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
