import type { Item } from '@/protocol/types'
import { argsOf, detailsOf, editPairs, str, toolKind } from './util'

/**
 * Change rows of edit and write calls. A recorded diff (details.diff or
 * details.patch, as recorded) is preferred; otherwise the rows are a line
 * diff of the call's oldText/newText, marked as a preview. The old file is
 * never read: the client has no access to it and must not pretend to know it.
 */

export type DiffKind = '+' | '-' | ' ' | '@'

export interface DiffRow {
  kind: DiffKind
  text: string
  /** Old and new line numbers when known (0: none). */
  old: number
  new: number
}

export interface Change {
  rows: DiffRow[]
  /** True when the rows come from a recorded diff. */
  recorded: boolean
  added: number
  removed: number
}

const HUNK = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/
const NUMBERED = /^\s*(\d+) (.*)$/

/**
 * parseDiff reads a unified diff or a numbered diff, whose lines carry
 * explicit numbers ("+ 12 text", "-  3 text", "  4 text").
 */
export function parseDiff(diff: string, numbered = true): DiffRow[] {
  const out: DiffRow[] = []
  let old = 0
  let next = 0
  let inHunk = false
  const lines = diff.replace(/\r\n/g, '\n').replace(/\n$/, '').split('\n')
  for (const s of lines) {
    if (s.startsWith('diff ')) {
      inHunk = false
      old = next = 0
    }
    const h = HUNK.exec(s)
    if (h) {
      old = Number(h[1])
      next = Number(h[2])
      inHunk = true
      out.push({ kind: '@', text: s, old: 0, new: 0 })
      continue
    }
    if (s === '' || (!inHunk && (s.startsWith('--- ') || s.startsWith('+++ '))) || !' +-'.includes(s[0])) {
      if (s.startsWith('--- ') || s.startsWith('+++ ') || s.startsWith('diff ') || s.startsWith('index ')) continue
      out.push({ kind: s === '' ? ' ' : '@', text: s, old: 0, new: 0 })
      continue
    }
    const kind = s[0] as DiffKind
    if (!inHunk && kind === ' ' && s.trim() === '...') {
      out.push({ kind: '@', text: '…', old: 0, new: 0 })
      continue
    }
    const row: DiffRow = { kind, text: s.slice(1), old: 0, new: 0 }
    if (inHunk) {
      if (kind !== '+') row.old = old++
      if (kind !== '-') row.new = next++
    } else if (numbered) {
      const m = NUMBERED.exec(row.text)
      if (m) {
        const n = Number(m[1])
        row.text = m[2]
        if (kind !== '+') row.old = n
        if (kind !== '-') row.new = n
      }
    }
    out.push(row)
  }
  return out
}

/** Largest input (old × new lines) diffed line by line; beyond it, all old then all new. */
const MAX_CELLS = 1_000_000

/**
 * lineDiff is a minimal line diff (longest common subsequence) of two texts.
 * Unchanged lines are context rows; nothing is numbered because the position
 * in the file is unknown.
 */
export function lineDiff(oldText: string, newText: string): DiffRow[] {
  const a = oldText === '' ? [] : oldText.replace(/\r\n/g, '\n').replace(/\n$/, '').split('\n')
  const b = newText === '' ? [] : newText.replace(/\r\n/g, '\n').replace(/\n$/, '').split('\n')
  // Trim the common prefix and suffix first: edits are usually small.
  let start = 0
  while (start < a.length && start < b.length && a[start] === b[start]) start++
  let endA = a.length
  let endB = b.length
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--
    endB--
  }
  const rows: DiffRow[] = []
  const ctx = (text: string) => rows.push({ kind: ' ', text, old: 0, new: 0 })
  for (let i = 0; i < start; i++) ctx(a[i])
  const midA = a.slice(start, endA)
  const midB = b.slice(start, endB)
  if (midA.length * midB.length > MAX_CELLS) {
    for (const s of midA) rows.push({ kind: '-', text: s, old: 0, new: 0 })
    for (const s of midB) rows.push({ kind: '+', text: s, old: 0, new: 0 })
  } else {
    const n = midA.length
    const m = midB.length
    // Intern lines to integer IDs and flatten the DP table so the O(n*m) loop
    // compares integers in contiguous memory instead of strings across n+1 arrays.
    const ids = new Map<string, number>()
    let nextId = 1
    const aIds = new Int32Array(n)
    for (let i = 0; i < n; i++) {
      const s = midA[i]
      let id = ids.get(s)
      if (id === undefined) {
        id = nextId++
        ids.set(s, id)
      }
      aIds[i] = id
    }
    const bIds = new Int32Array(m)
    for (let j = 0; j < m; j++) {
      const s = midB[j]
      let id = ids.get(s)
      if (id === undefined) {
        id = nextId++
        ids.set(s, id)
      }
      bIds[j] = id
    }
    const cols = m + 1
    const lcs = new Uint32Array((n + 1) * cols)
    for (let i = n - 1; i >= 0; i--) {
      const aId = aIds[i]
      const row = i * cols
      const below = row + cols
      for (let j = m - 1; j >= 0; j--) {
        if (aId === bIds[j]) {
          lcs[row + j] = lcs[below + j + 1] + 1
        } else {
          const down = lcs[below + j]
          const right = lcs[row + j + 1]
          lcs[row + j] = down >= right ? down : right
        }
      }
    }
    let i = 0
    let j = 0
    while (i < n || j < m) {
      if (i < n && j < m && aIds[i] === bIds[j]) {
        ctx(midA[i])
        i++
        j++
      } else if (i < n && (j >= m || lcs[(i + 1) * cols + j] >= lcs[i * cols + j + 1])) {
        // Removals before additions, as diffs usually read.
        rows.push({ kind: '-', text: midA[i++], old: 0, new: 0 })
      } else {
        rows.push({ kind: '+', text: midB[j++], old: 0, new: 0 })
      }
    }
  }
  for (let i = endA; i < a.length; i++) ctx(a[i])
  return rows
}

/** Keeps at most `context` unchanged rows around changes, folding the rest into "…" rows. */
export function trimContext(rows: DiffRow[], context = 3): DiffRow[] {
  const keep = new Array<boolean>(rows.length).fill(false)
  rows.forEach((r, i) => {
    if (r.kind === '+' || r.kind === '-' || r.kind === '@') {
      for (let k = Math.max(0, i - context); k <= Math.min(rows.length - 1, i + context); k++) keep[k] = true
    }
  })
  const out: DiffRow[] = []
  let skipped = 0
  rows.forEach((r, i) => {
    if (keep[i]) {
      if (skipped) out.push({ kind: '@', text: '…', old: 0, new: 0 })
      skipped = 0
      out.push(r)
    } else skipped++
  })
  if (skipped && out.length) out.push({ kind: '@', text: '…', old: 0, new: 0 })
  return out
}

/** diffCounts counts added and removed rows. */
export function diffCounts(rows: DiffRow[]): Pick<Change, 'added' | 'removed'> {
  let added = 0
  let removed = 0
  for (const r of rows) {
    if (r.kind === '+') added++
    else if (r.kind === '-') removed++
  }
  return { added, removed }
}

/** changeOf returns the change rows of an edit or write call, or null. */
export function changeOf(item: Item): Change | null {
  const details = detailsOf(item)
  const recorded = str(details, 'diff', 'patch')
  if (recorded) {
    const rows = parseDiff(recorded)
    return { rows, recorded: true, ...diffCounts(rows) }
  }
  const args = argsOf(item)
  if (toolKind(item.toolName) === 'write') {
    const content = typeof args.content === 'string' ? args.content : ''
    if (!content) return null
    const rows = lineDiff('', content).map((r, i) => ({ ...r, new: i + 1 }))
    return { rows, recorded: false, ...diffCounts(rows) }
  }
  const pairs = editPairs(args)
  if (!pairs.length) return null
  const rows: DiffRow[] = []
  pairs.forEach((p, i) => {
    if (i > 0) rows.push({ kind: '@', text: '…', old: 0, new: 0 })
    rows.push(...trimContext(lineDiff(p.oldText, p.newText)))
  })
  return { rows, recorded: false, ...diffCounts(rows) }
}
