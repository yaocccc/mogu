<script setup lang="ts">
import { computed } from 'vue'
import type { DisplayRow } from '@/protocol/types'
import { displayText } from './display'
import PluginSpans from './PluginSpans.vue'
import Spinner from '@/ui/Spinner.vue'

// The marker left of a row title. Only a marker whose joined text is exactly
// `[loading]` shows the themed spinner; any other text renders as is. The box
// keeps at least the spinner width so the title stays put when a row changes
// between the spinner and a glyph; the label is read out instead of shown.
const props = defineProps<{ row: DisplayRow }>()
const text = computed(() => displayText(props.row.marker))
const loading = computed(() => text.value === '[loading]')
</script>

<template>
  <span
    data-display-marker class="inline-flex min-w-3.5 shrink-0 justify-center whitespace-nowrap"
    :data-display-loading="loading || undefined"
    :role="row.markerLabel ? 'img' : undefined" :title="row.markerLabel || undefined" :aria-label="row.markerLabel || undefined"
  ><Spinner v-if="loading" class="self-center" /><PluginSpans v-else :text="text" :spans="row.marker" /></span>
</template>
