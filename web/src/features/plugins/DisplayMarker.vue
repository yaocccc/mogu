<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/lib/i18n'
import type { DisplayRow } from '@/protocol/types'
import { displayText } from './display'
import PluginSpans from './PluginSpans.vue'
import DisplayCheck from './DisplayCheck.vue'
import Icon from '@/ui/Icon.vue'
import Spinner from '@/ui/Spinner.vue'

// The accessible label never changes the marker supplied by the plugin.
const props = defineProps<{ row: DisplayRow; checklist?: boolean; compactTool?: boolean }>()
const text = computed(() => displayText(props.row.marker))
const loading = computed(() => text.value === '[loading]')
const toolSuccess = computed(() => {
  const marker = props.row.marker
  if (!props.compactTool || marker?.length !== 1) return false
  const [span] = marker
  return span.text === '✓' && span.tone === 'success' &&
    !span.bold && !span.italic && !span.underline && !span.strike && !span.code
})
const label = computed(() => {
  if (props.row.markerLabel || !props.checklist) return props.row.markerLabel || undefined
  if (loading.value) return t('Running', '运行中')
  return text.value === '✓' ? t('Completed', '已完成') : t('Pending', '待办')
})
</script>

<template>
  <span
    data-display-marker class="inline-flex min-w-4 shrink-0 justify-center whitespace-nowrap"
    :data-display-loading="loading || undefined"
    :role="label ? 'img' : undefined" :title="row.markerLabel || undefined" :aria-label="label"
  >
    <Spinner v-if="loading" class="self-center" />
    <Icon v-else-if="checklist && text === '✓'" name="check" :stroke="3" class="text-task-check" />
    <DisplayCheck v-else-if="checklist" />
    <Icon v-else-if="toolSuccess" name="check" :size="14" class="text-success" />
    <PluginSpans v-else :text="text" :spans="row.marker" />
  </span>
</template>
