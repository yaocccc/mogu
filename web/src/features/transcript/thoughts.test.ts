import { beforeEach, describe, expect, it, vi } from 'vitest'

async function setup() {
  vi.resetModules()
  localStorage.clear()
  const i18n = await import('@/lib/i18n')
  const ui = await import('@/stores/ui')
  const prefs = await import('@/stores/prefs')
  const ext = await import('@/ext')
  const transcript = await import('./index')
  i18n.language.value = 'en'
  ui.loadUIPrefs()
  transcript.install()
  return { ui, prefs, ext, transcript }
}

beforeEach(() => vi.useRealTimers())

describe('/thoughts', () => {
  it('reads on/off and its synonyms', async () => {
    const { transcript } = await setup()
    expect(['on', 'SHOW', 'yes', '显示', 'off', 'hide', '隐藏', '0', 'maybe', ''].map(transcript.parseThoughts)).toEqual([
      true, true, true, true, false, false, false, false, null, null,
    ])
  })

  it('toggles without an argument, saves globally, survives a reload, and is not /thinking', async () => {
    const { ui, prefs, ext } = await setup()
    expect(ui.ui.showThinking).toBe(true)
    const spec = ext.parseCommand('/thoughts')
    expect(spec?.spec.name).toBe('thoughts')
    expect(spec?.spec.description()).toContain('/thinking')
    expect(ext.parseCommand('/thinking high')?.spec.name).not.toBe('thoughts')
    ext.runCommand('/thoughts', null)
    expect(ui.ui.showThinking).toBe(false)
    expect(prefs.loadPref('showThinking', null)).toBe(false)
    expect(ui.ui.toasts.at(-1)?.text).toBe('Thinking hidden')
    ext.runCommand('/thoughts off', null)
    expect(ui.ui.showThinking).toBe(false)
    ext.runCommand('/thoughts on', null)
    expect(ui.ui.showThinking).toBe(true)
    // Toggling replaces the notice instead of stacking them.
    expect(ui.ui.toasts.filter((x) => x.text.startsWith('Thinking'))).toHaveLength(1)
    ext.runCommand('/thoughts sideways', null)
    expect(ui.ui.showThinking).toBe(true)
    expect(ui.ui.toasts.at(-1)?.level).toBe('warning')
    ext.runCommand('/thoughts hide', null)
    // A fresh page load reads it back.
    vi.resetModules()
    const ui2 = await import('@/stores/ui')
    ui2.loadUIPrefs()
    expect(ui2.ui.showThinking).toBe(false)
  })
})
