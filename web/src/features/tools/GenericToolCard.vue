<script setup lang="ts">
import { computed } from 'vue'
import type { ToolCardProps } from '@/ext'
import { t } from '@/lib/i18n'
import { prettyJSON, tokenBadge } from '@/lib/format'
import { toolSummary } from './summary'
import ToolShell from './ToolShell.vue'
import OutputView from './OutputView.vue'

/**
 * Fallback card of every tool without its own. Unfolded, a short preview:
 * the first lines of its arguments and the last lines of its output. Both
 * are complete on the details page.
 */
const props = defineProps<ToolCardProps>()
const summary = computed(() => toolSummary(props.item.arguments))
const args = computed(() => {
  const s = prettyJSON(props.item.arguments)
  return s === '{}' || s === 'null' ? '' : s
})
const empty = computed(() => (props.item.hasResult ? t('(no output)', '（无输出）') : props.item.running ? t('Running…', '运行中…') : ''))
</script>

<template>
  <ToolShell v-bind="props" :summary="summary" :meta="tokenBadge(item.estimatedTokens)">
    <div v-if="args" class="border-b border-line">
      <OutputView :text="args" :head="4" class="[&_pre]:text-muted" />
    </div>
    <OutputView :text="item.text" :error="item.error" :empty="empty" :tail="4" />
  </ToolShell>
</template>
