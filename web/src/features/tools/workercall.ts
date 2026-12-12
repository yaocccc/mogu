import { toolKind } from './util'

/**
 * A worker() call made by a codemode script, read from its argument preview.
 * Pi keeps that preview as compact JSON cut to 200 characters
 * (pi-coding-agent dist/extensions/codemode/execute.js, previewArgs with
 * ARGS_PREVIEW_CHARS), so a batch of several tasks is usually cut: then the
 * tasks seen so far are counted and shown as "at least".
 */
export interface WorkerCallInfo {
  /** Tasks started by the call (0 for a continue or cancel call). */
  tasks: number
  /** The preview was cut, so there may be more tasks than counted. */
  atLeast: boolean
  /** batchId of a continue ({batchId}) or cancel call. */
  batchId: string
  cancel: boolean
  /** Titles (or objectives) of the tasks seen, in order. */
  titles: string[]
  /** Mode of every task, in order; empty when the preview was cut. */
  modes: string[]
}

export function isWorkerCall(name: string): boolean {
  return toolKind(name) === 'worker'
}

function plain(v: unknown): Record<string, unknown> | null {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null
}

function stringField(m: Record<string, unknown> | null, ...keys: string[]): string {
  for (const k of keys) {
    const v = m?.[k]
    if (typeof v === 'string' && v.trim()) return v
  }
  return ''
}

/** Complete JSON string values of key in a cut preview, in order. */
function strings(text: string, key: string): string[] {
  const out: string[] = []
  const re = new RegExp('"' + key + '"\\s*:\\s*("(?:[^"\\\\]|\\\\.)*")', 'g')
  for (const m of text.matchAll(re)) {
    try {
      out.push(JSON.parse(m[1]) as string)
    } catch {
      /* not a whole string */
    }
  }
  return out
}

export function workerCallInfo(args: string): WorkerCallInfo {
  const info: WorkerCallInfo = { tasks: 0, atLeast: false, batchId: '', cancel: false, titles: [], modes: [] }
  let parsed: unknown
  try {
    parsed = JSON.parse(args)
  } catch {
    parsed = undefined
  }
  const root = plain(parsed)
  if (root) {
    let tasks = Array.isArray(root.tasks) ? root.tasks : []
    if (!tasks.length && plain(root.task)) tasks = [root.task]
    info.tasks = tasks.length
    info.titles = tasks.map((x) => stringField(plain(x), 'title', 'objective')).filter(Boolean)
    info.modes = tasks.map((x) => stringField(plain(x), 'mode'))
    info.batchId = stringField(root, 'batchId')
    info.cancel = root.cancel === true
    return info
  }
  // A cut preview: count what is there.
  const titles = strings(args, 'title')
  const objectives = strings(args, 'objective')
  const modes = (args.match(/"mode"\s*:/g) ?? []).length
  const opened = (args.match(/"objective"\s*:/g) ?? []).length
  info.tasks = Math.max(modes, opened, titles.length)
  info.atLeast = info.tasks > 0 || /"tasks"\s*:/.test(args)
  info.titles = titles.length ? titles : objectives
  info.batchId = strings(args, 'batchId')[0] ?? ''
  info.cancel = /"cancel"\s*:\s*true/.test(args)
  return info
}
