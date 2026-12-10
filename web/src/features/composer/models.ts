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

export const codexFastLevels = ['normal', 'fast', 'ultrafast']

export function codexMultiplier(mode: string): string {
  switch (mode) {
    case 'normal':
      return 'x1'
    case 'fast':
      return 'x2.5'
    case 'ultrafast':
      return 'x8'
  }
  return ''
}

/** fastSuffix is the footer's multiplier; normal has none. */
export function fastSuffix(mode: string): string {
  return mode === 'normal' ? '' : codexMultiplier(mode)
}

export interface FastRow {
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
  if (staged?.modelId) model = { id: staged.modelId, provider: staged.provider ?? '', name: staged.modelId }
  if (staged?.thinking) thinking = staged.thinking
  return { model, thinking }
}

/** previewLevels: thinking levels known for a model of the preview, else the default order. */
export function previewLevels(models: readonly ModelPreview[] | undefined, model: ModelInfo | null): string[] {
  const m = models?.find((x) => modelKey(x) === modelKey(model))
  return sortLevels(m?.levels?.length ? m.levels : levelOrder)
}

/** footerLabel is "model(thinking)" plus the Fastmode multiplier. */
export function footerLabel(shown: Shown, fast: FastRow | null): string {
  if (!shown.model?.id) return ''
  let s = shown.model.id
  if (shown.thinking) s += '(' + shown.thinking + ')'
  const x = fast ? fastSuffix(fast.value) : ''
  return x ? s + ' ' + x : s
}
