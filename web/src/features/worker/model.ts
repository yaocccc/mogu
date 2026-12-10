// Ported from Mogu internal/tui/toolviews/cards/worker.go, worker_tools.go and
// detail/worker_snapshot.go, themselves ported from pi-goui
// internal/extensions/toolrender (MIT, Copyright (c) 2026 cavaldos).
import type { Item } from '@/protocol/types'
import { t } from '@/lib/i18n'

/**
 * Reads a Worker batch tool item into cards. Authoritative snapshots
 * (details.kind = "worker-ui", saved by the extension) never consult the
 * result text; older items fall back to the arguments and the JSON result.
 * Display text here is never a protocol: unknown values stay visible.
 */

type Obj = Record<string, unknown>

function obj(v: unknown): Obj | null {
  return typeof v === 'object' && v !== null && !Array.isArray(v) ? (v as Obj) : null
}
function arr(v: unknown): unknown[] {
  return Array.isArray(v) ? v : []
}
function str(m: Obj | null, ...keys: string[]): string {
  for (const k of keys) {
    const v = m?.[k]
    if (typeof v === 'string' && v) return v
  }
  return ''
}
/** num is a finite, non-negative number field, else 0 (Go WorkerNumber). */
export function num(m: Obj | null, key: string): number {
  const v = m?.[key]
  const n = typeof v === 'number' ? v : typeof v === 'string' ? Number(v) : NaN
  return Number.isFinite(n) && n >= 0 ? n : 0
}
function first(...values: string[]): string {
  return values.find((s) => s) ?? ''
}
function parse(text: string | undefined): Obj | null {
  try {
    return obj(JSON.parse(text ?? ''))
  } catch {
    return null
  }
}

export interface WorkerActivity {
  type: string
  label: string
  detail: string
  status: string
  phaseCode: string
}

export interface WorkerTask {
  /** details.tasks[].index (the daemon addresses recordings by it), else the position. */
  index: number
  position: number
  mode: string
  title: string
  objective: string
  status: string
  preset: string
  model: string
  sessionMode: string
  phase: string
  phaseCode: string
  started: number
  finished: number
  usage: Obj | null
  result: Obj | null
  /** A result that is plain text (older batches). */
  resultText: string
  activities: WorkerActivity[]
  toolCalls: number
  /** The task has a recording descriptor (details.tasks[].transcript). */
  recorded: boolean
  /** The raw task input (for the brief page). */
  raw: Obj
}

export interface WorkerView {
  tasks: WorkerTask[]
  status: string
  batch: string
  /** Snapshot time (ms) that freezes durations of saved batches; 0 = live. */
  now: number
  errors: string[]
  authoritative: boolean
  result: Obj | null
  /** Raw result text when it is not JSON (older batches). */
  text: string
}

function activity(v: unknown): WorkerActivity | null {
  const a = obj(v)
  if (!a) return null
  return { type: str(a, 'type'), label: str(a, 'label'), detail: str(a, 'detail'), status: str(a, 'status'), phaseCode: str(a, 'phaseCode') }
}

function taskFrom(m: Obj, position: number): WorkerTask {
  const result = obj(m.result)
  const execution = obj(result?.execution)
  const task: WorkerTask = {
    index: typeof m.index === 'number' && Number.isInteger(m.index) && m.index >= 0 ? m.index : position,
    position,
    mode: str(m, 'mode'),
    title: str(m, 'title'),
    objective: str(m, 'objective'),
    status: str(m, 'status'),
    preset: str(m, 'resolvedPreset', 'requestedPreset', 'preset'),
    model: first(str(execution, 'actual_model_id'), str(m, 'modelId')),
    sessionMode: str(m, 'sessionMode'),
    phase: str(m, 'phase'),
    phaseCode: str(m, 'phaseCode'),
    started: num(m, 'startedAt'),
    finished: num(m, 'finishedAt'),
    usage: obj(m.usage) ?? obj(execution?.usage),
    result,
    resultText: typeof m.result === 'string' ? m.result : '',
    activities: arr(m.activities).map(activity).filter((a): a is WorkerActivity => !!a),
    toolCalls: num(m, 'toolCalls'),
    recorded: !!obj(m.transcript),
    raw: m,
  }
  const terminal = str(result, 'status')
  if (terminal === 'blocked' || terminal === 'failed' || terminal === 'cancelled') task.status = terminal
  return task
}

/** workerView reads the batch shown by a worker tool item. */
export function workerView(item: Item): WorkerView {
  const args = obj(item.arguments)
  const details = obj(item.details)
  const v: WorkerView = {
    tasks: [],
    status: str(details, 'status'),
    batch: first(str(details, 'batchId'), str(args, 'batchId')),
    now: 0,
    errors: [],
    authoritative: str(details, 'kind') === 'worker-ui',
    result: null,
    text: '',
  }
  if (v.authoritative) {
    v.result = obj(details?.payload)
    v.status = first(v.status, str(v.result, 'status'))
    v.now = num(details, 'snapshotAt') || num(details, 'finishedAt')
    arr(details?.tasks).forEach((raw, i) => {
      const m = obj(raw)
      if (m) v.tasks.push(taskFrom(m, i))
    })
    for (const e of arr(details?.controlErrors)) {
      const s = str(obj(e), 'message')
      if (s) v.errors.push(s)
    }
    return v
  }
  const root = parse(item.text)
  v.result = root
  v.status = first(v.status, str(root, 'status'))
  v.batch = first(v.batch, str(root, 'batchId'))
  if (!root) v.text = item.text ?? ''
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
    task.resultText = typeof results[i] === 'string' ? (results[i] as string) : ''
    task.recorded = false
    task.status = first(str(res, 'status'), str(state, 'status'), v.status)
    if (!task.status) task.status = item.error ? 'failed' : item.running ? 'queued' : 'unknown'
    const execution = obj(res?.execution)
    task.preset = first(str(execution, 'resolved_preset', 'requested_preset'), task.preset)
    task.model = str(execution, 'actual_model_id', 'resolved_model_id')
    task.sessionMode = first(str(execution, 'session_mode'), task.sessionMode)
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

/** statusStyle: the icon and tone of a task or batch status (Go WorkerStatusStyle). */
export function statusStyle(status: string): { icon: string; tone: StatusTone } {
  switch (status) {
    case 'completed':
    case 'passed':
      return { icon: '✓', tone: 'success' }
    case 'running':
    case 'cancelling':
      return { icon: '⋯', tone: 'warning' }
    case 'blocked':
      return { icon: '!', tone: 'warning' }
    case 'failed':
      return { icon: '✗', tone: 'danger' }
    case 'cancelled':
    case 'canceled':
      return { icon: '■', tone: 'muted' }
    case 'queued':
      return { icon: '○', tone: 'muted' }
    default:
      return { icon: '?', tone: 'muted' }
  }
}

const STATUS_ZH: Record<string, string> = {
  completed: '完成',
  passed: '通过',
  running: '运行中',
  cancelling: '取消中',
  blocked: '受阻',
  failed: '失败',
  cancelled: '已取消',
  canceled: '已取消',
  queued: '排队中',
  unknown: '未知',
  pending: '待处理',
  in_progress: '进行中',
  waiting: '等待中',
  returned: '已返回',
}

/** statusLabel translates known status values; others are shown as sent. */
export function statusLabel(status: string): string {
  return t(status, STATUS_ZH[status] ?? status)
}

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
  const parts: string[] = []
  if (c.preset) parts.push(c.preset)
  const turns = num(c.usage, 'turns')
  if (turns > 0) parts.push(t(turns + ' turns', turns + ' 轮'))
  const usage: string[] = []
  const input = num(c.usage, 'lastInput')
  const output = num(c.usage, 'output')
  if (input > 0) usage.push('↑' + tokens(input))
  if (output > 0) usage.push('↓' + tokens(output))
  if (usage.length) parts.push(usage.join(' '))
  const d = formatDuration(c.started, c.finished, now)
  if (d) parts.push(d)
  return parts.join(' · ')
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
  const out: string[] = []
  for (const chunk of chunks) {
    for (const line of chunk.replaceAll('**', '').split('\n')) {
      const s = line.trim()
      if (s) out.push(s)
    }
  }
  return out
}

/** activitySteps: the last `keep` tool and thinking steps and how many are hidden. */
export function activitySteps(c: WorkerTask, keep = 3): { steps: ActivityStep[]; hidden: number; total: number } {
  const steps: ActivityStep[] = []
  let tools = 0
  let thoughts = 0
  for (const a of c.activities) {
    if (a.type === 'tool') {
      steps.push({ kind: 'tool', text: a.label || 'tool', detail: a.detail, status: a.status })
      tools++
    } else if (a.type === 'thinking') {
      for (const s of thinkingSteps(a.detail)) {
        steps.push({ kind: 'thinking', text: s, detail: '', status: '' })
        thoughts++
      }
    }
  }
  const total = Math.max(c.toolCalls, tools) + thoughts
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
      const s = first(str(m, 'criterion'), str(m, 'command'), str(m, 'problem'), str(m, 'message'), str(m, 'summary'))
      const r = str(m, 'result', 'severity')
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
      text = first(text, a.label)
    }
    if (text.trim()) progress.push(text)
  }
  if (!progress.length && !hasSteps && !slotNotice(c.phaseCode)) {
    if (c.status === 'running' || c.status === 'cancelling') progress.push(first(c.phase, t('Running…', '正在执行中…')))
    else if (c.status === 'queued') progress.push(first(c.phase, t('Waiting to run…', '等待执行…')))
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
  const out: { label: string; lines: string[] }[] = []
  for (const [key, en, zh] of fields) {
    const lines = resultText(result[key])
    if (lines.length) out.push({ label: t(en, zh), lines })
  }
  return out
}
