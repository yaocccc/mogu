import type { Item } from '@/protocol/types'

/**
 * Small readers of a tool item's raw JSON payloads. Arguments and details
 * arrive exactly as Pi sent them (objects, or JSON text while a call still
 * streams), so every accessor tolerates missing, partial or odd values.
 */

export type Obj = Record<string, unknown>

/** asObject returns a plain object (parsing JSON text), else {}. */
export function asObject(v: unknown): Obj {
  if (typeof v === 'string') {
    const s = v.trim()
    if (!s.startsWith('{')) return {}
    try {
      return asObject(JSON.parse(s))
    } catch {
      return {}
    }
  }
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as Obj) : {}
}

/** str returns the first non-empty string (or finite number) among keys. */
export function str(o: Obj, ...keys: string[]): string {
  for (const k of keys) {
    const v = o[k]
    if (typeof v === 'string' && v !== '') return v
    if (typeof v === 'number' && Number.isFinite(v)) return String(v)
  }
  return ''
}

/** num returns a finite number at key, if any. */
export function num(o: Obj, key: string): number | undefined {
  const v = o[key]
  return typeof v === 'number' && Number.isFinite(v) ? v : undefined
}

export function argsOf(item: Item): Obj {
  return asObject(item.arguments)
}

export function detailsOf(item: Item): Obj {
  return asObject(item.details)
}

/** The path a file tool works on. */
export function pathOf(item: Item): string {
  return str(argsOf(item), 'path', 'file_path', 'filePath', 'file')
}

/**
 * Status of a tool call. "interrupted": the call has no result and is no
 * longer running (the run was aborted or Pi exited before it returned).
 */
export type ToolStatus = 'running' | 'error' | 'done' | 'interrupted'

export function toolStatus(item: Item): ToolStatus {
  if (item.error) return 'error'
  if (item.running) return 'running'
  if (item.hasResult) return 'done'
  return 'interrupted'
}

/** Line count of a text ("" has none; a trailing newline does not add one). */
export function lineCount(text: string | undefined): number {
  if (!text) return 0
  const s = text.endsWith('\n') ? text.slice(0, -1) : text
  return s.split('\n').length
}

/** Tool names compared without case or a namespace prefix ("functions.read"). */
export function toolKind(name: string | undefined): string {
  const n = (name ?? '').toLowerCase()
  const i = n.lastIndexOf('.')
  return i >= 0 ? n.slice(i + 1) : n
}

/** Edits of an edit call: {oldText,newText} at the top level or in edits[]. */
export function editPairs(args: Obj): { oldText: string; newText: string }[] {
  const out: { oldText: string; newText: string }[] = []
  let edits: unknown = args.edits
  if (typeof edits === 'string') {
    try {
      edits = JSON.parse(edits)
    } catch {
      edits = undefined
    }
  }
  const add = (o: Obj) => {
    const oldText = typeof o.oldText === 'string' ? o.oldText : typeof o.old_string === 'string' ? o.old_string : undefined
    const newText = typeof o.newText === 'string' ? o.newText : typeof o.new_string === 'string' ? o.new_string : undefined
    if (oldText !== undefined || newText !== undefined) out.push({ oldText: oldText ?? '', newText: newText ?? '' })
  }
  if (Array.isArray(edits)) for (const e of edits) add(asObject(e))
  else if (edits && typeof edits === 'object') add(edits as Obj)
  add(args)
  return out
}

/**
 * readSource splits a read result into the file text and Pi's trailing note
 * ("[Showing lines 1-200 of 500 …]"), using details.truncation.content when
 * Pi recorded it.
 */
export function readSource(text: string, details: Obj): { source: string; note: string } {
  const trunc = asObject(details.truncation)
  const content = typeof trunc.content === 'string' ? trunc.content : ''
  if (content && text.startsWith(content)) return { source: content, note: text.slice(content.length).trim() }
  const m = /\n*(\[[^\n]*(?:lines?|more|truncated|offset)[^\n]*\])\s*$/i.exec(text)
  if (m && m.index > 0) return { source: text.slice(0, m.index), note: m[1] }
  return { source: text, note: '' }
}

export interface CodemodeCall {
  name: string
  args: string
  status: string
  error: string
  durationMs?: number
}

/** Calls of a codemode script (details.calls), newest snapshot. */
export function codemodeCalls(details: Obj): CodemodeCall[] {
  const calls = Array.isArray(details.calls) ? details.calls : []
  return calls.map((c) => {
    const o = asObject(c)
    let args = o.args
    if (args !== undefined && typeof args !== 'string') {
      try {
        args = JSON.stringify(args)
      } catch {
        args = ''
      }
    }
    return {
      name: str(o, 'name') || 'tool',
      args: typeof args === 'string' ? args : '',
      status: str(o, 'status'),
      error: str(o, 'error'),
      durationMs: num(o, 'durationMs'),
    }
  })
}

const CODEMODE_HEADER = /^Script (completed|failed)\nWall time ([0-9]+(?:\.[0-9]+)?) seconds\nOutput:\n?/

/** Splits codemode's "Script completed / Wall time / Output:" header from the output. */
export function codemodeOutput(text: string): { status: string; seconds: string; output: string } {
  const m = CODEMODE_HEADER.exec(text)
  if (!m) return { status: '', seconds: '', output: text }
  return { status: m[1], seconds: m[2], output: text.slice(m[0].length) }
}

