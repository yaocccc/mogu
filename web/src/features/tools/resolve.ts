import { markRaw, shallowReactive } from 'vue'
import type { ToolCardSpec, Unregister } from '@/ext'
import type { Item } from '@/protocol/types'
import DisplayCard from '@/features/plugins/DisplayCard.vue'
import FileCard from './FileCard.vue'
import GenericToolDetail from './GenericToolDetail.vue'
import OutputCard from './OutputCard.vue'

const FILE_TOOLS = new Set(['read', 'edit', 'write', 'fileChange'])

// Test-only override stack for unit tests that mount TranscriptView/ToolGroup with stub cards.
const overrides = shallowReactive<{ name: string; spec: ToolCardSpec }[]>([])

export function overrideToolCard(name: string, spec: ToolCardSpec): Unregister {
  const entry = { name, spec: { card: markRaw(spec.card), detail: spec.detail ? markRaw(spec.detail) : undefined } }
  overrides.push(entry)
  return () => {
    const i = overrides.indexOf(entry)
    if (i >= 0) overrides.splice(i, 1)
  }
}

/** Prefer test overrides, then resolved tool displays on tool items, then built-in file vs output card. */
export function resolveToolCard(item: Item): ToolCardSpec {
  for (let i = overrides.length - 1; i >= 0; i--) {
    if (overrides[i].name === item.toolName) return overrides[i].spec
  }
  for (let i = overrides.length - 1; i >= 0; i--) {
    if (overrides[i].name === '*') return overrides[i].spec
  }
  if (item.display?.plugin && (item.role === 'tool' || item.role === 'toolResult')) {
    return { card: DisplayCard, detail: GenericToolDetail }
  }
  return {
    card: item.toolName && FILE_TOOLS.has(item.toolName) ? FileCard : OutputCard,
    detail: GenericToolDetail,
  }
}
