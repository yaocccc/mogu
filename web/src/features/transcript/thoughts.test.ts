import { describe, expect, it, vi } from 'vitest'

// Showing the model's thinking is a setting (Settings → Appearance, covered
// in settings.test.ts); the transcript no longer adds a /thoughts command,
// so the text goes to Pi like any other unknown slash command.
describe('thinking visibility', () => {
  it('registers no /thoughts command', async () => {
    vi.resetModules()
    localStorage.clear()
    const ext = await import('@/ext')
    const { installFeatures } = await import('@/features')
    installFeatures()
    expect(ext.parseCommand('/thoughts')).toBeNull()
    expect(ext.runCommand('/thoughts off', null)).toBe(false)
  })
})
