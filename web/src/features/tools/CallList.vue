<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/lib/i18n'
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

function state(c: CodemodeCall): 'running' | 'error' | 'cancelled' | 'done' {
  const s = c.status.toLowerCase()
  if (s === 'cancelled' || s === 'canceled') return 'cancelled'
  if (c.error || s === 'error' || s === 'failed') return 'error'
  if (s === 'running' || s === 'pending' || s === 'started') return 'running'
  return 'done'
}
function seconds(ms?: number): string {
  if (ms === undefined || ms < 0) return ''
  return ms < 1000 ? Math.round(ms) + 'ms' : (ms / 1000).toFixed(1) + 's'
}

/** The plain-text label of a worker() call. */
function workerLabel(c: CodemodeCall): string {
  const w = workerCallInfo(c.args)
  if (w.cancel) return t('cancel batch', '取消批次') + (w.batchId ? ' ' + w.batchId : '')
  if (w.batchId && !w.tasks) return t('wait for batch', '等待批次') + ' ' + w.batchId
  const parts: string[] = []
  if (w.tasks) {
    const n = (w.atLeast ? '≥' : '') + w.tasks
    parts.push(t(n + (w.tasks === 1 && !w.atLeast ? ' task' : ' tasks'), n + ' 个任务'))
  } else if (w.atLeast) parts.push(t('tasks', '任务'))
  if (w.titles.length) parts.push(w.titles[0] + (w.titles.length > 1 ? ' …' : ''))
  return parts.join(' · ')
}
function statusText(c: CodemodeCall): string {
  const s = state(c)
  if (s === 'running') return t('running', '运行中')
  if (s === 'error') return t('failed', '失败')
  if (s === 'cancelled') return t('cancelled', '已取消')
  return t('returned', '已返回')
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
