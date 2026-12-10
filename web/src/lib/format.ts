import { t } from './i18n'

/** Collapses whitespace and control characters into one line of plain text. */
export function oneLine(s: string | undefined | null): string {
  return (s ?? '').replace(/[\u0000-\u001f\u007f]+/g, ' ').replace(/\s+/g, ' ').trim()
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
