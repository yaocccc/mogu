import type { GitStatus } from '@/protocol/types'

/**
 * Pure helpers of the status line under the input box.
 */

export type ContextLevel = 'ok' | 'warning' | 'danger'

/** contextLevel colours the context ring: neutral, then warning at 75%, danger at 90%. */
export function contextLevel(percent: number | undefined | null): ContextLevel {
  const v = Number(percent ?? 0)
  if (!Number.isFinite(v)) return 'ok'
  if (v >= 90) return 'danger'
  if (v >= 75) return 'warning'
  return 'ok'
}

export interface GitChanges {
  files: number
  added: number
  deleted: number
  /** "+12 −4" when the line counts are known (zeros included), else "". */
  lines: string
}

/**
 * gitChanges summarises the work tree's changes, or null when it is clean or
 * unknown. Line counts are used only when the daemon says they are known.
 */
export function gitChanges(g: GitStatus | null | undefined): GitChanges | null {
  if (!g?.branch) return null
  const counted = (g.staged ?? 0) + (g.modified ?? 0) + (g.untracked ?? 0) + (g.conflicts ?? 0)
  const files = g.changedFiles ?? counted
  if (!files || files < 0) return null
  const known = !!g.linesKnown
  const added = known ? Math.max(0, g.addedLines ?? 0) : 0
  const deleted = known ? Math.max(0, g.deletedLines ?? 0) : 0
  return { files, added, deleted, lines: known ? '+' + added + ' −' + deleted : '' }
}

/** withLines takes line counts from a fs.git reply for the same branch. */
export function withLines(c: GitChanges | null, g: GitStatus | null | undefined, branch: string): GitChanges | null {
  if (!c || c.lines || !g?.linesKnown || g.branch !== branch) return c
  const added = Math.max(0, g.addedLines ?? 0)
  const deleted = Math.max(0, g.deletedLines ?? 0)
  return { ...c, added, deleted, lines: '+' + added + ' −' + deleted }
}
