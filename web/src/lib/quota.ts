import type { PlanQuota } from '@/protocol/types'
import { oneLine } from './format'

/**
 * Plan usage (usage.plans) as shown by the sidebar row and the dashboard
 * widget. Only plans whose remaining share is known are shown (a measured
 * 0% included); a plan without one, or without a reset time, never shows a
 * placeholder.
 */
export interface Quota {
  label: string
  short: string
  /** Remaining share, 0–100. */
  remaining: number
  /** Unix ms on the daemon's clock; 0 when unknown. */
  resetAt: number
}

export function knownQuotas(plans: PlanQuota[] | undefined | null): Quota[] {
  const out: Quota[] = []
  for (const p of plans ?? []) {
    const v = p.remainingPercent
    if (typeof v !== 'number' || !Number.isFinite(v)) continue
    out.push({ label: oneLine(p.label), short: quotaShort(p), remaining: Math.min(100, Math.max(0, v)), resetAt: p.resetAt && p.resetAt > 0 ? p.resetAt : 0 })
  }
  return out
}

/** quotaShort is a two-letter name such as "Fb" for "Fable" unless the daemon gave one. */
export function quotaShort(p: Pick<PlanQuota, 'label' | 'short'>): string {
  const s = oneLine(p.short ?? '')
  if (s) return s
  const letters = Array.from(oneLine(p.label))
  if (letters.length < 2) return letters.join('')
  for (const r of letters.slice(1)) if (!'aeiouAEIOU -_.'.includes(r)) return letters[0] + r.toLowerCase()
  return letters.slice(0, 2).join('')
}

/** quotaTone: "danger" at 10% left or less, "warning" at 25% or less. */
export function quotaTone(remaining: number): 'danger' | 'warning' | '' {
  if (remaining <= 10) return 'danger'
  if (remaining <= 25) return 'warning'
  return ''
}

/** quotaCountdown to a reset (both Unix ms, daemon clock): "3d12h", "4h5m", "30m"; '' when unknown. */
export function quotaCountdown(resetAt: number | undefined, now: number): string {
  if (!resetAt || !(resetAt > 0) || !(now > 0)) return ''
  const minutes = Math.max(0, Math.ceil((resetAt - now) / 60_000))
  const days = Math.floor(minutes / 1440)
  const hours = Math.floor((minutes % 1440) / 60)
  if (days > 0) return `${days}d${hours}h`
  if (hours > 0) return `${hours}h${minutes % 60}m`
  return `${minutes}m`
}
