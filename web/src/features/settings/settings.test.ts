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
  const args = await import('./args')
  const settings = await import('./index')
  i18n.language.value = 'en'
  ui.loadUIPrefs()
  settings.install()
  return { i18n, ui, prefs, ext, args }
}

beforeEach(() => vi.useRealTimers())

describe('settings dialog', () => {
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

  it('saves each choice the moment it is clicked; closing keeps it', async () => {
    const { i18n, ui, prefs, w, option } = await dialog()
    expect(w.find('[data-testid="settings-cancel"]').exists()).toBe(false)
    expect(w.find('[data-testid="settings-done"]').exists()).toBe(false)
    expect(w.findAll('footer')).toHaveLength(0)

    await option('[data-testid="setting-thinking"]', 'Hide').trigger('click')
    expect(ui.ui.showThinking).toBe(false)
    expect(prefs.loadPref('showThinking', null)).toBe(false)
    await option('', 'Right').trigger('click')
    expect(prefs.loadPref('sidebarSide', null)).toBe('right')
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
    expect([i18n.language.value, ui.ui.theme, ui.ui.sidebarSide, ui.ui.showThinking]).toEqual(['zh', 'nord', 'right', false])

    // A fresh page load reads the saved values.
    vi.resetModules()
    const i18n2 = await import('@/lib/i18n')
    const ui2 = await import('@/stores/ui')
    i18n2.language.value = 'en'
    ui2.loadUIPrefs()
    expect([i18n2.language.value, ui2.ui.theme, ui2.ui.sidebarSide, ui2.ui.showThinking, ui2.ui.columnWidth]).toEqual(['zh', 'nord', 'right', false, 1200])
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

  it('defaults the language to the browser language', async () => {
    const { i18n } = await setup()
    expect(i18n.detectLanguage(['zh-CN', 'en'])).toBe('zh')
    expect(i18n.detectLanguage(['en-US', 'zh-CN'])).toBe('en')
    expect(i18n.detectLanguage([])).toBe('en')
  })
})

describe('settings commands', () => {
  it('/theme and /language set values; without arguments /language toggles', async () => {
    const { ext, ui, i18n } = await setup()
    expect(ext.runCommand('/theme dark', null)).toBe(true)
    expect(ui.ui.theme).toBe('dark')
    ext.runCommand('/theme nonsense', null)
    expect(ui.ui.theme).toBe('dark')
    expect(ui.ui.toasts.some((t) => t.level === 'warning')).toBe(true)
    ext.runCommand('/language zh', null)
    expect(i18n.language.value).toBe('zh')
    ext.runCommand('/language', null)
    expect(i18n.language.value).toBe('en')
  })

  it('/width sets 760, 900 or 1200; without an argument it steps through them', async () => {
    const { ext, ui, prefs } = await setup()
    expect(ext.runCommand('/width 760', null)).toBe(true)
    expect(ui.ui.columnWidth).toBe(760)
    expect(prefs.loadPref('columnWidth', null)).toBe(760)
    ext.runCommand('/width 1200px', null)
    expect(ui.ui.columnWidth).toBe(1200)
    ext.runCommand('/width', null)
    expect(ui.ui.columnWidth).toBe(760)
    ext.runCommand('/width 1000', null)
    expect(ui.ui.columnWidth).toBe(760)
    expect(ui.ui.toasts.some((t) => t.level === 'warning')).toBe(true)
    // A broken saved value falls back to the default.
    localStorage.setItem(prefs.prefKey('columnWidth'), '123')
    ui.loadUIPrefs()
    expect(ui.ui.columnWidth).toBe(900)
  })

  it('/setting opens one dialog, scrolled to a section; /theme without arguments opens it at appearance', async () => {
    const { ext, ui } = await setup()
    ext.runCommand('/setting connection', null)
    ext.runCommand('/setting', null)
    await flush()
    expect(ui.ui.layers).toHaveLength(1)
    expect(ui.ui.layers[0].props).toEqual({ section: 'connection' })
    ui.closeAllLayers()
    ext.runCommand('/theme', null)
    expect(ui.ui.layers[0].props).toEqual({ section: 'appearance' })
  })

  it('parses theme and language names', async () => {
    const { args } = await setup()
    expect(['light', 'DARK', 'auto', '跟随系统', 'x'].map(args.parseTheme)).toEqual(['light', 'dark', 'system', 'system', null])
    expect(['nord', 'Tokyo Night', 'rose_pine', '深色'].map(args.parseTheme)).toEqual(['nord', 'tokyo-night', 'rose-pine', 'dark'])
    expect(['en', 'English', '中文', 'zh-CN', 'fr'].map(args.parseLanguage)).toEqual(['en', 'en', 'zh', 'zh', null])
  })

  it('/theme switches to any theme and lists them all', async () => {
    const { ext, ui } = await setup()
    const { THEMES } = await import('@/styles/themes')
    for (const th of THEMES) {
      ext.runCommand('/theme ' + th.id, null)
      expect(ui.ui.theme).toBe(th.id)
      expect(document.documentElement.dataset.theme).toBe(th.id)
      expect(document.documentElement.dataset.palette).toBe(th.id)
    }
    ext.runCommand('/theme list', null)
    const listed = ui.ui.toasts.at(-1)!.text
    for (const th of THEMES) expect(listed).toContain(th.id)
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
})
