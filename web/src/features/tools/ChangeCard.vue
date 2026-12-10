<script setup lang="ts">
import { computed } from 'vue'
import type { ToolCardProps } from '@/ext'
import { t } from '@/lib/i18n'
import { argsOf, pathOf, toolKind } from './util'
import { changeOf } from './diff'
import { headPreview } from './summary'
import { languageForPath } from '@/lib/highlight'
import ToolShell from './ToolShell.vue'
import DiffView from './DiffView.vue'
import CodeView from './CodeView.vue'
import OutputView from './OutputView.vue'

/**
 * edit and write. Unfolded, a short preview: the first changed lines of the
 * recorded diff (or of one built from the call, labelled as such), or the
 * first lines written. A failed call shows the end of Pi's message instead
 * of a change that did not happen. The whole change is on the details page.
 */
const PREVIEW_LINES = 8
const props = defineProps<ToolCardProps>()
const write = computed(() => toolKind(props.item.toolName) === 'write')
const path = computed(() => pathOf(props.item))
const change = computed(() => changeOf(props.item))
const content = computed(() => {
  const c = argsOf(props.item).content
  return typeof c === 'string' ? c : ''
})
const head = computed(() => headPreview(content.value, PREVIEW_LINES))
const meta = computed(() => {
  const c = change.value
  if (!c || props.item.error) return ''
  return [c.added ? '+' + c.added : '', c.removed ? '−' + c.removed : ''].filter(Boolean).join(' ')
})
</script>

<template>
  <ToolShell v-bind="props" :icon="write ? 'plus' : 'edit'" :summary="path" path :meta="meta">
    <OutputView v-if="item.error" :text="item.text || t('Change failed', '修改失败')" error :tail="4" />
    <template v-else>
      <p v-if="change && !change.recorded && !write" class="border-b border-line px-3 py-1 text-caption text-dim" data-testid="diff-preview-note">
        {{ t('Preview from the call · not a recorded diff', '根据调用参数预览 · 不是记录的差异') }}
      </p>
      <p v-if="write && (item.running || !item.hasResult)" class="border-b border-line px-3 py-1 text-caption text-dim">
        {{ item.running ? t('Writing…', '写入中…') : t('Not confirmed', '未确认写入') }}
      </p>
      <DiffView v-if="change && (change.recorded || !write)" :rows="change.rows" :limit="PREVIEW_LINES" />
      <template v-else-if="write && content">
        <CodeView :code="head.text" :lang="languageForPath(path)" />
        <p v-if="head.hidden" class="border-t border-line px-3 py-1 font-mono text-caption text-dim" data-testid="more-lines">
          … {{ t(head.hidden + ' more lines', '还有 ' + head.hidden + ' 行') }}
        </p>
      </template>
      <p v-else class="px-3 py-2 font-mono text-meta text-dim">{{ t('(no recorded diff)', '（没有记录的差异）') }}</p>
    </template>
  </ToolShell>
</template>
