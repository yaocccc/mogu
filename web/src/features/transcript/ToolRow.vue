<script setup lang="ts">
import { computed, inject, provide } from 'vue'
import type { ToolCardProps } from '@/ext'
import { resolveToolCard } from '@/features/tools/resolve'
import { seconds } from '@/lib/codemode'
import { tokenBadge, toolPreview } from '@/lib/format'
import { finite, obj } from '@/lib/values'
import { toolContent } from '@/stores/sessionHistory'
import { TOOL_FOLD_KEY, type ToolFold } from '@/ui/folds'
import { toolRowKey } from '@/ui/ToolFrame.vue'

// Keep the plugin card contract unchanged. Shared frames opt into the compact
// layout and can keep a manually opened card in the group's visible window.
const props = defineProps<ToolCardProps & { grouped: boolean; rowId?: string }>()
const emit = defineEmits<{ pin: [open: boolean] }>()
// Preserve the summary's identity when the detail brings back a clipped id.
const group = inject<ToolFold | null>(TOOL_FOLD_KEY, null)
if (group) provide<ToolFold>(TOOL_FOLD_KEY, {
  auto: group.auto,
  get scope() { return group.scope },
  get rowId() { return props.rowId },
})
const content = computed(() => toolContent(props.item))
const card = computed(() => resolveToolCard(content.value)?.card)
provide(toolRowKey, {
  get grouped() { return props.grouped },
  get meta() {
    return seconds(finite(obj(content.value.details)?.durationMs)) || tokenBadge(content.value.estimatedTokens)
  },
  pin: (open) => emit('pin', open),
  // content swaps to the full tool once loaded; folded, the row keeps the
  // stub's preview. An empty preview falls back to the full card's summary.
  get foldedPreview() { return (props.item.toolSummary && toolPreview(props.item)) || undefined },
})
</script>

<template>
  <component :is="card" v-if="card" :item="content" :tab="tab" :session="session" :readonly="readonly" />
  <div v-else class="truncate px-3 py-2 font-mono text-meta text-muted" :class="!grouped && 'rounded-tool border border-line'">{{ item.toolName }}</div>
</template>
