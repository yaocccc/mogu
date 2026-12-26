import { reactive } from 'vue'
import { registerTestReset } from '@/lib/testReset'
import type { Item, Working } from '@/protocol/types'
import { timeOf, workingText } from '@/lib/working'
import { onReset } from '@/stores/connection'

const MAX_STATS_SESSIONS = 64

/**
 * Stats of finished runs, by session key and item ID: the run's short stats
 * sit on its last reply or tool block. Kept for the page's lifetime only,
 * bounded to the most recent sessions and cleared on daemon switch/reset.
 */
const runs = reactive(new Map<string, Map<string, string>>())
/** Start time of the last recorded run per session key, to record each run once. */
const recorded = new Map<string, string>()

onReset(() => {
  runs.clear()
  recorded.clear()
})

export function runStatsFor(key: string): Map<string, string> | undefined {
  return runs.get(key)
}

/** The item a finished run's stats belong to: its last reply or tool after the last user message. */
export function statsTarget(items: readonly Item[]): string {
  for (let i = items.length - 1; i >= 0; i--) {
    const it = items[i]
    // Wait for the reply text before assigning stats to an earlier tool.
    if (it.role === 'user' || (it.deferredBytes && (!it.role || it.role === 'assistant'))) return ''
    if ((it.role === 'assistant' && it.text?.trim()) || it.role === 'tool' || it.role === 'toolResult') return it.id
  }
  return ''
}

/**
 * recordRun stores the stats of a settled run once. It returns true when
 * something new was recorded.
 */
export function recordRun(key: string, w: Working | undefined, items: readonly Item[]): boolean {
  if (!key || !w || w.active || !w.present || w.lineOnly) return false
  const id = w.started + '|' + w.ended
  if (recorded.get(key) === id) return false
  const target = statsTarget(items)
  if (!target) return false
  recorded.delete(key)
  recorded.set(key, id)
  const entry = runs.get(key) ?? new Map<string, string>()
  runs.delete(key)
  runs.set(key, entry)
  while (runs.size > MAX_STATS_SESSIONS) {
    const oldest = runs.keys().next().value
    if (oldest === undefined) break
    runs.delete(oldest)
    recorded.delete(oldest)
  }
  // Through the reactive map, so views showing these stats update.
  entry.set(target, workingText(w, timeOf(w.ended), false))
  return true
}

registerTestReset(() => {
  runs.clear()
  recorded.clear()
})
