// worker() calls made inside a codemode script, read from the codemode tool
// item. What Pi records (checked in the sources, read-only):
// - pi-coding-agent dist/extensions/codemode/tool.d.ts: details.calls[] of
//   CodemodeNestedCall {id, name, args, status: running|ok|error|cancelled,
//   durationMs?, error?, cost?}; args is compact JSON cut to 200 characters
//   (execute.js previewArgs, ARGS_PREVIEW_CHARS). Nested results are NOT
//   recorded: only the script's own output (item text) is.
// - The output starts with "Script completed|failed\nWall time N seconds\n
//   Output:\n"; several text() items are separated by "==> text N/M <==".
// - extensions/worker/index.ts batchResponse: worker() returns the text
//   JSON.stringify({batchId, status, result: {status, results: [...],
//   truncated?}}) when finished, or {batchId, status: running|cancelling,
//   finished: false, tasks: [{taskId, status}], result: null, next_action}
//   while running; results are data.ts modelVisibleResult objects (status,
//   summary, changed_files, validation, acceptance, findings, risks,
//   out_of_scope, recommended_next_action, failure, execution, truncated…).
// A script may print that text as is, parse it, or print parts of it, so
// results are recognized by shape wherever they appear in the output.
import { contractOf, reportMarkdown, type Contract } from './format'
import { isObject, parseAt, parseFirst, writeJSON, type JValue } from './json'

export const MAX_SCAN = 2_000_000
const MAX_CANDIDATES = 400
const MAX_REPORT = 60_000

export interface WorkerTaskReport {
  status: string
  /** Markdown of the report, or of its JSON when it is not a full report. */
  markdown: string
  /** Model, preset and turns from result.execution, when present. */
  execution: string
  raw: string
}

export interface WorkerBatchResult {
  batchId: string
  status: string
  truncated: boolean
  /** Still running: the extension's own next step for the caller. */
  note: string
  tasks: WorkerTaskReport[]
  raw: string
}

export interface CodemodeWorkerCall {
  /** Position among the script's calls. */
  position: number
  status: string
  durationMs?: number
  error: string
  /** The recorded argument preview, as is. */
  args: string
  /** The preview was cut, so only the start of the call is known. */
  cut: boolean
  batchId: string
  cancel: boolean
  /** One per task seen in the arguments (complete or partial). */
  contracts: Contract[]
  result: WorkerBatchResult | null
}

type Obj = { [key: string]: JValue }

function plainObj(v: unknown): Record<string, unknown> | null {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null
}

/** isWorkerName: worker, also with a namespace ("functions.worker"). */
export function isWorkerName(name: unknown): boolean {
  const n = typeof name === 'string' ? name.toLowerCase() : ''
  return n === 'worker' || n.endsWith('.worker')
}

function str(v: JValue | undefined): string {
  return typeof v === 'string' ? v : ''
}

// ---- arguments ----

const PARTIAL_KEYS = ['mode', 'title', 'objective', 'preset', 'sessionMode', 'cwd', 'context']

/** Complete string fields of a cut preview, grouped into tasks (a repeated key starts the next). */
function partialTasks(args: string): Obj[] {
  const re = new RegExp('"(' + PARTIAL_KEYS.join('|') + ')"\\s*:\\s*("(?:[^"\\\\]|\\\\.)*")', 'g')
  const tasks: Obj[] = []
  let cur: Obj | null = null
  for (const m of args.matchAll(re)) {
    let value: string
    try {
      value = JSON.parse(m[2]) as string
    } catch {
      continue
    }
    if (!cur || Object.hasOwn(cur, m[1])) {
      cur = {}
      tasks.push(cur)
    }
    cur[m[1]] = value
  }
  return tasks
}

function readArgs(args: string): Pick<CodemodeWorkerCall, 'cut' | 'batchId' | 'cancel' | 'contracts'> {
  const first = args.trim() ? parseFirst(args) : null
  if (first && isObject(first.value) && args.slice(first.end).trim() === '') {
    const root = first.value
    let tasks = Array.isArray(root.tasks) ? root.tasks : []
    if (!tasks.length && isObject(root.task)) tasks = [root.task]
    return {
      cut: false,
      batchId: str(root.batchId),
      cancel: root.cancel === true,
      contracts: tasks.filter(isObject).map((x) => contractOf(x)),
    }
  }
  const batch = /"batchId"\s*:\s*("(?:[^"\\]|\\.)*")/.exec(args)
  let batchId = ''
  try {
    batchId = batch ? (JSON.parse(batch[1]) as string) : ''
  } catch {
    batchId = ''
  }
  return {
    cut: true,
    batchId,
    cancel: /"cancel"\s*:\s*true/.test(args),
    contracts: partialTasks(args).map((x) => contractOf(x)),
  }
}

/** workerCalls lists the worker() calls of a codemode item's details. */
export function workerCalls(details: unknown): CodemodeWorkerCall[] {
  const d = plainObj(details)
  const calls = Array.isArray(d?.calls) ? d.calls : []
  const out: CodemodeWorkerCall[] = []
  calls.forEach((raw, position) => {
    const c = plainObj(raw)
    if (!c || !isWorkerName(c.name)) return
    let args = ''
    if (typeof c.args === 'string') args = c.args
    else if (c.args !== undefined) {
      try {
        args = JSON.stringify(c.args)
      } catch {
        args = ''
      }
    }
    out.push({
      position,
      status: typeof c.status === 'string' ? c.status : '',
      durationMs: typeof c.durationMs === 'number' && Number.isFinite(c.durationMs) ? c.durationMs : undefined,
      error: typeof c.error === 'string' ? c.error : '',
      args,
      ...readArgs(args),
      result: null,
    })
  })
  return out
}

// ---- results ----

const REPORT_KEYS = ['summary', 'validation', 'acceptance', 'findings', 'risks', 'changed_files', 'recommended_next_action', 'out_of_scope', 'failure']

function isReport(v: JValue): v is Obj {
  return isObject(v) && typeof v.status === 'string' && REPORT_KEYS.some((k) => Object.hasOwn(v, k))
}

function executionLine(v: JValue | undefined): string {
  if (!isObject(v)) return ''
  const usage = isObject(v.usage) ? v.usage : null
  const parts = [str(v.actual_model_id) || str(v.resolved_model_id), str(v.resolved_preset) || str(v.requested_preset), str(v.actual_thinking)]
  const turns = usage?.turns
  if (turns !== undefined && turns !== null && !isObject(turns) && !Array.isArray(turns)) parts.push(String(turns) + ' turns')
  return parts.filter(Boolean).join(' · ')
}

function taskReport(v: JValue): WorkerTaskReport {
  const raw = writeJSON(v)
  if (!isObject(v)) return { status: '', markdown: '```json\n' + raw + '\n```', execution: '', raw }
  const rest = { ...v }
  const execution = executionLine(rest.execution)
  if (execution) delete rest.execution
  let text = writeJSON(rest)
  let md = reportMarkdown(text)
  if (md === text) md = '```json\n' + text + '\n```'
  if (md.length > MAX_REPORT) md = md.slice(0, MAX_REPORT) + '\n\n…'
  text = raw.length > MAX_REPORT ? raw.slice(0, MAX_REPORT) + '\n…' : raw
  return { status: str(v.status), markdown: md, execution, raw: text }
}

/** asBatch reads a JSON value as a worker() result, if it is one. */
export function asBatch(v: JValue): WorkerBatchResult | null {
  const raw = () => {
    const s = writeJSON(v)
    return s.length > MAX_REPORT * 4 ? s.slice(0, MAX_REPORT * 4) + '\n…' : s
  }
  if (Array.isArray(v)) {
    if (!v.length || !v.every(isReport)) return null
    return { batchId: '', status: '', truncated: false, note: '', tasks: v.map(taskReport), raw: raw() }
  }
  if (!isObject(v)) return null
  const result = isObject(v.result) ? v.result : null
  const results = Array.isArray(result?.results) ? result.results : Array.isArray(v.results) ? v.results : null
  if (typeof v.batchId === 'string' && v.batchId && (Object.hasOwn(v, 'result') || Object.hasOwn(v, 'status') || Object.hasOwn(v, 'tasks'))) {
    const out: WorkerBatchResult = {
      batchId: v.batchId,
      status: str(v.status) || str(result?.status),
      truncated: result?.truncated === true || v.truncated === true,
      note: str(v.next_action),
      tasks: [],
      raw: raw(),
    }
    if (results) out.tasks = results.map(taskReport)
    else if (Array.isArray(v.tasks)) {
      out.tasks = v.tasks.map((x) => {
        const status = isObject(x) ? str(x.status) : ''
        return { status, markdown: '', execution: '', raw: writeJSON(x) }
      })
    }
    return out
  }
  if (results && results.length && results.every((r) => isObject(r) && typeof r.status === 'string')) {
    return {
      batchId: '',
      status: str(v.status) || str(result?.status),
      truncated: result?.truncated === true || v.truncated === true,
      note: '',
      tasks: results.map(taskReport),
      raw: raw(),
    }
  }
  if (isReport(v)) return { batchId: '', status: '', truncated: false, note: '', tasks: [taskReport(v)], raw: raw() }
  return null
}

/** Removes codemode's "Script completed / Wall time / Output:" header. */
export function scriptOutput(text: string): string {
  const m = /^Script (?:completed|failed)\nWall time [0-9.]+ seconds\nOutput:\n?/.exec(text)
  return m ? text.slice(m[0].length) : text
}

/**
 * findWorkerResults finds worker() results in a script's output, in order:
 * JSON values starting a line (or a "==> text N/M <==" item) and objects
 * whose first key is batchId, status, results or result. Very large
 * outputs are not scanned.
 */
export function findWorkerResults(output: string): { results: WorkerBatchResult[]; skipped: boolean } {
  if (output.length > MAX_SCAN) return { results: [], skipped: true }
  const starts = new Set<number>()
  for (const m of output.matchAll(/(?:^|\n)[ \t]*[[{]/g)) starts.add(m.index + m[0].length - 1)
  for (const m of output.matchAll(/\{\s*"(?:batchId|status|results|result)"\s*:/g)) starts.add(m.index)
  const ordered = [...starts].sort((a, b) => a - b).slice(0, MAX_CANDIDATES)
  const results: WorkerBatchResult[] = []
  let end = 0
  for (const at of ordered) {
    if (at < end) continue
    const first = parseAt(output, at)
    if (!first) continue
    const batch = asBatch(first.value)
    if (!batch) continue
    results.push(batch)
    end = first.end
  }
  return { results, skipped: false }
}

/**
 * pairResults gives each call its result: a continue or cancel call the
 * result with its batchId; the others in order, but only when exactly as
 * many results as calls are left (else they are listed apart).
 */
export function pairResults(calls: CodemodeWorkerCall[], results: WorkerBatchResult[]): WorkerBatchResult[] {
  const used = new Set<number>()
  for (const c of calls) {
    if (!c.batchId) continue
    const i = results.findIndex((r, j) => !used.has(j) && r.batchId === c.batchId)
    if (i >= 0) {
      c.result = results[i]
      used.add(i)
    }
  }
  const waiting = calls.filter((c) => !c.result)
  const left = results.filter((_, j) => !used.has(j))
  if (waiting.length && waiting.length === left.length) {
    waiting.forEach((c, i) => (c.result = left[i]))
    return []
  }
  return left
}
