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

/** The first lines of a text and how many follow, for short previews. */
export function headPreview(text: string | undefined, lines = 8): { text: string; total: number; hidden: number } {
  const all = (text ?? '').replace(/\s+$/, '').split('\n')
  if (all.length === 1 && all[0] === '') return { text: '', total: 0, hidden: 0 }
  const shown = all.slice(0, lines)
  return { text: shown.join('\n'), total: all.length, hidden: all.length - shown.length }
}

/** Line count and the last lines of a tool output, for short previews. */
export function outputPreview(text: string | undefined, lines = 6): { text: string; total: number; hidden: number } {
  const all = (text ?? '').replace(/\s+$/, '').split('\n')
  if (all.length === 1 && all[0] === '') return { text: '', total: 0, hidden: 0 }
  const shown = all.slice(-lines)
  return { text: shown.join('\n'), total: all.length, hidden: all.length - shown.length }
}
