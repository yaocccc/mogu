<script setup lang="ts">
import { computed } from 'vue'
import type { SystemBlock } from './blocks'
import { t } from '@/lib/i18n'
import { compactNumber, oneLine, truncate } from '@/lib/format'
import { Icon, Markdown } from '@/ui'
import { isExpanded, setExpanded } from './folds'

/**
 * Compaction and branch summaries: a divider with a one-line synopsis; the
 * summary itself unfolds on click.
 */
const props = defineProps<{ block: SystemBlock; scope?: string }>()
const text = computed(() => props.block.item.text ?? '')
const foldKey = computed(() => (props.scope ?? '') + props.block.key)
const open = computed(() => isExpanded(foldKey.value, false))

const COMPACTED = 'Context compacted — earlier messages retained'
const BRANCH = 'Branch summary'

const label = computed(() => {
  if (props.block.item.compaction || text.value.startsWith(COMPACTED)) return t('Context compacted', '上下文已压缩')
  if (text.value.startsWith(BRANCH)) return t('Branch summary', '分支摘要')
  return t('Summary', '摘要')
})
const synopsis = computed(() => {
  let rest = text.value
  for (const p of [COMPACTED, BRANCH]) if (rest.startsWith(p)) rest = rest.slice(p.length)
  for (const line of rest.split('\n')) {
    const s = line.trim()
    if (s && !s.startsWith('#')) return truncate(oneLine(s), 120)
  }
  return ''
})
const metrics = computed(() => {
  const c = props.block.item.compaction
  return c && (c.beforeTokens || c.afterTokens) ? compactNumber(c.beforeTokens) + ' → ' + compactNumber(c.afterTokens) : ''
})
</script>

<template>
  <div class="mb-6" data-role="system" :data-id="block.item.id">
    <button
      class="flex w-full items-center gap-3 text-meta text-dim hover:text-muted"
      :aria-expanded="open"
      data-testid="summary-toggle"
      @click="setExpanded(foldKey, !open)"
    >
      <span class="h-px flex-1 bg-line" />
      <span class="flex min-w-0 max-w-[85%] items-center gap-1.5">
        <Icon :name="open ? 'chevron-down' : 'chevron-right'" :size="12" />
        <span class="shrink-0 font-medium">{{ label }}</span>
        <span v-if="metrics" class="shrink-0 font-mono">· {{ metrics }}</span>
        <span v-if="synopsis" class="min-w-0 truncate">· {{ synopsis }}</span>
      </span>
      <span class="h-px flex-1 bg-line" />
    </button>
    <div v-if="open && text" class="mt-3 max-h-[28rem] overflow-y-auto rounded-card border border-line bg-surface px-4 py-3 text-ui" data-testid="summary-text">
      <Markdown :id="block.item.id" :text="text" compact />
    </div>
  </div>
</template>
