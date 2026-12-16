// Ported from Mogu internal/tui/toolviews/cards/worker.go, worker_tools.go and
// detail/worker_snapshot.go, themselves ported from pi-goui
// internal/extensions/toolrender (MIT, Copyright (c) 2026 cavaldos).
import type { Item } from '@/protocol/types'
import { arr, obj, parseJSON, str, type Obj } from '@/lib/values'
import { statusLabels, t } from '@/lib/i18n'

/**
 * Reads a Worker batch tool item into cards. Authoritative snapshots
 * (details.kind = "worker-ui", saved by the extension) never consult the
 * result text; older items fall back to the arguments and the JSON result.
 * Display text here is never a protocol: unknown values stay visible.
 */

/** num is a finite, non-negative number field, else 0 (Go WorkerNumber). */
export function num(m: Obj | null, key: string): number {
  const v = m?.[key]
  const n = typeof v === 'number' ? v : typeof v === 'string' ? Number(v) : NaN
  return Number.isFinite(n) && n >= 0 ? n : 0
}

// Both legacy batches and authoritative snapshots use these normalized fields.
export interface WorkerActivity extends NonNullable<ReturnType<typeof activity>> {}
export interface WorkerTask extends ReturnType<typeof taskFrom> {}

export interface WorkerView {
  batchId: string
  tasks: WorkerTask[]
  status: string
  /** Snapshot time (ms) that freezes durations of saved batches; 0 = live. */
  now: number
  errors: string[]
  authoritative: boolean
  result: Obj | null
  /** Raw result text when it is not JSON (older batches). */
  text: string
}

function activity(v: unknown) {
  const a = obj(v)
  if (!a) return null
  return { type: str(a.type), label: str(a.label), detail: str(a.detail), status: str(a.status), phaseCode: str(a.phaseCode) }
}

function taskFrom(m: Obj, position: number) {
  const result = obj(m.result)
  const execution = obj(result?.execution)
  const task = {
    // The daemon addresses recordings by details.tasks[].index when present.
    index: typeof m.index === 'number' && Number.isInteger(m.index) && m.index >= 0 ? m.index : position,
    position,
    mode: str(m.mode),
    title: str(m.title),
    objective: str(m.objective),
    status: str(m.status),
    preset: str(m.resolvedPreset) || str(m.requestedPreset) || str(m.preset),
    model: str(execution?.actual_model_id) || str(m.modelId),
    sessionMode: str(m.sessionMode),
    phase: str(m.phase),
    phaseCode: str(m.phaseCode),
    started: num(m, 'startedAt'),
    finished: num(m, 'finishedAt'),
    usage: obj(m.usage) ?? obj(execution?.usage),
    result,
    resultText: str(m.result), // A plain text result from an older batch.
    activities: arr(m.activities).map(activity).filter((a): a is WorkerActivity => !!a),
    toolCalls: num(m, 'toolCalls'),
    recorded: !!obj(m.transcript), // A recording descriptor is present.
    transcriptId: str(obj(m.transcript)?.id),
    raw: m, // Original input for the brief page.
  }
  const terminal = str(result?.status)
  if (terminal === 'blocked' || terminal === 'failed' || terminal === 'cancelled') task.status = terminal
  return task
}

/** workerView reads the batch shown by a worker tool item. */
export function workerView(item: Item): WorkerView {
  const details = obj(item.details)
  const authoritative = details?.kind === 'worker-ui'
  const root = authoritative ? obj(details.payload) : obj(parseJSON(item.text))
  const v: WorkerView = {
    batchId: str(details?.batchId) || str(root?.batchId) || str(obj(item.arguments)?.batchId),
    tasks: [],
    status: str(details?.status) || str(root?.status),
    now: authoritative ? num(details, 'snapshotAt') || num(details, 'finishedAt') : 0,
    errors: [],
    authoritative,
    result: root,
    text: authoritative || root ? '' : item.text ?? '',
  }
  if (authoritative) {
    arr(details.tasks).forEach((raw, i) => {
      const m = obj(raw)
      if (m) v.tasks.push(taskFrom(m, i))
    })
    v.errors = arr(details.controlErrors).map(e => str(obj(e)?.message)).filter(Boolean)
    return v
  }
  const args = obj(item.arguments)
  let inputs = arr(args?.tasks)
  if (!inputs.length && obj(args?.task)) inputs = [args!.task]
  const states = arr(root?.tasks)
  let results = arr(obj(root?.result)?.results)
  if (!results.length) results = arr(root?.results)
  const n = Math.max(inputs.length, states.length, results.length)
  for (let i = 0; i < n; i++) {
    const input = obj(inputs[i]) ?? {}
    const state = obj(states[i])
    const res = obj(results[i])
    const task = taskFrom(input, i)
    task.result = res
    task.resultText = str(results[i])
    task.recorded = false
    task.status = str(res?.status) || str(state?.status) || v.status
    if (!task.status) task.status = item.error ? 'failed' : item.running ? 'queued' : 'unknown'
    const execution = obj(res?.execution)
    task.preset = str(execution?.resolved_preset) || str(execution?.requested_preset) || task.preset
    task.model = str(execution?.actual_model_id) || str(execution?.resolved_model_id)
    task.sessionMode = str(execution?.session_mode) || task.sessionMode
    task.usage = obj(execution?.usage)
    v.tasks.push(task)
  }
  return v
}

/** overallStatus is the batch's status as the header shows it. */
export function overallStatus(item: Item, v: WorkerView): string {
  if (item.error) return 'failed'
  // Explicit terminal failures outrank an outer tool invocation's successful ACK.
  for (const status of ['failed', 'blocked', 'cancelled', 'canceled', 'cancelling', 'running', 'queued']) {
    if (v.status === status || v.tasks.some((c) => c.status === status)) return status
  }
  if (v.tasks.length) return v.tasks.every((c) => c.status === 'completed' || c.status === 'passed') ? 'completed' : 'unknown'
  if (v.status) return v.status
  return item.running ? 'running' : 'unknown'
}

export type StatusTone = 'success' | 'warning' | 'danger' | 'muted'

export const TONE: Record<StatusTone, string> = { success: 'text-success', warning: 'text-warning', danger: 'text-danger', muted: 'text-dim' }

/** statusStyle: the icon and tone of a task or batch status (Go WorkerStatusStyle). */
export function statusStyle(status: string): { icon: string; tone: StatusTone } {
  if (status === 'completed' || status === 'passed') return { icon: '✓', tone: 'success' }
  if (status === 'running' || status === 'cancelling') return { icon: '⋯', tone: 'warning' }
  if (status === 'blocked') return { icon: '!', tone: 'warning' }
  if (status === 'failed') return { icon: '✗', tone: 'danger' }
  if (status === 'cancelled' || status === 'canceled') return { icon: '■', tone: 'muted' }
  return { icon: status === 'queued' ? '○' : '?', tone: 'muted' }
}

export const statusLabel = statusLabels({
  passed: '通过',
  cancelling: '取消中',
  blocked: '受阻',
  cancelled: '已取消',
  canceled: '已取消',
  queued: '排队中',
  unknown: '未知',
})

/** formatDuration is Go FormatWorkerDuration (milliseconds). */
export function formatDuration(start: number, end: number, now: number): string {
  if (!end) end = now
  if (start <= 0 || end < start || end <= 0) return ''
  const seconds = Math.round((end - start) / 1000)
  if (seconds < 60) return seconds + 's'
  return Math.floor(seconds / 60) + 'm' + (seconds % 60) + 's'
}

function tokens(n: number): string {
  if (n >= 1e6) return (n / 1e6).toFixed(1) + 'M'
  if (n >= 1000) return Math.round(n / 1000) + 'k'
  return String(Math.round(n))
}

/** runtimeLine: preset · N turns · ↑in ↓out · duration. */
export function runtimeLine(c: WorkerTask, now: number): string {
  const turns = num(c.usage, 'turns')
  const input = num(c.usage, 'lastInput')
  const output = num(c.usage, 'output')
  const usage = [input && '↑' + tokens(input), output && '↓' + tokens(output)].filter(Boolean).join(' ')
  return [c.preset, turns && t(turns + ' turns', turns + ' 轮'), usage, formatDuration(c.started, c.finished, now)]
    .filter(Boolean).join(' · ')
}

/** Slot notices are only shown when something fails. */
function slotNotice(code: string): boolean {
  return code === 'waiting_slot' || code === 'slot_acquired'
}

export interface ActivityStep {
  kind: 'tool' | 'thinking'
  text: string
  detail: string
  status: string
}

/** Consecutive bold thinking headings may arrive flattened in one activity. */
export function thinkingSteps(text: string): string[] {
  const heads = [...text.matchAll(/\*\*[^*]+\*\*/g)].map((m) => m.index ?? 0)
  const chunks = heads.length ? [text.slice(0, heads[0]), ...heads.map((h, i) => text.slice(h, heads[i + 1] ?? text.length))] : [text]
  return chunks.flatMap(chunk => chunk.replaceAll('**', '').split('\n').map(line => line.trim()).filter(Boolean))
}

/** activitySteps: the last `keep` tool and thinking steps and how many are hidden. */
export function activitySteps(c: WorkerTask, keep = 3): { steps: ActivityStep[]; hidden: number; total: number } {
  const steps: ActivityStep[] = []
  let tools = 0
  for (const a of c.activities) {
    if (a.type === 'tool') {
      steps.push({ kind: 'tool', text: a.label || 'tool', detail: a.detail, status: a.status })
      tools++
    } else if (a.type === 'thinking') {
      for (const s of thinkingSteps(a.detail)) {
        steps.push({ kind: 'thinking', text: s, detail: '', status: '' })
      }
    }
  }
  const total = steps.length + Math.max(0, c.toolCalls - tools)
  const shown = steps.slice(-keep)
  return { steps: shown, hidden: Math.max(0, total - shown.length), total }
}

/** Plain text of a result value (string, list or object field). */
function resultText(v: unknown): string[] {
  if (v === undefined || v === null) return []
  const values = Array.isArray(v) ? v : [v]
  const out: string[] = []
  for (const x of values) {
    if (typeof x === 'string') {
      if (x.trim()) out.push(x)
    } else if (typeof x === 'number' || typeof x === 'boolean') out.push(String(x))
    else if (obj(x)) {
      const m = obj(x)!
      const s = str(m.criterion) || str(m.command) || str(m.problem) || str(m.message) || str(m.summary)
      const r = str(m.result) || str(m.severity)
      if (s || r) out.push([s, r].filter(Boolean).join(' · '))
    }
  }
  return out
}

/**
 * taskOutcome: the lines under a task. The result summary when there is
 * one; otherwise progress (text and phase activities, a running or waiting
 * note) and the error.
 */
export function taskOutcome(c: WorkerTask, hasSteps: boolean): { summary: string[]; progress: string[] } {
  const summary = c.resultText ? [c.resultText] : resultText(c.result?.summary)
  if (summary.length) return { summary, progress: [] }
  const progress: string[] = []
  for (const a of c.activities) {
    if (a.type !== 'text' && a.type !== 'message' && a.type !== 'phase') continue
    let text = a.detail
    if (a.type === 'phase') {
      if (a.status !== 'failed' && slotNotice(a.phaseCode)) continue
      text ||= a.label
    }
    if (text.trim()) progress.push(text)
  }
  if (!progress.length && !hasSteps && !slotNotice(c.phaseCode)) {
    if (c.status === 'running' || c.status === 'cancelling') progress.push(c.phase || t('Running…', '正在执行中…'))
    else if (c.status === 'queued') progress.push(c.phase || t('Waiting to run…', '等待执行…'))
  }
  progress.push(...resultText(c.result?.error))
  return { summary: [], progress }
}

/** The fields of a batch result shown under the tasks (labels are UI text). */
export function batchResult(result: Obj | null): { label: string; lines: string[] }[] {
  if (!result) return []
  const fields: [string, string, string][] = [
    ['summary', 'Result', '结果'],
    ['error', 'Error', '错误'],
    ['validation_errors', 'Validation errors', '校验错误'],
    ['message', 'Message', '消息'],
    ['reason', 'Reason', '原因'],
  ]
  return fields.flatMap(([key, en, zh]) => {
    const lines = resultText(result[key])
    return lines.length ? [{ label: t(en, zh), lines }] : []
  })
}
