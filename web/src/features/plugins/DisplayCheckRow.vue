<script setup lang="ts">
import { computed } from 'vue'
import { oneLine } from '@/lib/format'
import type { DisplayRow } from '@/protocol/types'
import { displayText } from './display'
import DisplayCheck from './DisplayCheck.vue'
import DisplayMarker from './DisplayMarker.vue'
import DisplayTimer from './DisplayTimer.vue'
import PluginSpans from './PluginSpans.vue'

const props = defineProps<{ row: DisplayRow }>()
const text = computed(() => displayText(props.row.spans))
const marked = computed(() => !!displayText(props.row.marker).trim())
const checkbox = computed(() => props.row.checked !== undefined)
const completed = computed(() => props.row.checked ?? (displayText(props.row.marker) === '✓'))
const label = computed(() => [oneLine(text.value), oneLine(props.row.markerLabel)].filter(Boolean).join(' · ') || undefined)
</script>

<template>
  <div
    :role="checkbox ? 'checkbox' : undefined"
    :aria-checked="row.checked"
    :aria-disabled="checkbox ? 'true' : undefined"
    :aria-label="checkbox ? label : undefined"
    :title="oneLine(text)"
    :data-testid="checkbox ? 'plugin-check' : undefined"
    class="flex min-h-7 min-w-0 items-center gap-2 py-0.5 text-left"
    :class="checkbox ? 'text-ui max-md:text-sm' : 'text-control'"
  >
    <DisplayCheck v-if="checkbox" :checked="row.checked" />
    <DisplayMarker v-if="marked" class="max-w-[20%] overflow-hidden" :row="row" :checklist="!checkbox" />
    <span class="min-w-0 flex-1 [overflow-wrap:anywhere]" :class="completed ? 'text-dim line-through' : 'text-fg'" dir="auto">
      <PluginSpans :text="text" :spans="row.spans" :completed="completed" />
      <span v-if="row.hint?.length" class="ml-2 text-muted"><PluginSpans :text="displayText(row.hint)" :spans="row.hint" /></span>
    </span>
    <span v-if="row.meta?.length" data-display-meta class="min-w-0 truncate text-caption text-dim"><PluginSpans :text="displayText(row.meta)" :spans="row.meta" /></span>
    <span v-if="row.timer && row.meta?.length && (marked || row.hint?.length)" aria-hidden="true" class="-mx-1 shrink-0 text-caption text-dim">·</span>
    <DisplayTimer v-if="row.timer" :timer="row.timer" />
  </div>
</template>
