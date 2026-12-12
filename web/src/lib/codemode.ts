import { parseJSON } from './values'
import { countByKind } from './format'
import { t } from './i18n'

/** Tool names are independent of case and namespace ("functions.worker"). */
export const toolKind = (name?: string) => (name ?? '').toLowerCase().split('.').pop()!

/** Complete string fields of a cut argument preview, in order. Keys are internal constants. */
export function* previewFields(args: string, ...keys: string[]): Generator<[string, string]> {
  const re = new RegExp('"(' + keys.join('|') + ')"\\s*:\\s*("(?:[^"\\\\]|\\\\.)*")', 'g')
  for (const [, key, raw] of args.matchAll(re)) {
    const value = parseJSON(raw)
    if (typeof value === 'string') yield [key, value]
  }
}

export function callState(c: { status: string; error: string }, includeStarted = false) {
  const s = c.status.toLowerCase()
  if (s === 'cancelled' || s === 'canceled') return 'cancelled'
  if (c.error || s === 'error' || s === 'failed') return 'error'
  if (s === 'running' || s === 'pending' || (includeStarted && s === 'started')) return 'running'
  return 'done'
}

export function taskCount(n: number, cut: boolean, modes: string[]): string {
  const count = (cut ? '≥' : '') + n
  return countByKind(modes) || t(count + (n === 1 && !cut ? ' task' : ' tasks'), count + ' 个任务')
}

export function seconds(ms?: number): string {
  if (ms === undefined || ms < 0) return ''
  return ms < 1000 ? Math.round(ms) + 'ms' : (ms / 1000).toFixed(1) + 's'
}
