import type { Phase } from '@/protocol/types'

export const levelOrder = ['off', 'minimal', 'low', 'medium', 'high', 'xhigh']

/** sortLevels orders thinking levels from off to xhigh; unknown ones last, by name. */
export function sortLevels(levels: readonly string[]): string[] {
  const rank = (l: string) => {
    const i = levelOrder.indexOf(l)
    return i < 0 ? levelOrder.length : i
  }
  const out = [...new Set(levels.filter((l) => typeof l === 'string' && l))]
  out.sort((a, b) => rank(a) - rank(b) || (a < b ? -1 : a > b ? 1 : 0))
  return out
}


/** isOnline: the tab's session has a running backend that can answer model requests. */
export function isOnline(tab: { session: string; phase: string } | null | undefined, phase: Phase | string | undefined): boolean {
  return !!tab?.session && tab.phase === 'ready' && phase !== 'cold' && phase !== 'failed' && phase !== 'stopping' && !!phase
}

// ---- Fastmode ----

export type FastRow = {
  value: string
  levels: string[]
  chooseNative: (level: string) => void
}
