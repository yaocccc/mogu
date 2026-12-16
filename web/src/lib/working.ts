import type { Working } from '@/protocol/types'
import { compactNumber } from '@/lib/format'

/**
 * Run metrics, as the terminal client shows them (pi-goui's working line):
 * "3 turns · ↑4.1k ↓650 · 52.3 TPS · 12s" while a run works and after it
 * settles, and the short "↑4.1k ↓650 · 12s" kept on the last reply of each
 * finished run.
 */

/** Unix ms of a Go time.Time string; 0 for the zero time or garbage. */
export function timeOf(s: string | undefined): number {
  if (!s) return 0
  const v = Date.parse(s)
  return Number.isFinite(v) && v > 946684800000 ? v : 0
}

function seconds(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000))
  return s >= 60 ? Math.floor(s / 60) + 'm' + (s % 60) + 's' : s + 's'
}

/** workingText formats run metrics; `end` is now (active) or the end time. */
export function workingText(w: Working, end: number, detailed: boolean): string {
  return workingParts(w, end, detailed).join(' · ')
}

/**
 * workingParts are the pieces of workingText (turns, tokens, TPS, time), for
 * views that draw their own separators.
 */
export function workingParts(w: Working, end: number, detailed: boolean): string[] {
  const started = timeOf(w.started)
  const elapsed = started && end > started ? end - started : 0
  const parts: string[] = []
  if (detailed) parts.push(w.turn > 1 ? w.turn + ' turns' : '1 turn')
  const usage: string[] = []
  if (w.input > 0) usage.push('↑' + compactNumber(w.input))
  if (w.output > 0) usage.push('↓' + compactNumber(w.output))
  if (usage.length) parts.push(usage.join(' '))
  if (detailed && elapsed > 0 && w.output > 0) parts.push((w.output / (elapsed / 1000)).toFixed(1) + ' TPS')
  parts.push(seconds(elapsed))
  return parts
}
