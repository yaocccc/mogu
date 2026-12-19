<script setup lang="ts">
import { computed } from 'vue'
import { oneLine, percent } from '@/lib/format'
import { t } from '@/lib/i18n'
import type { DisplayBlock } from '@/protocol/types'
import { tones } from './spans'
import PluginSpans from './PluginSpans.vue'

const props = defineProps<{ block: DisplayBlock }>()
const share = computed(() => {
  const value = props.block.percent
  // Match the TUI's %.0f: exact halves round to the nearest even integer.
  return percent(value != null && value % 2 === 0.5 ? Math.floor(value) : value)
})
const tone = computed(() => {
  const key = props.block.tone
  return key && Object.hasOwn(tones, key) ? tones[key as keyof typeof tones] : 'text-accent'
})
const reset = computed(() => {
  if (props.block.resetAt == null) return
  const date = new Date(props.block.resetAt)
  if (Number.isFinite(date.getTime())) return date
})
</script>

<template>
  <span class="block min-w-0 space-y-1">
    <span class="flex flex-wrap items-baseline gap-x-2">
      <span class="min-w-0 flex-1"><PluginSpans :text="oneLine(block.label)" :spans="block.spans" /></span>
      <span class="font-medium tabular-nums" :class="tone">{{ share }}</span>
      <time v-if="reset" :datetime="reset.toISOString()" class="text-caption text-dim">
        {{ t('Resets', '重置') }} {{ reset.toLocaleString() }}
      </time>
    </span>
    <span role="meter" :aria-label="oneLine(block.label)" aria-valuemin="0" aria-valuemax="100" :aria-valuenow="block.percent"
      class="block h-1.5 overflow-hidden rounded-full bg-hover">
      <span class="block h-full rounded-full bg-current" :class="tone" :style="{ width: block.percent + '%' }" />
    </span>
  </span>
</template>
