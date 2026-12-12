// The details pages of ask_question, update_plan, the web tools and
// obs_recall. Ported from Mogu internal/tui/toolviews/detail, itself ported
// from pi-goui internal/extensions/toolrender/detail (MIT, Copyright (c) 2026
// cavaldos). Labels follow the UI language; values are shown as sent, and
// fields a page does not know are kept and shown as data, never dropped.
import type { Item } from '@/protocol/types'
import { t } from '@/lib/i18n'
import { toolPreview } from '@/lib/format'

export type Tone = 'text' | 'muted' | 'accent' | 'success' | 'warning' | 'danger'

/** One row of a details page. Every text is plain text. */
export type Section =
  | { kind: 'heading'; text: string }
  | { kind: 'line'; text: string; tone: Tone }
  | { kind: 'option'; marker: string; text: string; tone: Tone }
  | { kind: 'value'; text: string }
  | { kind: 'output'; text: string }
  | { kind: 'rule' }

type Obj = Record<string, unknown>

function obj(v: unknown): Obj | null {
  return typeof v === 'object' && v !== null && !Array.isArray(v) ? (v as Obj) : null
}
function copy(v: unknown): Obj {
  return { ...(obj(v) ?? {}) }
}
function str(m: Obj | null, key: string): string {
  const v = m?.[key]
  return typeof v === 'string' ? v : ''
}
function same(a: unknown, b: unknown): boolean {
  return JSON.stringify(a) === JSON.stringify(b)
}

/** scalar shows a number, boolean or null as JSON and a string as itself. */
export function scalar(v: unknown): string {
  return typeof v === 'string' ? v : JSON.stringify(v) ?? String(v)
}

const STATUS_ZH: Record<string, string> = {
  completed: '完成',
  in_progress: '进行中',
  pending: '待处理',
  running: '运行中',
  waiting: '等待中',
  returned: '已返回',
  failed: '失败',
}
function statusLabel(s: string): string {
  return t(s, STATUS_ZH[s] ?? s)
}

/** A page under construction: Go's Renderer helpers. */
class Page {
  rows: Section[] = []
  heading(text: string) {
    this.rows.push({ kind: 'heading', text })
  }
  line(text: string, tone: Tone = 'text') {
    if (text !== '') this.rows.push({ kind: 'line', text, tone })
  }
  option(marker: string, text: string, tone: Tone) {
    this.rows.push({ kind: 'option', marker, text, tone })
  }
  rule() {
    this.rows.push({ kind: 'rule' })
  }
  /** value shows any JSON value: strings as text, the rest as formatted JSON. */
  value(v: unknown) {
    this.rows.push({ kind: 'value', text: typeof v === 'string' ? v : JSON.stringify(v, null, 2) ?? String(v) })
  }
  /** field shows m[key] under a heading and removes it from m. */
  field(m: Obj, key: string, label: string) {
    if (!Object.hasOwn(m, key)) return
    this.heading(label)
    this.value(m[key])
    delete m[key]
  }
  output(text: string | undefined) {
    if (text) this.rows.push({ kind: 'output', text })
  }
  /** rest shows fields nothing else showed (lossless). */
  rest(m: Obj, label = t('Other details', '其他详情')) {
    if (Object.keys(m).length) {
      this.heading(label)
      this.value(m)
    }
  }
}

// ---- ask_question ----

function strings(v: unknown): string[] {
  if (typeof v === 'string') return [v]
  return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []
}

function question(p: Page, value: unknown, index: number, answered: boolean) {
  const q0 = obj(value)
  if (!q0) {
    p.value(value)
    return
  }
  const q = { ...q0 }
  const label = str(q, 'label')
  let header = t('◦ Question', '◦ 问题')
  if (index >= 0) header += ' ' + (index + 1)
  if (label) {
    header += ' · ' + label
    delete q.label
  }
  if (index >= 0 || label) p.line(header, 'accent')
  if (typeof q.question === 'string') {
    p.line(q.question)
    delete q.question
  }
  if (typeof q.multiSelect === 'boolean') {
    p.line(q.multiSelect ? t('Multiple choices', '多选') : t('Single choice', '单选'), 'muted')
    delete q.multiSelect
  }
  const selected = strings(q.answer)
  const chosen = new Set(selected)
  const custom = new Set(strings(q.customAnswers))
  if (Array.isArray(q.options)) {
    for (const option of q.options) {
      if (typeof option !== 'string') {
        p.value(option)
        continue
      }
      if (answered && chosen.has(option) && !custom.has(option) && q.wasCustom !== true) {
        p.option('✓', option, 'success')
        chosen.delete(option)
      } else p.option('○', option, 'muted')
    }
    delete q.options
  }
  if (answered) {
    for (const text of selected) {
      if (chosen.has(text)) {
        p.option('✓', t('Custom · ', '自定义 · ') + text, 'success')
        chosen.delete(text)
      }
    }
  }
  if (Object.hasOwn(q, 'answer')) {
    if (q.answer === null) p.line(t('⋯ No answer recorded', '⋯ 没有记录答案'), 'muted')
    // Keep the source answer (also malformed or cancelled ones) as data.
    p.value({ answer: q.answer })
    delete q.answer
  } else if (answered) p.line(t('⋯ No answer recorded', '⋯ 没有记录答案'), 'muted')
  if (Object.keys(q).length) p.value(q)
}

function questionPair(p: Page, prompt: unknown, answer: unknown, index: number, active: boolean) {
  const a = obj(answer)
  if (!obj(prompt) && prompt != null) {
    p.heading(t('Prompt details', '提问详情'))
    p.value(prompt)
  }
  if (!a && answer != null) {
    p.heading(t('Answer details', '回答详情'))
    p.value(answer)
  }
  const q = copy(prompt)
  const conflicts: Obj = {}
  for (const [k, v] of Object.entries(a ?? {})) {
    if (Object.hasOwn(q, k) && !same(q[k], v)) conflicts[k] = q[k]
    q[k] = v
  }
  question(p, q, index, active && !!a)
  if (Object.keys(conflicts).length) {
    p.heading(t('Original prompt', '原始提问'))
    p.value(conflicts)
  }
}

export function askQuestion(item: Item): Section[] {
  const p = new Page()
  const args = copy(item.arguments)
  const details = copy(item.details)
  // "用户取消" is the extension's result text (data), matched as-is.
  const cancelled = details.cancelled === true || (item.text ?? '').trim().startsWith('用户取消')
  if (cancelled) p.line(t('■ Cancelled', '■ 已取消'), 'warning')
  else if ((item.running || !item.hasResult) && details.answer == null && details.questions == null) p.line(t('⋯ Waiting for answer', '⋯ 等待回答'), 'muted')
  let prompts = Array.isArray(args.questions) ? args.questions : null
  const answers = Array.isArray(details.questions) ? details.questions : null
  if (prompts || answers) {
    if (!prompts && args.question != null) prompts = [args]
    prompts ??= []
    p.heading(t('Questions', '问题'))
    if (answers) p.line(t('Answers', '回答'), 'muted')
    const n = Math.max(prompts.length, answers?.length ?? 0)
    for (let i = 0; i < n; i++) {
      if (i > 0) p.rule()
      questionPair(p, prompts[i], answers?.[i], i, !cancelled)
    }
    if (answers) delete details.questions
    if (Object.hasOwn(args, 'questions') && !Array.isArray(args.questions)) {
      p.heading(t('Prompt details', '提问详情'))
      p.value(args.questions)
    }
    delete details.cancelled
    p.rest(details)
  } else {
    p.heading(t('Question', '问题'))
    questionPair(p, args, Object.keys(details).length ? details : null, -1, !cancelled)
  }
  p.output(item.text)
  return p.rows
}

// ---- update_plan ----

export function updatePlan(item: Item): Section[] {
  const p = new Page()
  const args = copy(item.arguments)
  const details = copy(item.details)
  const recorded = Object.hasOwn(details, 'plan')
  const plan = recorded ? details.plan : args.steps
  p.heading(recorded ? t('Plan', '计划') : t('Plan preview · not recorded', '计划预览 · 未记录'))
  if (Array.isArray(plan)) {
    plan.forEach((value, i) => {
      const step = obj(value)
      if (!step) {
        p.value(value)
        return
      }
      const rest = { ...step }
      const status = str(step, 'status')
      const [marker, tone]: [string, Tone] =
        status === 'completed' ? ['✓', 'success'] : status === 'in_progress' ? ['●', 'warning'] : status === 'pending' ? ['○', 'muted'] : ['?', 'muted']
      p.line(marker + ' ' + (i + 1) + ' · ' + statusLabel(status), tone)
      if (typeof step.status === 'string') delete rest.status
      if (typeof step.goal === 'string') {
        p.line(step.goal)
        delete rest.goal
      }
      if (typeof step.id === 'string') {
        p.line('id · ' + step.id, 'muted')
        delete rest.id
      }
      if (Object.keys(rest).length) p.value(rest)
    })
    if (!plan.length) p.line(t('(empty plan)', '（空计划）'), 'muted')
  } else if (recorded || plan != null) p.value(plan)
  if (recorded) delete details.plan
  const params = { ...args }
  if (same(args.steps, plan)) delete params.steps
  if (Object.hasOwn(params, 'progress')) {
    p.heading(t('Progress evidence · submitted', '进展证据 · 已提交'))
    p.value(params.progress)
    delete params.progress
  }
  if (Object.keys(params).length) {
    p.heading(t('Parameters', '参数'))
    p.value(params)
  }
  p.rest(details)
  p.output(item.text)
  return p.rows
}

// ---- web tools ----

function webState(p: Page, item: Item, label: string) {
  let state = 'waiting'
  let tone: Tone = 'muted'
  if (item.running) {
    state = 'running'
    tone = 'warning'
  } else if (item.hasResult) state = 'returned' // partial failures do not imply success
  p.line(label + ' · ' + statusLabel(state), tone)
}

function meta(p: Page, m: Obj, key: string, label: string) {
  if (!Object.hasOwn(m, key)) return
  const v = m[key]
  if (typeof v === 'object' && v !== null) p.field(m, key, label)
  else {
    p.line(label + ': ' + scalar(v), 'muted')
    delete m[key]
  }
}

function truncation(p: Page, m: Obj) {
  if (typeof m.truncated === 'boolean') {
    if (m.truncated) p.line(t('Upstream output truncated · retrieve stored content for more', '上游输出已截断 · 可读取存储内容查看更多'), 'warning')
    else p.line(t('Upstream output complete', '上游输出完整'), 'muted')
    delete m.truncated
  }
  meta(p, m, 'originalChars', t('Original characters', '原始字符数'))
  meta(p, m, 'returnedChars', t('Returned characters', '返回字符数'))
  meta(p, m, 'omittedChars', t('Omitted characters', '省略字符数'))
}

function entries(p: Page, m: Obj, key: string, label: string, titleKey: string, urlKey = '') {
  const list = m[key]
  if (!Array.isArray(list)) {
    p.field(m, key, label)
    return
  }
  p.heading(label)
  if (!list.length) p.value(list)
  list.forEach((raw, i) => {
    const e = obj(raw)
    if (!e) {
      p.value(raw)
      return
    }
    const entry = { ...e }
    p.line('─ ' + (i + 1), 'muted')
    if (typeof entry[titleKey] === 'string') {
      p.line(entry[titleKey] as string)
      delete entry[titleKey]
    }
    if (urlKey && typeof entry[urlKey] === 'string') {
      p.line(entry[urlKey] as string, 'accent')
      delete entry[urlKey]
    }
    if (Object.keys(entry).length) p.value(entry)
  })
  delete m[key]
}

export function webSearch(item: Item): Section[] {
  const p = new Page()
  const args = copy(item.arguments)
  const d = copy(item.details)
  webState(p, item, t('Search', '搜索'))
  if (Object.hasOwn(d, 'queries')) p.field(d, 'queries', t('Queries', '查询'))
  else if (Object.hasOwn(args, 'queries')) {
    p.heading(t('Queries', '查询'))
    p.value(args.queries)
  } else if (Object.hasOwn(args, 'query')) {
    p.heading(t('Query', '查询'))
    p.value(args.query)
  }
  meta(p, d, 'queryCount', t('Queries', '查询数'))
  meta(p, d, 'successfulQueries', t('Succeeded', '成功'))
  meta(p, d, 'totalResults', t('Results', '结果数'))
  meta(p, d, 'searchId', t('Search ID', '搜索 ID'))
  meta(p, d, 'fetchId', t('Content ID', '内容 ID'))
  p.field(d, 'queryProviders', t('Providers by query', '各查询的服务商'))
  entries(p, d, 'curatedQueries', t('Curated queries', '整理后的查询'), 'query')
  truncation(p, d)
  p.rest(d)
  p.output(item.text)
  return p.rows
}

export function fetchContent(item: Item): Section[] {
  const p = new Page()
  const args = copy(item.arguments)
  const d = copy(item.details)
  webState(p, item, t('Fetch', '抓取'))
  if (Object.hasOwn(d, 'urls')) p.field(d, 'urls', t('Sources', '来源'))
  else if (Object.hasOwn(args, 'urls')) {
    p.heading(t('Sources', '来源'))
    p.value(args.urls)
  } else if (Object.hasOwn(args, 'url')) {
    p.heading(t('Source', '来源'))
    p.value(args.url)
  }
  const fields: [string, string, string][] = [
    ['title', 'Title', '标题'], ['mode', 'Mode', '模式'], ['urlCount', 'Sources', '来源数'], ['successful', 'Succeeded', '成功'],
    ['responseId', 'Content ID', '内容 ID'], ['mimeType', 'Media type', '媒体类型'], ['status', 'HTTP status', 'HTTP 状态'],
    ['totalChars', 'Characters', '字符数'], ['totalBytes', 'Bytes', '字节数'], ['shownBytes', 'Shown bytes', '显示字节数'],
    ['totalLines', 'Lines', '行数'], ['shownLines', 'Shown lines', '显示行数'], ['imageCount', 'Images', '图片数'],
  ]
  for (const [k, en, zh] of fields) meta(p, d, k, t(en, zh))
  truncation(p, d)
  p.rest(d)
  if (item.text) {
    p.heading(t('Content', '内容'))
    p.output(item.text)
  }
  return p.rows
}

export function sourceCheck(item: Item): Section[] {
  const p = new Page()
  const args = copy(item.arguments)
  const d = copy(item.details)
  webState(p, item, t('Source check', '来源核查'))
  if (Object.hasOwn(args, 'claim')) {
    p.heading(t('Claim', '论断'))
    p.value(args.claim)
  }
  meta(p, d, 'responseId', t('Research ID', '研究 ID'))
  meta(p, d, 'sourceCount', t('Sources', '来源数'))
  meta(p, d, 'passageCount', t('Passages', '段落数'))
  meta(p, d, 'searchCount', t('Searches', '搜索数'))
  const artifact = obj(d.artifact)
  if (artifact) {
    const a = { ...artifact }
    meta(p, a, 'id', t('Artifact ID', '产物 ID'))
    meta(p, a, 'query', t('Research query', '研究查询'))
    meta(p, a, 'provider', t('Provider', '服务商'))
    entries(p, a, 'claims', t('Assessments', '评估'), 'claim')
    p.field(a, 'summary', t('Summary', '摘要'))
    entries(p, a, 'sources', t('Sources', '来源'), 'title', 'url')
    entries(p, a, 'passages', t('Cited passages', '引用段落'), 'passage_id', 'source_url')
    p.field(a, 'errors', t('Research errors', '研究错误'))
    p.rest(a, t('Artifact metadata', '产物元数据'))
    delete d.artifact
  }
  p.rest(d)
  // The prose can contain guidance and citations absent from the artifact.
  p.output(item.text)
  return p.rows
}

export function getSearchContent(item: Item): Section[] {
  const p = new Page()
  const args = copy(item.arguments)
  const d = copy(item.details)
  webState(p, item, t('Stored content', '存储内容'))
  if (!Object.hasOwn(d, 'responseId') && Object.hasOwn(args, 'responseId')) p.line(t('Response ID', '响应 ID') + ': ' + scalar(args.responseId), 'muted')
  const fields: [string, string, string][] = [
    ['responseId', 'Response ID', '响应 ID'], ['type', 'Kind', '类型'], ['title', 'Title', '标题'], ['url', 'Source', '来源'],
    ['query', 'Query', '查询'], ['resultCount', 'Results', '结果数'], ['contentLength', 'Stored characters', '存储字符数'],
    ['offset', 'Offset', '偏移'], ['limit', 'Page limit', '每页上限'], ['nextOffset', 'Next offset', '下一偏移'], ['findMode', 'Match mode', '匹配方式'],
  ]
  for (const [k, en, zh] of fields) meta(p, d, k, t(en, zh))
  if (Object.hasOwn(args, 'findText')) {
    p.heading(t('Find passages', '查找段落'))
    p.value(args.findText)
  }
  truncation(p, d)
  p.rest(d)
  if (item.text) {
    p.heading(t('Excerpt', '摘录'))
    p.output(item.text)
  }
  return p.rows
}

// ---- obs_recall ----

export function obsRecall(item: Item): Section[] {
  const p = new Page()
  const args = copy(item.arguments)
  const d = copy(item.details)
  p.heading(t('Stored observation', '存储的观察结果'))
  // Remove only a byte-for-byte matching generated header; the excerpt's
  // whitespace and trailing lines are data.
  let text = item.text ?? ''
  const numeric = ['offset', 'nextOffset', 'bytes', 'lines'].every((k) => typeof d[k] === 'number')
  if (typeof d.id === 'string' && typeof d.eof === 'boolean' && numeric) {
    const header =
      `[obs_recall id=${d.id} offset=${d.offset} next_offset=${d.nextOffset} eof=${d.eof}]\n` +
      `[chunk_bytes=${d.bytes} chunk_lines=${d.lines}; use next_offset to continue]\n`
    if (text.startsWith(header)) text = text.slice(header.length)
  }
  const params = { ...args }
  for (const k of ['id', 'offset']) if (Object.hasOwn(d, k) && same(d[k], params[k])) delete params[k]
  if (Object.keys(params).length) {
    p.heading(t('Request', '请求'))
    p.value(params)
  }
  const fields: [string, string, string][] = [
    ['id', 'Observation', '观察结果'], ['offset', 'Offset', '偏移'], ['nextOffset', 'Next offset', '下一偏移'],
    ['eof', 'End of content', '已到末尾'], ['bytes', 'Chunk bytes', '分块字节数'], ['lines', 'Chunk lines', '分块行数'],
  ]
  for (const [k, en, zh] of fields) meta(p, d, k, t(en, zh))
  p.rest(d)
  if (text) {
    p.heading(t('Excerpt', '摘录'))
    p.output(text)
  }
  return p.rows
}

export const DETAIL_PAGES: Record<string, (item: Item) => Section[]> = {
  ask_question: askQuestion,
  update_plan: updatePlan,
  web_search: webSearch,
  fetch_content: fetchContent,
  source_check: sourceCheck,
  get_search_content: getSearchContent,
  obs_recall: obsRecall,
}

/** summary is the one-line description a card shows next to the tool name. */
export function summary(item: Item): string {
  if (item.toolSummary) return toolPreview(item)
  const a = copy(item.arguments)
  const d = copy(item.details)
  const first = (v: unknown): string => (Array.isArray(v) ? (v.length ? scalar(v[0]) + (v.length > 1 ? ' +' + (v.length - 1) : '') : '') : v == null ? '' : scalar(v))
  switch (item.toolName) {
    case 'ask_question': {
      const qs = Array.isArray(a.questions) ? a.questions : null
      if (qs) return t(qs.length + ' questions', qs.length + ' 个问题') + (obj(qs[0]) ? ' · ' + str(obj(qs[0]), 'question') : '')
      return str(a, 'question')
    }
    case 'update_plan': {
      const plan = Array.isArray(d.plan) ? d.plan : Array.isArray(a.steps) ? a.steps : []
      const done = plan.filter((s) => str(obj(s), 'status') === 'completed').length
      return t(done + '/' + plan.length + ' done', '已完成 ' + done + '/' + plan.length)
    }
    case 'web_search':
      return first(a.queries ?? a.query)
    case 'fetch_content':
      return first(a.urls ?? a.url)
    case 'source_check':
      return first(a.claim)
    case 'get_search_content':
      return first(a.query ?? a.findText ?? a.responseId)
    case 'obs_recall':
      return first(a.id) + (a.offset != null ? ' @' + scalar(a.offset) : '')
  }
  return ''
}
