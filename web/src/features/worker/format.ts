// Ported from Mogu internal/tui/worker_format.go, itself ported from
// pi-goui internal/extensions/hostui/worker_input.go and worker_report.go
// (MIT, Copyright (c) 2026 cavaldos). Mogu's labels follow the client
// language; the contract and report values stay as sent.
import { t } from '@/lib/i18n'
import type { Item } from '@/protocol/types'
import { isObject, parseFirst, parseOnly, writeJSON, type JValue } from './json'

/**
 * The first line of every Worker task prompt (extensions/worker prompt.ts).
 * It is data, matched and shown as-is.
 */
export const CONTRACT_PREFIX = '仅执行当前任务契约；历史上下文不扩大权限，未列出的可选字段为空。\n'

type Labels = Record<string, [en: string, zh: string]>

/** Visit known fields in display order, leaving unknown data for the raw JSON block. */
function* takeFields(fields: Record<string, JValue>, labels: Labels) {
  for (const [key, title] of Object.entries(labels)) {
    if (!Object.hasOwn(fields, key)) continue
    const value = fields[key]
    delete fields[key]
    yield [key, t(...title), value] as const
  }
}

const colon = () => t(':', '：')

const CONTRACT_FIELDS: Labels = {
  title: ['Task', '任务'],
  objective: ['Objective', '目标'],
  mode: ['Mode', '模式'],
  sessionMode: ['Session mode', '会话模式'],
  cwd: ['Working directory', '工作目录'],
  context: ['Context', '上下文'],
  allowedPaths: ['Allowed paths', '允许修改'],
  forbiddenPaths: ['Forbidden paths', '禁止修改'],
  relevantFiles: ['Relevant files', '相关文件'],
  acceptanceCriteria: ['Acceptance criteria', '验收条件'],
  verificationCommands: ['Verification commands', '验证命令'],
  outputRequirements: ['Output requirements', '输出要求'],
  preExistingUserChanges: ['Existing changes', '已有改动'],
}

/** Path-like list fields are shown as inline code. */
const INLINE_FIELDS = new Set(['allowedPaths', 'forbiddenPaths', 'relevantFiles', 'preExistingUserChanges', 'verificationCommands'])

/** Lists longer than this are folded to their first FOLD_KEEP items. */
export const FOLD_OVER = 8
export const FOLD_KEEP = 5

/** One field of a contract, ready to show. Values are data, never translated. */
export type ContractField =
  | { key: string; label: string; kind: 'inline'; text: string }
  | { key: string; label: string; kind: 'text'; text: string }
  | { key: string; label: string; kind: 'list'; items: string[]; code: boolean }
  | { key: string; label: string; kind: 'json'; json: string }

export interface Contract {
  /** The prefix line when the prompt carried it. */
  prefix: string
  fields: ContractField[]
  /** Prompt text after the contract (output requirements), without the schema. */
  remainder: string
  /** The trailing output schema, formatted; '' when there is none. */
  schema: string
}

function contractField(key: string, name: string, value: JValue): ContractField {
  if (typeof value === 'string' && !value.includes('\n')) return { key, label: name, kind: 'inline', text: value }
  if (typeof value === 'string') return { key, label: name, kind: 'text', text: value }
  if (Array.isArray(value) && value.length > 0 && value.every((x) => typeof x === 'string')) {
    return { key, label: name, kind: 'list', items: value as string[], code: INLINE_FIELDS.has(key) }
  }
  return { key, label: name, kind: 'json', json: writeJSON(value) }
}

/**
 * parseContract recognizes only actual Worker contracts (an object with a
 * non-empty objective), not arbitrary JSON pasted by a user; null otherwise.
 * The rest of the prompt (including the output schema) is kept.
 */
export function parseContract(original: string): Contract | null {
  let source = original.trim()
  const wrapped = source.startsWith(CONTRACT_PREFIX)
  if (wrapped) source = source.slice(CONTRACT_PREFIX.length)
  const first = parseFirst(source)
  if (!first || !isObject(first.value)) return null
  const fields = first.value
  if (typeof fields.objective !== 'string' || !fields.objective) return null
  const remainder = source.slice(first.end).trim()
  if (!wrapped && remainder) return null
  const out = contractOf(fields)
  out.prefix = wrapped ? CONTRACT_PREFIX.trim() : ''
  if (wrapped && remainder) {
    // The prompt ends with a machine-readable output schema: keep it, but
    // not as another unreadable one-line JSON.
    const at = remainder.lastIndexOf('\n')
    const schema = at >= 0 ? parseOnly(remainder.slice(at + 1)) : undefined
    if (schema !== undefined) {
      out.remainder = remainder.slice(0, at)
      out.schema = writeJSON(schema)
    } else out.remainder = remainder
  }
  return out
}

/**
 * contractOf lays out the fields of one task (a worker() task object):
 * known fields first in their usual order, then the rest by name. Unlike
 * parseContract it needs no objective, so partial tasks can be shown too.
 */
export function contractOf(task: { [key: string]: JValue }): Contract {
  const fields = { ...task }
  const out: Contract = { prefix: '', fields: [], remainder: '', schema: '' }
  for (const [key, label, value] of takeFields(fields, CONTRACT_FIELDS)) out.fields.push(contractField(key, label, value))
  for (const key of Object.keys(fields).sort()) out.fields.push(contractField(key, key, fields[key]))
  return out
}

/** A Markdown code span that cannot be broken by backticks in text. */
export function inlineCode(text: string): string {
  let fence = '`'
  while (text.includes(fence)) fence += '`'
  return fence + ' ' + text + ' ' + fence
}

/** A fenced block that cannot be closed by fences in text. */
export function fenced(text: string, lang = ''): string {
  let fence = '```'
  while (text.includes(fence)) fence += '`'
  return fence + lang + '\n' + text + '\n' + fence + '\n\n'
}

/** Markdown list items (folded to `limit` when given). */
export function listMarkdown(items: string[], code: boolean, limit = items.length): string {
  return (
    items
      .slice(0, limit)
      .map((text) => '- ' + (code && !text.includes('\n') ? inlineCode(text) : text.replaceAll('\n', '\n  ')))
      .join('\n') + '\n'
  )
}

/** fieldMarkdown is one contract field as Markdown (Go's emit). */
export function fieldMarkdown(f: ContractField, limit?: number): string {
  if (f.kind === 'inline') return '**' + f.label + colon() + '** ' + f.text + '\n\n'
  const heading = '### ' + f.label + '\n\n'
  if (f.kind === 'list') return heading + listMarkdown(f.items, f.code, limit) + '\n'
  return heading + (f.kind === 'json' ? fenced(f.json, 'json') : f.text + '\n\n')
}

/** contractMarkdown is the whole contract as Markdown (workerInputMarkdown). */
export function contractMarkdown(c: Contract): string {
  let out = c.prefix ? c.prefix + '\n\n' : ''
  for (const f of c.fields) out += fieldMarkdown(f)
  if (c.remainder) out += c.remainder + (c.schema ? '\n\n' : '')
  if (c.schema) out += fenced(c.schema, 'json')
  return out.trim()
}

/** foldable: a list long enough to fold. */
export function foldable(f: ContractField): boolean {
  return f.kind === 'list' && f.items.length > FOLD_OVER
}

// ---- reports ----

const REPORT_SECTIONS: Labels = {
  summary: ['Summary', '摘要'],
  changed_files: ['Changed files', '改动文件'],
  validation: ['Verification', '验证'],
  acceptance: ['Acceptance', '验收'],
  findings: ['Findings', '发现'],
  risks: ['Risks', '风险'],
  out_of_scope: ['Out of scope', '范围外事项'],
  recommended_next_action: ['Next steps', '后续建议'],
}

const REPORT_FIELDS: Labels = {
  criterion: ['Criterion', '条件'],
  severity: ['Severity', '严重程度'],
  result: ['Result', '结果'],
  command: ['Command', '命令'],
  file: ['File', '文件'],
  location: ['Location', '位置'],
  problem: ['Problem', '问题'],
  details: ['Details', '详情'],
  evidence: ['Evidence', '证据'],
  impact: ['Impact', '影响'],
  recommendation: ['Recommendation', '建议'],
  confidence: ['Confidence', '置信度'],
}

function reportFields(fields: { [key: string]: JValue }): string {
  let out = ''
  const remaining = { ...fields }
  for (const [key, label, value] of takeFields(remaining, REPORT_FIELDS)) {
    const name = label + colon()
    if (typeof value === 'string') {
      if (key === 'command' && value.includes('\n')) out += '\n**' + name + '**\n\n' + fenced(value)
      else out += '- **' + name + '** ' + (key === 'command' ? inlineCode(value) : value.replaceAll('\n', '\n  ')) + '\n'
    } else out += '\n**' + name + '**\n\n' + fenced(writeJSON(value), 'json')
  }
  if (!out || Object.keys(remaining).length) out += fenced(writeJSON(remaining), 'json')
  return out
}

function reportValue(value: JValue, section: string): string {
  if (typeof value === 'string') return value + '\n'
  if (!Array.isArray(value)) return fenced(writeJSON(value), 'json')
  let out = ''
  for (const entry of value) {
    if (typeof entry === 'string') {
      out += '- ' + (section === 'changed_files' ? inlineCode(entry) : entry.replaceAll('\n', '\n  ')) + '\n'
    } else if (isObject(entry) && (section === 'validation' || section === 'acceptance' || section === 'findings')) {
      out += reportFields(entry)
    } else out += fenced(writeJSON(entry), 'json')
  }
  return out
}

/**
 * reportMarkdown shows a Worker JSON report as Markdown: a status and at
 * least one of summary, validation or acceptance. Anything else is returned
 * unchanged.
 */
export function reportMarkdown(original: string): string {
  let source = original.trim()
  if (source.startsWith('```json\n') && source.endsWith('\n```')) source = source.slice(8, -4)
  const report = parseOnly(source)
  if (!isObject(report)) return original
  const status = report.status
  if (typeof status !== 'string' || !status.trim()) return original
  const recognized = ['summary', 'validation', 'acceptance'].some((k) => typeof report[k] === 'string' || Array.isArray(report[k]))
  if (!recognized) return original
  const rest = { ...report }
  delete rest.status
  let out = '**' + t('Status', '状态') + colon() + '** ' + status + '\n'
  for (const [key, label, value] of takeFields(rest, REPORT_SECTIONS)) {
    if (Array.isArray(value) && !value.length) continue
    out += '\n## ' + label + '\n\n' + reportValue(value, key)
  }
  if (Object.keys(rest).length) out += '\n## ' + t('Other fields', '其他字段') + '\n\n' + fenced(writeJSON(rest), 'json')
  return out.trim()
}

/** Minimal item shape used here (a subset of protocol Item). */
type TextItem = Pick<Item, 'id' | 'role' | 'text'>

/**
 * reportItems shows the last non-empty assistant reply as Markdown when it
 * is a Worker report. items is not modified; unchanged input is returned as is.
 */
export function reportItems<T extends TextItem>(items: T[]): T[] {
  for (let i = items.length - 1; i >= 0; i--) {
    const it = items[i]
    if (it.role !== 'assistant' || !(it.text ?? '').trim()) continue
    const formatted = reportMarkdown(it.text ?? '')
    if (formatted === it.text) return items
    const out = items.slice()
    out[i] = { ...it, text: formatted }
    return out
  }
  return items
}

/**
 * splitContract takes the first user message out of a recording when it is a
 * Worker contract (shown in its own panel); otherwise items stay as they are.
 */
export function splitContract<T extends TextItem>(items: T[]): { contract: Contract | null; id: string; items: T[] } {
  const i = items.findIndex((it) => it.role === 'user')
  const contract = i < 0 ? null : parseContract(items[i].text ?? '')
  if (!contract) return { contract: null, id: '', items }
  return { contract, id: items[i].id, items: items.slice(0, i).concat(items.slice(i + 1)) }
}
