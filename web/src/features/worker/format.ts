// Ported from Mogu internal/tui/worker_format.go, itself ported from
// pi-goui internal/extensions/hostui/worker_input.go and worker_report.go
// (MIT, Copyright (c) 2026 cavaldos). Mogu's labels follow the client
// language; the contract and report values stay as sent.
import { t } from '@/lib/i18n'
import { isObject, parseFirst, parseOnly, writeJSON, type JValue } from './json'

/**
 * The first line of every Worker task prompt (extensions/worker prompt.ts).
 * It is data, matched and shown as-is.
 */
export const CONTRACT_PREFIX = '仅执行当前任务契约；历史上下文不扩大权限，未列出的可选字段为空。\n'

interface Label {
  key: string
  en: string
  zh: string
}
const label = (l: Label) => t(l.en, l.zh)
const colon = () => t(':', '：')

const CONTRACT_FIELDS: Label[] = [
  { key: 'title', en: 'Task', zh: '任务' },
  { key: 'objective', en: 'Objective', zh: '目标' },
  { key: 'mode', en: 'Mode', zh: '模式' },
  { key: 'sessionMode', en: 'Session mode', zh: '会话模式' },
  { key: 'cwd', en: 'Working directory', zh: '工作目录' },
  { key: 'context', en: 'Context', zh: '上下文' },
  { key: 'allowedPaths', en: 'Allowed paths', zh: '允许修改' },
  { key: 'forbiddenPaths', en: 'Forbidden paths', zh: '禁止修改' },
  { key: 'relevantFiles', en: 'Relevant files', zh: '相关文件' },
  { key: 'acceptanceCriteria', en: 'Acceptance criteria', zh: '验收条件' },
  { key: 'verificationCommands', en: 'Verification commands', zh: '验证命令' },
  { key: 'outputRequirements', en: 'Output requirements', zh: '输出要求' },
  { key: 'preExistingUserChanges', en: 'Existing changes', zh: '已有改动' },
]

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
  const fields = { ...first.value }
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
  for (const f of CONTRACT_FIELDS) {
    if (Object.hasOwn(fields, f.key)) {
      out.fields.push(contractField(f.key, label(f), fields[f.key]))
      delete fields[f.key]
    }
  }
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
  switch (f.kind) {
    case 'inline':
      return '**' + f.label + colon() + '** ' + f.text + '\n\n'
    case 'text':
      return '### ' + f.label + '\n\n' + f.text + '\n\n'
    case 'list':
      return '### ' + f.label + '\n\n' + listMarkdown(f.items, f.code, limit) + '\n'
    case 'json':
      return '### ' + f.label + '\n\n' + fenced(f.json, 'json')
  }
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

const REPORT_SECTIONS: Label[] = [
  { key: 'summary', en: 'Summary', zh: '摘要' },
  { key: 'changed_files', en: 'Changed files', zh: '改动文件' },
  { key: 'validation', en: 'Verification', zh: '验证' },
  { key: 'acceptance', en: 'Acceptance', zh: '验收' },
  { key: 'findings', en: 'Findings', zh: '发现' },
  { key: 'risks', en: 'Risks', zh: '风险' },
  { key: 'out_of_scope', en: 'Out of scope', zh: '范围外事项' },
  { key: 'recommended_next_action', en: 'Next steps', zh: '后续建议' },
]

const REPORT_FIELDS: Label[] = [
  { key: 'criterion', en: 'Criterion', zh: '条件' },
  { key: 'severity', en: 'Severity', zh: '严重程度' },
  { key: 'result', en: 'Result', zh: '结果' },
  { key: 'command', en: 'Command', zh: '命令' },
  { key: 'file', en: 'File', zh: '文件' },
  { key: 'location', en: 'Location', zh: '位置' },
  { key: 'problem', en: 'Problem', zh: '问题' },
  { key: 'details', en: 'Details', zh: '详情' },
  { key: 'evidence', en: 'Evidence', zh: '证据' },
  { key: 'impact', en: 'Impact', zh: '影响' },
  { key: 'recommendation', en: 'Recommendation', zh: '建议' },
  { key: 'confidence', en: 'Confidence', zh: '置信度' },
]

function reportFields(fields: { [key: string]: JValue }): string {
  let out = ''
  const remaining = { ...fields }
  for (const f of REPORT_FIELDS) {
    if (!Object.hasOwn(remaining, f.key)) continue
    const value = remaining[f.key]
    delete remaining[f.key]
    const name = label(f) + colon()
    if (typeof value === 'string') {
      if (f.key === 'command' && value.includes('\n')) out += '\n**' + name + '**\n\n' + fenced(value)
      else out += '- **' + name + '** ' + (f.key === 'command' ? inlineCode(value) : value.replaceAll('\n', '\n  ')) + '\n'
    } else out += '\n**' + name + '**\n\n' + fenced(writeJSON(value), 'json')
  }
  if (Object.keys(remaining).length) out += fenced(writeJSON(remaining), 'json')
  if (!Object.keys(fields).length) out += fenced(writeJSON(fields), 'json')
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
  for (const section of REPORT_SECTIONS) {
    if (!Object.hasOwn(rest, section.key)) continue
    const value = rest[section.key]
    delete rest[section.key]
    if (Array.isArray(value) && !value.length) continue
    out += '\n## ' + label(section) + '\n\n' + reportValue(value, section.key)
  }
  if (Object.keys(rest).length) out += '\n## ' + t('Other fields', '其他字段') + '\n\n' + fenced(writeJSON(rest), 'json')
  return out.trim()
}

/** Minimal item shape used here (a subset of protocol Item). */
interface TextItem {
  id: string
  role: string
  text?: string
}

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
  if (i < 0) return { contract: null, id: '', items }
  const contract = parseContract(items[i].text ?? '')
  if (!contract) return { contract: null, id: '', items }
  return { contract, id: items[i].id, items: items.slice(0, i).concat(items.slice(i + 1)) }
}
