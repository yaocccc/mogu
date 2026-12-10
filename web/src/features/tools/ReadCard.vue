<script setup lang="ts">
import { computed } from 'vue'
import type { ToolCardProps } from '@/ext'
import { t } from '@/lib/i18n'
import { argsOf, detailsOf, lineCount, num, pathOf, readSource } from './util'
import { headPreview } from './summary'
import { languageForPath } from '@/lib/highlight'
import ToolShell from './ToolShell.vue'
import CodeView from './CodeView.vue'
import OutputView from './OutputView.vue'

/**
 * read: the path and the line range in the header. Unfolded, the first lines
 * read, highlighted by file type; the whole text is on the details page.
 */
const PREVIEW_LINES = 8
const props = defineProps<ToolCardProps>()
const path = computed(() => pathOf(props.item))
const offset = computed(() => num(argsOf(props.item), 'offset') ?? 1)
const read = computed(() => readSource(props.item.text ?? '', detailsOf(props.item)))
const head = computed(() => headPreview(read.value.source, PREVIEW_LINES))
const lines = computed(() => lineCount(read.value.source))
const meta = computed(() => {
  if (!props.item.hasResult || props.item.error || !lines.value) return ''
  const first = Math.max(1, offset.value)
  return first > 1 || num(argsOf(props.item), 'limit') !== undefined
    ? 'L' + first + '–' + (first + lines.value - 1)
    : t(lines.value + ' lines', lines.value + ' 行')
})
</script>

<template>
  <ToolShell v-bind="props" icon="search" :summary="path" path :meta="meta">
    <OutputView v-if="item.error || !item.hasResult" :text="item.text" :error="item.error" :tail="4" :empty="item.running ? t('Reading…', '读取中…') : ''" />
    <template v-else>
      <CodeView :code="head.text" :lang="languageForPath(path)" :start="Math.max(1, offset)" />
      <p v-if="head.hidden" class="border-t border-line px-3 py-1 font-mono text-caption text-dim" data-testid="more-lines">
        … {{ t(head.hidden + ' more lines', '还有 ' + head.hidden + ' 行') }}
      </p>
    </template>
  </ToolShell>
</template>
