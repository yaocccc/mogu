import { reactive } from 'vue'
import type { Item, Working } from '@/protocol/types'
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

/**
 * Stats of finished runs, by session key and item ID: the run's short stats
 * sit on its last reply or tool block. Kept for the page's lifetime only.
 */
const runs = reactive(new Map<string, Map<string, string>>())
/** Start time of the last recorded run per session key, to record each run once. */
const recorded = new Map<string, string>()

export function runStatsFor(key: string): Map<string, string> | undefined {
  return runs.get(key)
}

/** The item a finished run's stats belong to: its last reply or tool after the last user message. */
export function statsTarget(items: readonly Item[]): string {
  for (let i = items.length - 1; i >= 0; i--) {
    const it = items[i]
    if (it.role === 'user') return ''
    if ((it.role === 'assistant' && it.text?.trim()) || it.role === 'tool' || it.role === 'toolResult') return it.id
  }
  return ''
}

/**
 * recordRun stores the stats of a settled run once. It returns true when
 * something new was recorded.
 */
export function recordRun(key: string, w: Working | undefined, items: readonly Item[]): boolean {
  if (!key || !w || w.active || !w.present) return false
  const id = w.started + '|' + w.ended
  if (recorded.get(key) === id) return false
  const target = statsTarget(items)
  if (!target) return false
  recorded.set(key, id)
  if (!runs.has(key)) runs.set(key, new Map())
  // Through the reactive map, so views showing these stats update.
  runs.get(key)!.set(target, workingText(w, timeOf(w.ended), false))
  return true
}
