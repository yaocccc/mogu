import { describe, expect, it } from 'vitest'
import { quotaCountdown, quotaShort } from '@/lib/quota'

describe('plugin meters', () => {
  it('uses the explicit short name or derives it from the label', () => {
    expect(quotaShort({ label: 'Codex', short: 'Cx' })).toBe('Cx')
    expect(quotaShort({ label: 'Fable' })).toBe('Fb')
    expect(quotaShort({ label: 'Opus' })).toBe('Op')
  })

  it('counts down on the daemon clock and is empty when the reset is unknown', () => {
    const now = Date.UTC(2026, 0, 1)
    expect(quotaCountdown(0, now)).toBe('')
    expect(quotaCountdown(undefined, now)).toBe('')
    expect(quotaCountdown(now + 30 * 60_000, now)).toBe('30m')
    expect(quotaCountdown(now + 90 * 60_000, now)).toBe('1h30m')
    expect(quotaCountdown(now + 74 * 3_600_000, now)).toBe('3d2h')
    expect(quotaCountdown(now + (3 * 24 + 12) * 3_600_000, now)).toBe('3d12h')
    expect(quotaCountdown(now - 5000, now)).toBe('0m')
  })
})
