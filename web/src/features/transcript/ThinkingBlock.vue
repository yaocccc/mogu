<script setup lang="ts">
import { computed } from 'vue'
import type { ThinkingPart } from './blocks'
import { t } from '@/lib/i18n'
import { oneLine, plainLines, truncate } from '@/lib/format'
import { Icon } from '@/ui'
import { isExpanded, setExpanded } from './folds'

/**
 * Model thinking, folded by default. While it streams, the folded row shows
 * its latest line. Shown as plain text.
 */
const props = defineProps<{ part: ThinkingPart; scope: string }>()
const key = computed(() => props.scope + props.part.key)
const open = computed(() => isExpanded(key.value, false))
const streaming = computed(() => props.part.running)
const body = computed(() => plainLines(props.part.text))
const latest = computed(() => {
  const text = body.value.trimEnd()
  return truncate(oneLine(text.slice(text.lastIndexOf('\n') + 1)), 140)
})
</script>

<template>
  <div class="mb-2" data-role="thinking">
    <button
      class="flex max-w-full items-center gap-1.5 rounded-control py-0.5 pr-1 text-meta text-dim hover:text-muted"
      :aria-expanded="open"
      data-testid="thinking-toggle"
      @click="setExpanded(key, !open)"
    >
      <Icon :name="open ? 'chevron-down' : 'chevron-right'" :size="12" class="shrink-0" />
      <Icon name="brain" :size="13" class="shrink-0" />
      <span class="shrink-0 whitespace-nowrap" :class="streaming && 'mg-sweep'">{{ streaming ? t('Thinking…', '思考中…') : t('Thinking', '思考') }}</span>
      <span v-if="!open && streaming && latest" class="min-w-0 truncate italic">{{ latest }}</span>
    </button>
    <div
      v-if="open"
      class="mt-1.5 max-h-[32rem] overflow-y-auto whitespace-pre-wrap break-words border-l-2 border-line pl-3 text-ui leading-relaxed text-muted"
      data-testid="thinking-text"
    >{{ body }}</div>
  </div>
</template>
