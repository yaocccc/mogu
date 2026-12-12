import { oneLine, truncate } from '@/lib/format'

const KEYS = ['command', 'path', 'file_path', 'filePath', 'file', 'pattern', 'query', 'url', 'urls', 'name', 'title', 'description']

/** toolSummary is a one-line hint from a tool's arguments (plain text). */
export function toolSummary(args: unknown, max = 120): string {
  if (args == null) return ''
  if (typeof args === 'string') return truncate(oneLine(args), max)
  if (typeof args !== 'object') return truncate(String(args), max)
  const o = args as Record<string, unknown>
  for (const k of KEYS) {
    const v = o[k]
    if (typeof v === 'string' && v.trim()) return truncate(oneLine(v), max)
    if (Array.isArray(v) && v.length && typeof v[0] === 'string') return truncate(oneLine(v.join(', ')), max)
  }
  for (const v of Object.values(o)) if (typeof v === 'string' && v.trim()) return truncate(oneLine(v), max)
  return ''
}

/** Keep either the first or last lines for short previews. */
export const headPreview = (text?: string, lines = 8) => preview(text, lines, false)
export const outputPreview = (text?: string, lines = 6) => preview(text, lines, true)

function preview(text: string | undefined, lines: number, tail: boolean) {
  const all = (text ?? '').replace(/\s+$/, '').split('\n')
  if (all.length === 1 && all[0] === '') return { text: '', total: 0, hidden: 0 }
  const shown = tail ? all.slice(-lines) : all.slice(0, lines)
  return { text: shown.join('\n'), total: all.length, hidden: all.length - shown.length }
}
