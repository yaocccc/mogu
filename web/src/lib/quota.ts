import type { PluginMeter } from '@/protocol/types'
import { oneLine } from './format'

/** quotaShort is a two-letter name such as "Fb" for "Fable" unless the daemon gave one. */
export function quotaShort(p: Pick<PluginMeter, 'label' | 'short'>): string {
  const s = oneLine(p.short ?? '')
  if (s) return s
  const letters = Array.from(oneLine(p.label))
  if (letters.length < 2) return letters.join('')
  for (const r of letters.slice(1)) if (!'aeiouAEIOU -_.'.includes(r)) return letters[0] + r.toLowerCase()
  return letters.slice(0, 2).join('')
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
