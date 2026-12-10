import { describe, expect, it } from 'vitest'
import type { PlanQuota } from '@/protocol/types'
import { knownQuotas, quotaCountdown, quotaShort, quotaTone } from '@/lib/quota'

describe('plan usage', () => {
  it('drops plans whose remaining share is unknown and keeps a measured 0%', () => {
    const plans: PlanQuota[] = [
      { label: 'Codex', short: 'Cx', remainingPercent: 56, resetAt: 1000 },
      { label: 'Claude', short: 'Cl' },
      { label: 'Fable', remainingPercent: 0 },
      { label: 'Odd', remainingPercent: Number.NaN },
      { label: 'Over', remainingPercent: 140 },
    ]
    expect(knownQuotas(plans).map((x) => [x.short, x.remaining, x.resetAt])).toEqual([
      ['Cx', 56, 1000],
      ['Fb', 0, 0],
      ['Ov', 100, 0],
    ])
    expect(knownQuotas(undefined)).toEqual([])
    expect(knownQuotas(null)).toEqual([])
    expect(quotaShort({ label: 'Opus' })).toBe('Op')
    expect([quotaTone(26), quotaTone(25), quotaTone(10.5), quotaTone(10)]).toEqual(['', 'warning', 'warning', 'danger'])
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
