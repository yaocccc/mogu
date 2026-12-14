import type { FastState, ModelInfo, ModelPreview, Phase } from '@/protocol/types'

/**
 * Model panel logic, after internal/tui/{drafts,fast,footer}.go. A running
 * session (phase live) asks its Pi: session.models, setModel,
 * thinkingLevels, setThinking. Drafts and sessions without a running Pi use
 * models.preview, and choices are staged until the first send.
 */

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

export function modelKey(m: Pick<ModelInfo, 'provider' | 'id'> | null | undefined): string {
  return m?.id ? (m.provider ?? '') + '/' + m.id : ''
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

/** fastSuffix is the multiplier shown on the model control; normal has none. */
export function fastSuffix(mode: string): string {
  return mode === 'normal' ? '' : codexMultiplier(mode)
}

export interface FastRow {
  chooseNative?: (level: string) => void
  value: string
  levels: string[]
}

/**
 * fastRow is the Fastmode setting shown for a model, or null. A running Pi
 * reports its own mode (meta.fast); otherwise the daemon's desired mode.
 */
export function fastRow(model: Pick<ModelInfo, 'provider'> | null | undefined, daemonFast: FastState | null | undefined, online: boolean, metaFast: string | undefined): FastRow | null {
  if (model?.provider !== 'openai-codex' || !daemonFast) return null
  let value = daemonFast.level
  let levels = daemonFast.levels ?? []
  if (online) {
    value = metaFast ?? ''
    if (!levels.includes(value)) levels = codexFastLevels
  }
  if (!value || !levels.length || levels.length > 32 || !levels.includes(value)) return null
  if (levels.some((l) => !codexMultiplier(l))) return null
  return { value, levels }
}

// ---- shown settings ----

export interface Shown {
  model: ModelInfo | null
  thinking: string
}

/** shownSettings: staged choices first, then the session's, then the preview's. */
export function shownSettings(
  meta: { model?: ModelInfo; thinking?: string } | null | undefined,
  preview: { current?: ModelInfo; thinking?: string } | null | undefined,
  staged: { provider?: string; modelId?: string; thinking?: string } | null | undefined,
): Shown {
  let model: ModelInfo | null = meta?.model?.id ? meta.model : null
  let thinking = meta?.thinking ?? ''
  if (!model && preview?.current?.id) model = preview.current
  if (!thinking && preview?.thinking) thinking = preview.thinking
  if (staged?.modelId) {
    if (modelKey(model) !== modelKey({ id: staged.modelId, provider: staged.provider })) thinking = ''
    model = { id: staged.modelId, provider: staged.provider ?? '', name: staged.modelId }
  }
  if (staged?.thinking) thinking = staged.thinking
  return { model, thinking }
}

/** Never add guessed levels to a known model catalog. */
export function previewLevels(models: readonly ModelPreview[] | undefined, model: ModelInfo | null): string[] {
  const m = models?.find((x) => modelKey(x) === modelKey(model))
  return sortLevels(models?.length ? m?.levels ?? [] : levelOrder)
}
