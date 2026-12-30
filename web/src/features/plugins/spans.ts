import type { PluginSpan } from '@/protocol/types'

export const tones = {
  default: 'text-fg', muted: 'text-muted', dim: 'text-dim', accent: 'text-accent',
  success: 'text-success', warning: 'text-warning', danger: 'text-danger',
}
const flags = new Set(['bold', 'italic', 'underline', 'strike', 'code'])

/** Styling can decorate the sanitized fallback, never change its contents. */
export function styledSpans(text: string, spans?: PluginSpan[]) {
  if (!Array.isArray(spans) || !spans.length || spans.length > 64) return
  let offset = 0
  for (const span of spans) {
    if (!span || typeof span.text !== 'string' || !span.text || !text.startsWith(span.text, offset)) return
    for (const [key, value] of Object.entries(span)) {
      if (key === 'text') continue
      if (key === 'tone') {
        if (typeof value !== 'string' || !Object.hasOwn(tones, value)) return
      } else if (!flags.has(key) || typeof value !== 'boolean') return
    }
    offset += span.text.length
  }
  if (offset === text.length) return spans
}
