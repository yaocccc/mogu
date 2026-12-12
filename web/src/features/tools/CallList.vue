<script setup lang="ts">
import { computed } from 'vue'
import { statusLabels, t } from '@/lib/i18n'
import { callState, seconds, taskCount } from '@/lib/codemode'
import { oneLine, truncate } from '@/lib/format'
import { Icon, Spinner } from '@/ui'
import type { CodemodeCall } from './util'
import { isWorkerCall, workerCallInfo } from './workercall'

/**
 * Tool calls made by a codemode script, newest last; `limit` keeps the last
 * ones. worker() calls are named by what they do (tasks started, or the
 * batch continued or cancelled) instead of their cut argument text.
 */
const props = withDefaults(defineProps<{ calls: CodemodeCall[]; limit?: number }>(), { limit: 0 })
const shown = computed(() => (props.limit > 0 ? props.calls.slice(-props.limit) : props.calls))
const hidden = computed(() => props.calls.length - shown.value.length)

const state = (c: CodemodeCall) => callState(c, true)

/** The plain-text label of a worker() call. */
function workerLabel(c: CodemodeCall): string {
  const w = workerCallInfo(c.args)
  if (w.cancel) return t('cancel batch', '取消批次')
  if (w.batchId && !w.tasks) return t('wait for batch', '等待批次')
  const parts: string[] = []
  if (w.tasks) parts.push(taskCount(w.tasks, w.atLeast, w.modes.map(oneLine)))
  else if (w.atLeast) parts.push(t('tasks', '任务'))
  if (w.titles.length) parts.push(w.titles[0] + (w.titles.length > 1 ? ' …' : ''))
  return parts.join(' · ')
}
const label = statusLabels({ cancelled: '已取消' })
function statusText(c: CodemodeCall) {
  const s = state(c)
  return label(s === 'error' ? 'failed' : s === 'done' ? 'returned' : s)
}
</script>

<template>
  <ul class="space-y-0.5 px-3 py-2 font-mono text-meta" data-testid="call-list">
    <li v-if="hidden" class="text-caption text-dim">… {{ t(hidden + ' earlier calls', '更早的 ' + hidden + ' 次调用') }}</li>
    <li
      v-for="(c, i) in shown"
      :key="i"
      class="flex min-w-0 items-center gap-2"
      :data-testid="isWorkerCall(c.name) ? 'call-worker' : undefined"
      :data-status="state(c)"
    >
      <span class="flex w-4 shrink-0 justify-center">
        <Spinner v-if="state(c) === 'running'" class="text-accent" />
        <Icon v-else-if="state(c) === 'error'" name="alert" :size="12" class="text-danger" />
        <Icon v-else-if="state(c) === 'cancelled'" name="stop" :size="11" class="text-dim" />
        <Icon v-else name="check" :size="12" class="text-success" />
      </span>
      <template v-if="isWorkerCall(c.name)">
        <span class="shrink-0 rounded bg-accent-soft px-1 font-medium text-accent">worker</span>
        <span class="min-w-0 flex-1 truncate font-sans text-fg" :title="c.args">{{ truncate(oneLine(workerLabel(c)), 160) }}</span>
        <span class="shrink-0 font-sans text-caption" :class="state(c) === 'error' ? 'text-danger' : 'text-dim'">{{ statusText(c) }}</span>
      </template>
      <template v-else>
        <span class="shrink-0 font-medium">{{ c.name }}</span>
        <span class="min-w-0 flex-1 truncate text-muted" :title="c.args">{{ truncate(oneLine(c.args), 160) }}</span>
      </template>
      <span v-if="c.error" class="max-w-[40%] truncate text-danger" :title="c.error">{{ oneLine(c.error) }}</span>
      <span v-if="seconds(c.durationMs)" class="shrink-0 text-caption text-dim tabular-nums">{{ seconds(c.durationMs) }}</span>
    </li>
  </ul>
</template>
