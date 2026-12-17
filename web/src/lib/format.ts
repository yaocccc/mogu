import { t } from './i18n'
import { parseJSON } from './values'
import type { Item, SessionSummary } from '@/protocol/types'

/** Hints and output previews are untrusted plain text, not full arguments or results. */
export function toolPreview(item: Item): string {
  return [oneLine(item.toolHint), oneLine(item.text)].filter(Boolean).join(' · ')
}

export function knownSummaryTitle(s: SessionSummary): string {
  return oneLine([s.name, s.firstMessage].find(text => text && text !== 'New session' && text !== s.nativeId && text !== s.logicalId && text !== s.session))
}

function stripEscapes(s: string | undefined | null): string {
  return (s ?? '')
    .replace(/(?:\x1b[P\]X^_]|[\x90\x98\x9d-\x9f])[^\x07\x1b\x9c]*(?:\x07|\x1b\\|\x9c)/g, '') // control strings (e.g. OSC titles/links)
    .replace(/(?:\x1b\[|\x9b)[0-?]*[ -/]*[@-~]/g, '') // CSI
    .replace(/\x1b[ -/]*[0-~]/g, '') // other ESC sequences
}

/** Plain text for multi-line cards and drafts. Keep tabs and line breaks. */
export function plainLines(s: string | undefined): string {
  return stripEscapes(s).replace(/[\x00-\x08\x0b-\x1f\x7f-\x9f\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/g, '')
}

/** Collapses whitespace and control characters into one line of plain text. */
export function oneLine(s: string | undefined | null): string {
  return stripEscapes(s).replace(/[\x00-\x1f\x7f-\x9f\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069\s]+/g, ' ').trim()
}

export function truncate(s: string, n: number): string {
  const chars = Array.from(s)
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

/** The last path element, for directories shown as project names. */
export function baseName(path: string): string {
  const parts = path.replace(/[\\/]+$/, '').split(/[\\/]/)
  return parts[parts.length - 1] || path
}

/** Replaces the home directory prefix with ~. */
export function displayPath(path: string, home: string | undefined): string {
  if (home && (path === home || path.startsWith(home.replace(/\/$/, '') + '/'))) return '~' + path.slice(home.replace(/\/$/, '').length)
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

// Terminal escapes (CSI, OSC, other ESC sequences) and control characters.
// eslint-disable-next-line no-control-regex
const TERMINAL_CONTROLS = /\u001b\[[0-?]*[ -/]*[@-~]|\u001b\][^\u0007\u001b]*(?:\u0007|\u001b\\)?|\u001b[@-Z\\-_]|[\u0000-\u0008\u000b-\u001f\u007f\u0080-\u009f]/g

/** cleanText removes terminal escapes and control characters, keeping line breaks and tabs. */
export function cleanText(s: string | undefined | null): string {
  return (s ?? '').replace(/\r\n?/g, '\n').replace(TERMINAL_CONTROLS, '').trim()
}

/** plainLine makes extension text one safe line: escapes and control characters removed. */
export function plainLine(s: string | undefined | null): string {
  return (s ?? '').replace(TERMINAL_CONTROLS, '').replace(/[\t\n\r]+/g, ' ').replace(/\s+/g, ' ').trim()
}
