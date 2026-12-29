import { callArgs, finite, obj, parseJSON, type Obj } from '@/lib/values'
export type { Obj } from '@/lib/values'
export { toolKind } from '@/lib/codemode'
import type { Item } from '@/protocol/types'

/**
 * Small readers of a tool item's raw JSON payloads. Arguments and details
 * arrive exactly as the backend sent them (objects, or JSON text while a call still
 * streams), so every accessor tolerates missing, partial or odd values.
 */

/** asObject returns a plain object (parsing JSON text), else {}. */
export function asObject(v: unknown): Obj {
  if (typeof v === 'string' && v.trimStart().startsWith('{')) v = parseJSON(v)
  return obj(v) ?? {}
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
  return finite(o[key])
}

export const argsOf = (item: Item) => asObject(item.arguments)
export const detailsOf = (item: Item) => asObject(item.details)

/** The path a file tool works on. */
export function pathOf(item: Item): string {
  return str(argsOf(item), 'path', 'file_path', 'filePath', 'file')
}

export { statusTitle, toolStatus, type ToolStatus } from '@/lib/toolStatus'

/** Line count of a text ("" has none; a trailing newline does not add one). */
export function lineCount(text: string | undefined): number {
  if (!text) return 0
  const s = text.endsWith('\n') ? text.slice(0, -1) : text
  return s.split('\n').length
}

/** Edits of an edit call: {oldText,newText} at the top level or in edits[]. */
export function editPairs(args: Obj): { oldText: string; newText: string }[] {
  const out: { oldText: string; newText: string }[] = []
  const edits = typeof args.edits === 'string' ? parseJSON(args.edits) : args.edits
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
 * readSource splits a read result into the file text and the trailing note
 * ("[Showing lines 1-200 of 500 …]"), using details.truncation.content when
 * the tool recorded it.
 */
export function readSource(text: string, details: Obj): { source: string; note: string } {
  const trunc = asObject(details.truncation)
  const content = typeof trunc.content === 'string' ? trunc.content : ''
  if (content && text.startsWith(content)) return { source: content, note: text.slice(content.length).trim() }
  // Only the last nonblank line can end in a note. Try its first '[' once.
  const trimmed = text.trimEnd()
  const start = trimmed.endsWith(']') ? trimmed.indexOf('[', trimmed.lastIndexOf('\n') + 1) : -1
  if (start > 0) {
    const note = trimmed.slice(start)
    let end = start
    while (end > 0 && text[end - 1] === '\n') end--
    if (end > 0 && /line|more|truncated|offset/i.test(note)) return { source: text.slice(0, end), note }
  }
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
    return {
      name: str(o, 'name') || 'tool',
      args: callArgs(o.args),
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

