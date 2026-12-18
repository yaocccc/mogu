/**
 * Completion logic of the input box: "/" commands and "@" files. Pure
 * functions, ported from the terminal client (internal/tui/completion.go).
 * Offsets are UTF-16 code units, as in a textarea's selectionStart.
 */

/** fuzzyScore ranks value against query: lower is better; false when it does not match. */
export function fuzzyScore(value: string, query: string): number | false {
  const v = value.toLowerCase()
  const q = query.toLowerCase()
  if (q === '' || v === q) return 0
  if (v.startsWith(q)) return 1_000_000 + v.length
  const at = v.indexOf(q)
  if (at >= 0) return 2_000_000 + at + v.length
  let i = 0
  for (const ch of v) if (i < q.length && ch === q[i]) i++
  return i === q.length ? 3_000_000 + v.length : false
}

const space = /\s/

/**
 * mention finds an "@token" that ends at the caret. The caret sitting just
 * before the token ("a |@b") is not inside it. Any caret position is safe.
 */
export function mention(text: string, cursor: number): { start: number; query: string } | null {
  const c = Math.max(0, Math.min(Number.isFinite(cursor) ? Math.floor(cursor) : 0, text.length))
  let i = c
  while (i > 0 && !space.test(text[i - 1])) i--
  if (i >= c || text[i] !== '@') return null
  return { start: i, query: text.slice(i + 1, c) }
}

/**
 * slashQuery is the command name being typed: the text starts with "/" and
 * the caret is inside its first word. Null otherwise.
 */
export function slashQuery(text: string, cursor: number): string | null {
  if (!text.startsWith('/')) return null
  const end = text.search(space)
  const wordEnd = end < 0 ? text.length : end
  if (cursor < 1 || cursor > wordEnd) return null
  return text.slice(1, wordEnd)
}

export interface CompletionItem {
  /** Text that replaces the completed range. */
  insert: string
  label: string
  detail: string
  /** Shown as a small tag: "mogu" for client commands, or the Pi source. */
  source?: string
  /** A client command that takes no arguments: Enter on an exact match runs it. */
  runnable?: boolean
  /** Directories keep completing after insertion. */
  again?: boolean
}

export interface SlashSource {
  name: string
  description: string
  args?: string
  source?: string
  runnable?: boolean
}

/** slashItems ranks commands by name; ties keep the given order (client commands first). */
export function slashItems(sources: SlashSource[], query: string, limit = 50): CompletionItem[] {
  const seen = new Set<string>()
  const scored: { item: CompletionItem; score: number; order: number }[] = []
  sources.forEach((s, order) => {
    if (!s.name || seen.has(s.name)) return
    seen.add(s.name)
    const score = fuzzyScore(s.name, query)
    if (score === false) return
    const detail = [s.args, s.description].filter(Boolean).join('  ')
    scored.push({ item: { insert: '/' + s.name + ' ', label: '/' + s.name, detail, source: s.source, runnable: s.runnable }, score, order })
  })
  scored.sort((a, b) => a.score - b.score || a.order - b.order)
  return scored.slice(0, limit).map((s) => s.item)
}

/** fileRef is the text inserted for a path: quoted when it has spaces or quotes. */
export function fileRef(path: string): string {
  let ref = '@' + path
  if (/[\s"'\\]/.test(path)) ref = '@"' + path.replace(/\\/g, '\\\\').replace(/"/g, '\\"') + '"'
  return path.endsWith('/') ? ref : ref + ' '
}

/** fileItems turns fs.files results (directories end with "/") into items. */
export function fileItems(files: string[], labels: { file: string; dir: string }): CompletionItem[] {
  return files.map((f) => ({ insert: fileRef(f), label: f, detail: f.endsWith('/') ? labels.dir : labels.file, again: f.endsWith('/') }))
}

/**
 * filterFiles narrows an earlier fs.files answer the way the daemon matches:
 * a case-insensitive substring of the path (without a directory's "/"), in
 * order.
 */
export function filterFiles(files: string[], query: string): string[] {
  const q = query.toLowerCase()
  return files.filter((f) => f.replace(/\/$/, '').toLowerCase().includes(q))
}

/** lowerRunes lowercases code point by code point, like Go's unicode.ToLower. */
function lowerRunes(s: string): string {
  if (!/[^\x00-\x7f]/.test(s)) return s.toLowerCase()
  return s.replace(/./gsu, (ch) => String.fromCodePoint(ch.toLowerCase().codePointAt(0)!))
}

/** span is the greedy in-order match of q's code points in s, last minus first position; -1 when absent. */
function span(s: string, q: string[]): number {
  let i = 0
  let pos = 0
  let first = 0
  for (const ch of s) {
    if (ch === q[i]) {
      if (i === 0) first = pos
      if (++i === q.length) return pos - first
    }
    pos++
  }
  return -1
}

function comparePoints(a: string, b: string): number {
  for (let i = 0; i < Math.min(a.length, b.length); i++) {
    const d = a.codePointAt(i)! - b.codePointAt(i)!
    if (d) return d
  }
  return a.length - b.length
}

/**
 * rankFiles mirrors internal/filematch.Rank for fs.files {fuzzy: true}:
 * case-insensitive in-order matching ("gitn" finds ".gitignore"), the base
 * name before the whole path. Tiers: name equal, prefix, contains,
 * subsequence; then path prefix, contains, subsequence. Ties: smaller span,
 * shorter path, then code point order. An empty query keeps the order.
 */
export function rankFiles(files: string[], query: string): string[] {
  if (query === '') return [...files]
  const q = lowerRunes(query)
  const qr = [...q]
  const found: { path: string; tier: number; span: number; size: number }[] = []
  const score = (s: string, offset: number) => {
    const start = s.indexOf(q)
    if (start >= 0) {
      const tier = offset === 0 && s === q ? 0 : start === 0 ? 1 : 2
      return { tier: offset + tier, span: qr.length - 1 }
    }
    const gap = span(s, qr)
    if (gap >= 0) return { tier: offset + 3, span: gap }
  }
  for (const path of files) {
    const p = path.endsWith('/') ? path.slice(0, -1) : path
    const lower = lowerRunes(p)
    const name = lower.slice(lower.lastIndexOf('/') + 1)
    const hit = score(name, 0) ?? (name !== lower && score(lower, 3))
    if (!hit) continue
    const size = /[\ud800-\udbff]/.test(p) ? [...p].length : p.length
    found.push({ path, tier: hit.tier, span: hit.span, size })
  }
  found.sort((a, b) => a.tier - b.tier || a.span - b.span || a.size - b.size || comparePoints(a.path, b.path))
  return found.map((m) => m.path)
}

/** replaceRange replaces text[start, end) and returns the new text and caret. */
export function replaceRange(text: string, start: number, end: number, insert: string): { text: string; caret: number } {
  const s = Math.max(0, Math.min(start, text.length))
  const e = Math.max(s, Math.min(end, text.length))
  return { text: text.slice(0, s) + insert + text.slice(e), caret: s + insert.length }
}

/**
 * fileScope is where "@" completion searches: the session of a tab with a
 * handle, else the directory of a draft (fs.files with an empty session and a
 * cwd; it never starts Pi). A saved session that is still opening has
 * neither yet and gets no completion.
 */
export function fileScope(
  tab: { session: string; logicalId?: string; file: string; cwd: string } | null | undefined,
  fallbackCwd: string,
): { session: string; cwd?: string } | null {
  if (!tab) return null
  if (tab.session) return { session: tab.session }
  if (tab.file || tab.logicalId) return null
  const cwd = tab.cwd || fallbackCwd
  return cwd ? { session: '', cwd } : null
}
