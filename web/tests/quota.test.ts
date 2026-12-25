import { describe, expect, it } from 'vitest'
import type { PluginSpan } from '@/protocol/types'
import { detailPercent, quotaCountdown, splitQuotaLabel } from '@/lib/quota'

describe('plugin meters', () => {
  it('counts down on the daemon clock in compact form and is empty when the reset is unknown', () => {
    const now = Date.UTC(2026, 0, 1)
    expect(quotaCountdown(0, now)).toBe('')
    expect(quotaCountdown(undefined, now)).toBe('')
    expect(quotaCountdown(now + 30 * 60_000, now)).toBe('30m')
    expect(quotaCountdown(now + 2 * 3_600_000, now)).toBe('2h')
    expect(quotaCountdown(now + 90 * 60_000, now)).toBe('1h 30m')
    expect(quotaCountdown(now + 5 * 86_400_000, now)).toBe('5d')
    expect(quotaCountdown(now + 74 * 3_600_000, now)).toBe('3d 2h')
    expect(quotaCountdown(now + (3 * 24 + 12) * 3_600_000, now)).toBe('3d 12h')
    expect(quotaCountdown(now - 5000, now)).toBe('0m')
  })

  it('recognizes plain percentage details while handling malformed or styled spans safely', () => {
    expect(detailPercent('0%')).toBe(0)
    expect(detailPercent('14%')).toBe(14)
    expect(detailPercent('85.5%')).toBe(85.5)
    expect(detailPercent('100%')).toBe(100)
    expect(detailPercent('10%', [{ text: '10%', bold: true, tone: 'danger' }])).toBe(10)
    expect(detailPercent('10%', 'bad' as unknown as PluginSpan[])).toBe(10)
    expect(detailPercent('10%', [null] as unknown as PluginSpan[])).toBe(10)
    expect(detailPercent('42')).toBeNull()
    expect(detailPercent('36.5k')).toBeNull()
    expect(detailPercent('∞')).toBeNull()
    expect(detailPercent('-5%')).toBeNull()
    expect(detailPercent('101%')).toBeNull()
    expect(detailPercent('50% off')).toBeNull()
    expect(detailPercent('50%', [{ text: '50%', code: true }])).toBeNull()
  })

  it('splits multi-instance prefixes cleanly without altering plain labels', () => {
    expect(splitQuotaLabel('Codex')).toEqual({ prefix: '', name: 'Codex' })
    expect(splitQuotaLabel('codex-work · Codex 7d')).toEqual({ prefix: 'codex-work', name: 'Codex 7d' })
    expect(splitQuotaLabel('pi · a · b')).toEqual({ prefix: 'pi', name: 'a · b' })
    expect(splitQuotaLabel(' · Leading')).toEqual({ prefix: '', name: '· Leading' })
    expect(splitQuotaLabel('Trailing · ')).toEqual({ prefix: '', name: 'Trailing ·' })
  })
})
