import type { FastState, ModelInfo, Phase } from '@/protocol/types'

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


/** isOnline: the tab's session has a running Pi that can answer model requests. */
export function isOnline(tab: { session: string; phase: string } | null | undefined, phase: Phase | string | undefined): boolean {
  return !!tab?.session && tab.phase === 'ready' && phase !== 'cold' && phase !== 'failed' && phase !== 'stopping' && !!phase
}

// ---- Fastmode (codex-fast extension, openai-codex models only) ----

const multipliers = new Map([['normal', 'x1'], ['fast', 'x2.5'], ['ultrafast', 'x8']])
export const codexFastLevels = [...multipliers.keys()]

export function codexMultiplier(mode: string): string {
  return multipliers.get(mode) ?? ''
}

/** The speed multiplier for the model tooltip; normal has none. */
export function fastSuffix(mode: string): string {
  return mode === 'normal' ? '' : codexMultiplier(mode)
}

export interface FastRow {
  chooseNative?: (level: string) => void
  value: string
  levels: string[]
}

export function fastRow(model: Pick<ModelInfo, 'provider'> | null | undefined, daemonFast: FastState | null | undefined): FastRow | null {
  if (model?.provider !== 'openai-codex' || !daemonFast) return null
  const value = daemonFast.level
  const levels = daemonFast.levels ?? []
  if (!value || !levels.length || levels.length > 32 || !levels.includes(value)) return null
  if (levels.some((l) => !codexMultiplier(l))) return null
  return { value, levels }
}
