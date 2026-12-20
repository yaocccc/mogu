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
const props = defineProps<{ row: DisplayRow; checklist?: boolean }>()
const text = computed(() => displayText(props.row.marker))
const loading = computed(() => text.value === '[loading]')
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
    <PluginSpans v-else :text="text" :spans="row.marker" />
  </span>
</template>
