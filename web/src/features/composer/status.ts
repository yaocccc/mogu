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
  /** Line counts are known, zeros included: no need to ask fs.git. */
  known: boolean
  /** "+12 −4" without zero sides; "" when unknown or both are zero. */
  lines: string
}

function counts(c: { files: number }, g: GitStatus): GitChanges {
  const added = Math.max(0, g.addedLines ?? 0)
  const deleted = Math.max(0, g.deletedLines ?? 0)
  const lines = [added ? '+' + added : '', deleted ? '−' + deleted : ''].filter(Boolean).join(' ')
  return { ...c, added, deleted, known: true, lines }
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
  return g.linesKnown ? counts({ files }, g) : { files, added: 0, deleted: 0, known: false, lines: '' }
}

/** A poll can see changed files before the session's lightweight Git patch. */
export function withLines(c: GitChanges | null, g: GitStatus | null | undefined, branch: string): GitChanges | null {
  if (c?.known || !g || g.branch !== branch) return c
  return gitChanges(g) ?? (c && g.linesKnown ? counts(c, g) : c)
}
