<script setup lang="ts">
import { computed } from 'vue'
import type { ToolCardProps } from '@/ext'
import { t } from '@/lib/i18n'
import { str } from '@/lib/values'
import { languageForPath } from '@/lib/highlight'
import { argsOf, detailsOf, lineCount, num, pathOf, readSource } from './util'
import { changeOf } from './diff'
import FileChanges from './FileChanges.vue'
import { fileSummary } from './fileChanges'
import { plainLines } from '@/lib/format'
import { headPreview } from './summary'
import ToolShell from './ToolShell.vue'
import DiffView from './DiffView.vue'
import CodeView from './CodeView.vue'
import OutputView from './OutputView.vue'

// A file preview shows up to eight lines of source or diff. A failed change
// shows the backend message, never a preview of the change that did not happen.
const PREVIEW_LINES = 8
const props = defineProps<ToolCardProps>()
const read = computed(() => props.item.toolName === 'read')
const write = computed(() => props.item.toolName === 'write')
const patch = computed(() => props.item.toolName === 'fileChange')
const path = computed(() => patch.value ? fileSummary(props.item) : pathOf(props.item))
const change = computed(() => {
  if (props.item.toolSummary || read.value || patch.value) return null
  if (write.value) {
    const d = detailsOf(props.item)
    if (!str(d.diff) && !str(d.patch)) return null
  }
  return changeOf(props.item)
})
const source = computed(() => read.value
  ? readSource(props.item.text ?? '', detailsOf(props.item)).source
  : str(argsOf(props.item).content))
const head = computed(() => headPreview(source.value, PREVIEW_LINES))
const offset = computed(() => Math.max(1, num(argsOf(props.item), 'offset') ?? 1))
const meta = computed(() => {
  if (props.item.error || props.item.toolSummary) return ''
  const c = change.value
  if (c) return [c.added && '+' + c.added, c.removed && '−' + c.removed].filter(Boolean).join(' ')
  if (write.value) {
    const lines = lineCount(source.value)
    return lines ? '+' + lines : ''
  }
  if (!read.value || !props.item.hasResult) return ''
  const lines = lineCount(source.value)
  if (!lines) return ''
  const first = offset.value
  return first > 1 || num(argsOf(props.item), 'limit') !== undefined
    ? 'L' + first + '–' + (first + lines - 1)
    : t(lines + ' lines', lines + ' 行')
})
</script>

<template>
  <ToolShell v-bind="props" :icon="read ? 'search' : write ? 'plus' : 'edit'" :summary="path" path :meta="meta">
    <template v-if="patch">
      <FileChanges :item="item" preview />
      <OutputView v-if="item.text && detailsOf(item).summary !== true" :text="plainLines(item.text)" :error="item.error" :tail="4" />
    </template>
    <OutputView v-else-if="read && (item.error || !item.hasResult)" :text="item.text" :error="item.error" :tail="4" :empty="item.running ? t('Reading…', '读取中…') : ''" />
    <OutputView v-else-if="item.error" :text="item.text || t('Change failed', '修改失败')" error :tail="4" />
    <template v-else>
      <p v-if="change && !change.recorded && !write" class="border-b border-line px-3 py-1 text-caption text-dim" data-testid="diff-preview-note">
        {{ t('Preview from the call · not a recorded diff', '根据调用参数预览 · 不是记录的差异') }}
      </p>
      <p v-if="write && (item.running || !item.hasResult)" class="border-b border-line px-3 py-1 text-caption text-dim">
        {{ item.running ? t('Writing…', '写入中…') : t('Not confirmed', '未确认写入') }}
      </p>
      <DiffView v-if="change && (change.recorded || !write)" :rows="change.rows" :limit="PREVIEW_LINES" />
      <template v-else-if="read || (write && source)">
        <CodeView :code="head.text" :lang="languageForPath(path)" :start="read ? offset : undefined" />
        <p v-if="head.hidden" class="border-t border-line px-3 py-1 font-mono text-caption text-dim" data-testid="more-lines">
          … {{ t(head.hidden + ' more lines', '还有 ' + head.hidden + ' 行') }}
        </p>
      </template>
      <p v-else class="px-3 py-2 font-mono text-meta text-dim">{{ t('(no recorded diff)', '（没有记录的差异）') }}</p>
    </template>
  </ToolShell>
</template>
