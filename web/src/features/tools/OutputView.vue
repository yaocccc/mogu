<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/lib/i18n'
import { headPreview, outputPreview } from './summary'

/**
 * Tool output as plain text. With `tail`, only the last lines are shown with
 * a count of the hidden ones above; with `head`, the first lines with a
 * count below. Otherwise the whole text scrolls inside `maxHeight`.
 */
const props = withDefaults(
  defineProps<{ text?: string; error?: boolean; tail?: number; head?: number; maxHeight?: string; empty?: string }>(),
  { text: '', error: false, tail: 0, head: 0, maxHeight: '24rem', empty: '' },
)

const view = computed(() => {
  if (props.tail > 0) return { ...outputPreview(props.text, props.tail), below: false }
  if (props.head > 0) return { ...headPreview(props.text, props.head), below: true }
  const text = props.text.replace(/\s+$/, '')
  return { text, total: text ? text.split('\n').length : 0, hidden: 0, below: false }
})
const more = computed(() => t(view.value.hidden + ' more lines', '还有 ' + view.value.hidden + ' 行'))
const clipped = computed(() => props.tail > 0 || props.head > 0)
</script>

<template>
  <div class="px-3 py-2" data-testid="tool-output">
    <p v-if="view.hidden && !view.below" class="mb-0.5 font-mono text-[11px] text-dim" data-testid="more-lines">… {{ more }}</p>
    <pre
      v-if="view.text"
      class="overflow-auto whitespace-pre-wrap break-words font-mono text-xs leading-5"
      :class="error ? 'text-danger' : 'text-fg'"
      :style="clipped ? undefined : { maxHeight }"
    >{{ view.text }}</pre>
    <p v-else-if="empty" class="font-mono text-xs text-dim">{{ empty }}</p>
    <p v-if="view.hidden && view.below" class="mt-0.5 font-mono text-[11px] text-dim" data-testid="more-lines">… {{ more }}</p>
  </div>
</template>
