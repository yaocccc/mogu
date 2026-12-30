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

const WINDOW_RE = /^(.*\S)\s+(\d+[mhdw])$/i

export interface ParsedQuotaLabel {
  /** Optional multi-instance/backend tag before " · " (e.g. "pi", "agy"). */
  backend: string
  /** Core model or item name without backend prefix or trailing window token. */
  name: string
  /** Optional trailing window/cycle token (e.g. "7d", "5h", "30m"). */
  window: string
}

/**
 * parseQuotaLabel splits a daemon quota label such as "agy · Gemini Models 7d"
 * into backend tag, model name, and optional trailing quota window token.
 */
export function parseQuotaLabel(label: string, extractWindow = true): ParsedQuotaLabel {
  const text = oneLine(label)
  const sep = text.indexOf(' · ')
  let backend = ''
  let rest = text
  if (sep > 0 && sep + 3 < text.length) {
    backend = text.slice(0, sep)
    rest = text.slice(sep + 3)
  }
  if (extractWindow) {
    const match = WINDOW_RE.exec(rest)
    if (match) return { backend, name: match[1], window: match[2] }
  }
  return { backend, name: rest, window: '' }
}

const PLAIN_NUMBER_RE = /^(\d+)(\.\d+)?$/

/**
 * formatQuotaValue adds thousand separators to plain numeric balances
 * ("82334" -> "82,334") while leaving formatted text, symbols ("∞") and
 * styled plugin spans untouched.
 */
export function formatQuotaValue(value: string, spans?: PluginSpan[]): string {
  const text = oneLine(value)
  if (Array.isArray(spans) && spans.length > 0) return text
  const match = PLAIN_NUMBER_RE.exec(text.trim())
  if (!match) return text
  const intPart = match[1].replace(/\B(?=(\d{3})+(?!\d))/g, ',')
  return match[2] ? intPart + match[2] : intPart
}

export type QuotaTone = 'ok' | 'warning' | 'danger'

/** Remaining quota: exhausted at zero, low below 15%. */
export function resolveQuotaTone(percent: number): QuotaTone {
  if (percent <= 0) return 'danger'
  return percent < 15 ? 'warning' : 'ok'
}
