import { t } from './i18n'
import { parseJSON } from './values'
import type { Item } from '@/protocol/types'

/** Hints and output previews are untrusted plain text, not full arguments or results. */
export function toolPreview(item: Item): string {
  return [oneLine(item.toolHint), oneLine(item.text)].filter(Boolean).join(' · ')
}

/** Match view.MessageTitle, counting Unicode code points rather than UTF-16 units. */
export function messageTitle(text?: string): string {
  return truncate(oneLine(text), 100)
}

export interface TitleSource {
  indexName?: string
  title: string
}

// Inputs are newest first. An indexed alias stays in force across older
// snapshots and live updates; always display the selected daemon title.
export function pickTitle(...sources: (TitleSource | null | undefined)[]): TitleSource | undefined {
  const source = sources.find(s => s?.indexName) ?? sources.find(s => s?.title)
  if (source) return { indexName: source.indexName, title: oneLine(source.title) }
}

export function knownSummaryTitle(s?: TitleSource | null): string {
  return oneLine(s?.title)
}

function stripEscapes(s: string | undefined | null): string {
  return (s ?? '')
    .replace(/(?:\x1b[P\]X^_]|[\x90\x98\x9d-\x9f])[^\x07\x1b\x9c]*(?:\x07|\x1b\\|\x9c)/g, '') // control strings (e.g. OSC titles/links)
    .replace(/(?:\x1b\[|\x9b)[0-?]*[ -/]*[@-~]/g, '') // CSI
    .replace(/\x1b[ -/]*[0-~]/g, '') // other ESC sequences
}

/** Plain text for multi-line cards and drafts. Keep tabs and line breaks (LF/CRLF). */
export function plainLines(s: string | undefined): string {
  return stripEscapes(s).replace(/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x9f\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]|\r(?!\n)/g, '')
}

/** Collapses whitespace and control characters into one line of plain text. */
export function oneLine(s: string | undefined | null): string {
  return stripEscapes(s).replace(/[\x00-\x1f\x7f-\x9f\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069\s]+/g, ' ').trim()
}

export function truncate(s: string, n: number): string {
  if (s.length <= n) return s
  // n code points fit in at most 2n UTF-16 units. One more detects overflow.
  const chars = Array.from(s.slice(0, 2 * Math.max(0, n) + 1))
  return chars.length <= n ? s : chars.slice(0, Math.max(0, n - 1)).join('') + '…'
}

/** 1234 → 1.2k, 1234567 → 1.2M */
export function compactNumber(n: number | undefined | null): string {
  const v = Number(n ?? 0)
  if (!Number.isFinite(v)) return '—'
  const a = Math.abs(v)
  if (a >= 1e9) return (v / 1e9).toFixed(a >= 1e10 ? 0 : 1).replace(/\.0$/, '') + 'B'
  if (a >= 1e6) return (v / 1e6).toFixed(a >= 1e7 ? 0 : 1).replace(/\.0$/, '') + 'M'
  if (a >= 1e3) return (v / 1e3).toFixed(a >= 1e4 ? 0 : 1).replace(/\.0$/, '') + 'k'
  return String(Math.round(v))
}

/** Approximate token count, as the TUI badge: ≈1.2k; '' for none. */
export function tokenBadge(n: number | undefined | null): string {
  if (!n || !(n > 0)) return ''
  if (n >= 1e6) return '≈' + (n / 1e6).toFixed(1).replace(/\.0$/, '') + 'M'
  if (n >= 1e3) return '≈' + (n / 1e3).toFixed(1).replace(/\.0$/, '') + 'k'
  return '≈' + n
}

export function percent(v: number | undefined | null, digits = 0): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return v.toFixed(digits) + '%'
}

/** Short duration: 42s, 3m 05s, 2h 10m, 3d 4h. */
export function duration(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) ms = 0
  const s = Math.floor(ms / 1000)
  if (s < 60) return s + 's'
  const m = Math.floor(s / 60)
  if (m < 60) return m + 'm ' + String(s % 60).padStart(2, '0') + 's'
  const h = Math.floor(m / 60)
  if (h < 24) return h + 'h ' + String(m % 60).padStart(2, '0') + 'm'
  return Math.floor(h / 24) + 'd ' + (h % 24) + 'h'
}

/** Relative time from `now` (both Unix ms): "just now", "5m ago", "3d ago". */
export function relativeTime(when: number, now: number): string {
  if (!when) return ''
  const d = Math.max(0, now - when)
  const m = Math.floor(d / 60000)
  if (m < 1) return t('just now', '刚刚')
  if (m < 60) return t(m + 'm ago', m + ' 分钟前')
  const h = Math.floor(m / 60)
  if (h < 24) return t(h + 'h ago', h + ' 小时前')
  const days = Math.floor(h / 24)
  if (days < 30) return t(days + 'd ago', days + ' 天前')
  return new Date(when).toLocaleDateString()
}

/** Removes trailing path slashes. */
export function trimDir(path: string): string {
  return path.replace(/\/+$/, '')
}

/** The last path element, for directories shown as project names. */
export function baseName(path: string): string {
  const parts = path.replace(/[\\/]+$/, '').split(/[\\/]/)
  return parts[parts.length - 1] || path
}

/** Replaces the home directory prefix with ~. */
export function displayPath(path: string, home: string | undefined): string {
  const base = home ? trimDir(home) : ''
  if (base && (path === home || path.startsWith(base + '/'))) return '~' + path.slice(base.length)
  return path
}

/** Plain log content. Indent complete JSON containers, not partial streams or mixed prose. */
export function logText(value: unknown): string {
  if (typeof value !== 'string') return plainLines(prettyJSON(value))
  const text = plainLines(value)
  const trimmed = text.trim()
  if ((trimmed.startsWith('{') && trimmed.endsWith('}')) || (trimmed.startsWith('[') && trimmed.endsWith(']'))) {
    const parsed = parseJSON(trimmed)
    if (parsed !== undefined) return plainLines(prettyJSON(parsed))
  }
  return text
}

/** Pretty JSON of an arbitrary payload, never throwing. */
export function prettyJSON(v: unknown): string {
  if (v === undefined) return ''
  if (typeof v === 'string') return v
  try {
    return JSON.stringify(v, null, 2)
  } catch {
    return String(v)
  }
}

/** cleanText removes terminal escapes and control characters, keeping line breaks and tabs. */
export function cleanText(s: string | undefined | null): string {
  return plainLines((s ?? '').replace(/\r\n?/g, '\n')).trim()
}
