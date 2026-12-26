import { describe, expect, it } from 'vitest'
import * as ext from '@/ext'
import { installFeatures } from '@/features'
import { resetTestPage } from '../../../tests/helpers'

// Showing the model's thinking is a setting (Settings → Appearance, covered
// in settings.test.ts); the transcript no longer adds a /thoughts command,
// so the text goes to Pi like any other unknown slash command.
describe('thinking visibility', () => {
  it('registers no /thoughts command', () => {
    resetTestPage()
    installFeatures()
    expect(ext.parseCommand('/thoughts')).toBeNull()
    expect(ext.runCommand('/thoughts off', null)).toBe(false)
  })
})
