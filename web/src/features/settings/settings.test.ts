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
  const preview = await import('./preview')
  const settings = await import('./index')
  i18n.language.value = 'en'
  ui.loadUIPrefs()
  settings.install()
  return { i18n, ui, prefs, ext, preview }
}

beforeEach(() => vi.useRealTimers())

describe('settings preview', () => {
  it('applies and saves changes at once; Cancel restores them and the saved values', async () => {
    const { i18n, ui, prefs, preview } = await setup()
    ui.setTheme('light')
    const p = preview.startPreview()
    let restored = 0
    p.onCancel(() => restored++)
    ui.setLanguage('zh')
    ui.setTheme('dark')
    ui.setSidebarSide('right')
    ui.setShowThinking(false)
    expect(prefs.loadPref('language', null)).toBe('zh')
    expect(prefs.loadPref('showThinking', null)).toBe(false)
    expect(document.documentElement.dataset.theme).toBe('dark')
    p.cancel()
    expect(i18n.language.value).toBe('en')
    expect(ui.ui.theme).toBe('light')
    expect(ui.ui.sidebarSide).toBe('left')
    expect(prefs.loadPref('language', null)).toBe('en')
    expect(prefs.loadPref('theme', null)).toBe('light')
    expect(prefs.loadPref('sidebarSide', null)).toBe('left')
    expect(ui.ui.showThinking).toBe(true)
    expect(prefs.loadPref('showThinking', null)).toBe(true)
    expect(restored).toBe(1)
    p.cancel() // only once
    expect(restored).toBe(1)
  })

  it('keeps everything on Done, and a reload reads the saved values', async () => {
    const { ui, preview } = await setup()
    const p = preview.startPreview()
    ui.setLanguage('zh')
    ui.setTheme('dark')
    p.commit()
    p.cancel()
    expect(ui.ui.theme).toBe('dark')
    // A fresh page load.
    vi.resetModules()
    const i18n2 = await import('@/lib/i18n')
    const ui2 = await import('@/stores/ui')
    i18n2.language.value = 'en'
    ui2.loadUIPrefs()
    expect(i18n2.language.value).toBe('zh')
    expect(ui2.ui.theme).toBe('dark')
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
    const { preview } = await setup()
    expect(['light', 'DARK', 'auto', '跟随系统', 'x'].map(preview.parseTheme)).toEqual(['light', 'dark', 'system', 'system', null])
    expect(['nord', 'Tokyo Night', 'rose_pine', '深色'].map(preview.parseTheme)).toEqual(['nord', 'tokyo-night', 'rose-pine', 'dark'])
    expect(['en', 'English', '中文', 'zh-CN', 'fr'].map(preview.parseLanguage)).toEqual(['en', 'en', 'zh', 'zh', null])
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
    const { ui, preview } = await setup()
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
    // Cancel restores the pair; a reload reads it.
    const p = preview.startPreview()
    ui.setSystemThemes('catppuccin-latte', 'dracula')
    p.cancel()
    expect([ui.ui.systemLight, ui.ui.systemDark]).toEqual(['github-light', 'tokyo-night'])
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
