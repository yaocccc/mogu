<script setup lang="ts">
import { reactive } from 'vue'
import { t } from '@/lib/i18n'
import { Icon, Markdown } from '@/ui'
import type { WorkerBatchResult } from './codemode'
import { statusLabel, statusStyle } from './model'

/**
 * A worker() result found in a codemode script's output: the batch line,
 * then one foldable report per task (Markdown from format.ts, so the same
 * sections as a task page: summary, verification, acceptance, risks…).
 * Values are shown as sent; only labels follow the UI language.
 */
const props = defineProps<{ result: WorkerBatchResult; titles?: string[] }>()
const shown = reactive<Record<number, boolean>>({})
const TONE: Record<string, string> = { success: 'text-success', warning: 'text-warning', danger: 'text-danger', muted: 'text-dim' }

function isOpen(i: number): boolean {
  return shown[i] ?? props.result.tasks.length === 1
}
function title(i: number): string {
  return props.titles?.[i] || t('Task ' + (i + 1), '任务 ' + (i + 1))
}
</script>

<template>
  <div data-testid="worker-batch-report">
    <p class="flex flex-wrap items-center gap-x-2 gap-y-0.5 px-3 py-1.5 text-meta text-muted">
      <span v-if="result.status" :class="TONE[statusStyle(result.status).tone]">{{ statusStyle(result.status).icon }} {{ statusLabel(result.status) }}</span>
      <span v-if="result.batchId" class="font-mono text-dim">{{ result.batchId }}</span>
      <span v-if="result.truncated" class="text-warning">{{ t('Cut by the worker output limit', '已被 Worker 输出上限截断') }}</span>
    </p>
    <p v-if="result.note" class="px-3 pb-1.5 text-meta whitespace-pre-wrap break-words text-dim">{{ result.note }}</p>
    <div v-for="(r, i) in result.tasks" :key="i" class="border-t border-line" data-testid="worker-task-report" :data-status="r.status">
      <button class="flex w-full min-w-0 items-center gap-2 px-3 py-1.5 text-left text-meta hover:bg-hover/60" :aria-expanded="isOpen(i)" @click="shown[i] = !isOpen(i)">
        <Icon :name="isOpen(i) ? 'chevron-down' : 'chevron-right'" :size="12" class="shrink-0 text-dim" />
        <span v-if="r.status" class="w-3 shrink-0 text-center font-mono" :class="TONE[statusStyle(r.status).tone]">{{ statusStyle(r.status).icon }}</span>
        <span class="min-w-0 flex-1 truncate font-medium">{{ title(i) }}</span>
        <span v-if="r.status" class="shrink-0 text-dim">{{ statusLabel(r.status) }}</span>
        <span v-if="r.execution" class="hidden max-w-[45%] shrink-0 truncate font-mono text-caption text-dim sm:inline" :title="r.execution">{{ r.execution }}</span>
      </button>
      <div v-if="isOpen(i) && r.markdown" class="px-4 pb-3 text-control select-text">
        <Markdown compact :text="r.markdown" />
      </div>
      <p v-else-if="isOpen(i)" class="px-4 pb-2 text-meta text-dim">{{ t('No report yet', '还没有报告') }}</p>
    </div>
  </div>
</template>
