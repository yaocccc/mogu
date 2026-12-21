import type { ModelRoute, Phase } from '@/protocol/types'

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

const multipliers = new Map([['normal', 'x1'], ['fast', 'x2.5'], ['ultrafast', 'x8']])

export function speedMultiplier(mode: string): string {
  return multipliers.get(mode) ?? ''
}

/** The speed multiplier for the model tooltip; normal has none. */
export function fastSuffix(mode: string): string {
  return mode === 'normal' ? '' : speedMultiplier(mode)
}

export type FastRow = {
  value: string
  levels: string[]
} & (
  | { backendId: string; chooseNative?: never }
  | { backendId?: never; chooseNative: (level: string) => void }
)

export function fastRow(route: Pick<ModelRoute, 'backendId' | 'sharedSpeed' | 'speeds'>, value?: string): FastRow | null {
  const levels = route.speeds
  if (!route.sharedSpeed || !route.backendId || !value || !levels?.length || levels.length > 32 || !levels.includes(value)) return null
  if (levels.some(l => !speedMultiplier(l))) return null
  return { backendId: route.backendId, value, levels }
}
