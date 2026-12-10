import { fenced, reportMarkdown } from './format'
import { fromPlain, isObject, writeJSON } from './json'
import type { WorkerTask } from './model'

/**
 * The result fields a brief shows (Go WorkerTaskSummaryRows' allowlist):
 * never transport IDs, execution objects or raw payloads.
 */
const BRIEF_KEYS = ['status', 'summary', 'validation', 'acceptance', 'changed_files', 'findings', 'risks', 'error']

/** briefResult is the task's result as Markdown ('' when it has none). */
export function briefResult(task: WorkerTask): string {
  if (task.result) {
    const brief: Record<string, unknown> = {}
    for (const k of BRIEF_KEYS) if (Object.hasOwn(task.result, k)) brief[k] = task.result[k]
    if (!Object.keys(brief).length) return ''
    const value = fromPlain(brief)
    const text = writeJSON(value)
    const md = reportMarkdown(text)
    if (md !== text) return md
    // Not a full report (no status or summary): show the fields as data.
    if (isObject(value) && typeof value.error === 'string' && Object.keys(value).length === 1) return value.error
    return fenced(text, 'json').trim()
  }
  if (task.resultText) {
    const md = reportMarkdown(task.resultText)
    return md
  }
  return ''
}
