import type { PluginSpan } from '@/protocol/types'
import { oneLine } from './format'

/** quotaCountdown to a reset (both Unix ms, daemon clock): "3d 12h", "5d", "4h 5m", "2h", "30m"; '' when unknown. */
export function quotaCountdown(resetAt: number | undefined, now: number): string {
  if (!resetAt || !(resetAt > 0) || !(now > 0)) return ''
  const minutes = Math.max(0, Math.ceil((resetAt - now) / 60_000))
  const days = Math.floor(minutes / 1440)
  const hours = Math.floor((minutes % 1440) / 60)
  const mins = minutes % 60
  if (days > 0) return hours > 0 ? `${days}d ${hours}h` : `${days}d`
  if (hours > 0) return mins > 0 ? `${hours}h ${mins}m` : `${hours}h`
  return `${minutes}m`
}

const PERCENT_RE = /^(\d+(?:\.\d+)?)%$/

/**
 * detailPercent parses a plain percentage detail value ("14%", "85%", "0%")
 * into 0..100 so percentage quota rows share the inline bar layout with meters.
 * Richly formatted spans (code, italic, underline, strike) stay plain values.
 */
export function detailPercent(value: string, spans?: PluginSpan[]): number | null {
  if (Array.isArray(spans) && spans.some(s => s && typeof s === 'object' && (s.code || s.italic || s.underline || s.strike))) {
    return null
  }
  const match = PERCENT_RE.exec(oneLine(value).trim())
  if (!match) return null
  const n = Number(match[1])
  return Number.isFinite(n) && n >= 0 && n <= 100 ? n : null
}

/**
 * splitQuotaLabel separates an optional multi-instance prefix ("instance · Plan")
 * so popover rows can deemphasize the instance while preserving exact text.
 */
export function splitQuotaLabel(label: string): { prefix: string; name: string } {
  const text = oneLine(label)
  const sep = text.indexOf(' · ')
  if (sep > 0 && sep + 3 < text.length) {
    return { prefix: text.slice(0, sep), name: text.slice(sep + 3) }
  }
  return { prefix: '', name: text }
}
