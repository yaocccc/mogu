// @vitest-environment node
import { describe, expect, it } from 'vitest'
import { visibleBars } from '@/features/sidebar/history'
import type { PluginSpan } from '@/protocol/types'
import {
  detailPercent,
  formatQuotaValue,
  isBuiltinQuotaTitle,
  parseQuotaLabel,
  quotaCountdown,
  resolveQuotaTone,
} from '@/lib/quota'

describe('plugin meters', () => {
  // Inner footer widths, not viewport widths. Chromium checks the actual
  // insets, target separation and rendered +N at representative sizes.
  it.each([
    // Two inline items and three stacked gauges both fit at exactly 210px.
    [2, 210, 1, 2],
    [3, 210, 2, 3],
    // The overflow fixture shows +10 at 279px, then +9 one pixel later.
    [13, 280, 3, 4],
  ])('fits %i sources across the %ipx boundary', (count, width, below, at) => {
    expect(visibleBars(count, width - 1)).toBe(below)
    expect(visibleBars(count, width)).toBe(at)
  })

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

  it('parses backend tag, model name, and optional trailing quota window cleanly', () => {
    expect(parseQuotaLabel('Codex')).toEqual({ backend: '', name: 'Codex', window: '' })
    expect(parseQuotaLabel('Codex 7d')).toEqual({ backend: '', name: 'Codex', window: '7d' })
    expect(parseQuotaLabel('codex-work · Codex 7d')).toEqual({ backend: 'codex-work', name: 'Codex', window: '7d' })
    expect(parseQuotaLabel('agy · Gemini Models 5h')).toEqual({ backend: 'agy', name: 'Gemini Models', window: '5h' })
    expect(parseQuotaLabel('pi · Codex credits', false)).toEqual({ backend: 'pi', name: 'Codex credits', window: '' })
    expect(parseQuotaLabel('pool-4')).toEqual({ backend: '', name: 'pool-4', window: '' })
    expect(parseQuotaLabel(' · Leading')).toEqual({ backend: '', name: '· Leading', window: '' })
  })

  it('formats plain numeric balances with thousand separators without altering symbols or styled spans', () => {
    expect(formatQuotaValue('42')).toBe('42')
    expect(formatQuotaValue('1000')).toBe('1,000')
    expect(formatQuotaValue('82334')).toBe('82,334')
    expect(formatQuotaValue('1234567.5')).toBe('1,234,567.5')
    expect(formatQuotaValue('∞')).toBe('∞')
    expect(formatQuotaValue('36.5k')).toBe('36.5k')
    expect(formatQuotaValue('12000', [{ text: '12000', code: true }])).toBe('12000')
  })

  it('resolves built-in quota tones (<15% warning, 0% danger) while preserving plugin tones', () => {
    expect(isBuiltinQuotaTitle('QUOTA')).toBe(true)
    expect(isBuiltinQuotaTitle(' quota ')).toBe(true)
    expect(isBuiltinQuotaTitle('Plan usage')).toBe(false)

    expect(resolveQuotaTone(62, '', true)).toBe('ok')
    expect(resolveQuotaTone(18, 'warning', true)).toBe('ok')
    expect(resolveQuotaTone(15, 'warning', true)).toBe('ok')
    expect(resolveQuotaTone(14, 'warning', true)).toBe('warning')
    expect(resolveQuotaTone(7, 'danger', true)).toBe('warning')
    expect(resolveQuotaTone(0, 'danger', true)).toBe('danger')

    expect(resolveQuotaTone(20, 'warning', false)).toBe('warning')
    expect(resolveQuotaTone(8, 'danger', false)).toBe('danger')
    expect(resolveQuotaTone(5, '', false)).toBe('ok')
    expect(resolveQuotaTone(0, '', false)).toBe('ok')
  })
})
