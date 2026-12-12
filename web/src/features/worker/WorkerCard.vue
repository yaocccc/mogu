<script setup lang="ts">
import { computed } from 'vue'
import type { ToolCardProps } from '@/ext'
import { t } from '@/lib/i18n'
import { compactNumber, countByKind, oneLine, toolPreview } from '@/lib/format'
import ToolDetailLoad from '@/ui/ToolDetailLoad.vue'
import { Icon, Spinner } from '@/ui'
import { activitySteps, batchResult, overallStatus, runtimeLine, statusLabel, statusStyle, taskOutcome, workerView, type WorkerTask } from './model'
import { openTask } from './open'
import { useWorkerFold } from './fold'

/**
 * A Worker batch. Folded (the default) it is one line: the tasks by mode ("2 executor") and the status. It opens by itself while the batch runs and folds again a few
 * seconds after it ends. Unfolded, every task is one line: status, title,
 * what it is doing now (or the first line of its result) and its usage; a
 * row opens the task's own conversation, read-only, in the details pane.
 * Everything shown is plain text.
 */
const props = defineProps<ToolCardProps>()
const view = computed(() => workerView(props.item))
const overall = computed(() => {
  if (props.item.toolSummary) return props.item.error ? 'failed' : props.item.hasResult ? 'completed' : 'unknown'
  return overallStatus(props.item, view.value)
})
const head = computed(() => statusStyle(overall.value))
const fold = useWorkerFold(props)
const results = computed(() => {
  const r = view.value.result
  if (!view.value.tasks.length || r?.summary != null || r?.error != null || r?.validation_errors != null) return batchResult(r)
  return []
})

/** What a task is doing now, else the first line of its result or progress. */
function now(task: WorkerTask): string {
  const steps = activitySteps(task, 1)
  if (task.status === 'running' && steps.steps.length) {
    const s = steps.steps[steps.steps.length - 1]
    return oneLine([s.text, s.detail].filter(Boolean).join(' '))
  }
  const outcome = taskOutcome(task, steps.total > 0)
  return oneLine(outcome.summary[0] ?? outcome.progress[0] ?? '')
}

const taskRows = computed(() =>
  view.value.tasks.map((task) => ({ task, line: now(task), runtime: runtimeLine(task, view.value.now), style: statusStyle(task.status) })),
)

const TONE: Record<string, string> = { success: 'text-success', warning: 'text-warning', danger: 'text-danger', muted: 'text-dim' }
/** Status icons (as on every tool header): the glyph of statusStyle by tone. */
function statusIcon(status: string): { name: string; size: number } {
  const tone = statusStyle(status).tone
  if (tone === 'success') return { name: 'check', size: 14 }
  if (tone === 'danger' || tone === 'warning') return { name: 'alert', size: 14 }
  if (status === 'queued') return { name: 'clock', size: 12 }
  return { name: 'stop', size: 12 }
}
const failed = computed(() => overall.value === 'failed' || props.item.error)

function open(task: WorkerTask) {
  openTask({ item: props.item, task, session: props.session, nested: props.readonly })
}
</script>

<template>
  <div
    class="overflow-hidden rounded-card border bg-surface"
    :class="failed ? 'border-danger/50' : 'border-line'"
    data-tool="worker"
    data-testid="worker-card"
    :data-status="overall"
    :data-open="fold.open.value ? 'true' : 'false'"
  >
    <!-- The shared tool header line (see tools/ToolShell.vue). -->
    <button
      class="flex h-row w-full min-w-0 items-center gap-2 bg-hover/40 px-2.5 text-left text-ui transition-colors hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus"
      :aria-expanded="fold.open.value"
      data-testid="worker-toggle"
      @click="fold.toggle"
    >
      <Icon :name="fold.open.value ? 'chevron-down' : 'chevron-right'" :size="12" class="shrink-0 text-dim" />
      <Icon name="cpu" :size="14" class="shrink-0" :class="failed ? 'text-danger' : 'text-muted'" />
      <span class="shrink-0 whitespace-nowrap font-mono font-medium" :class="failed && 'text-danger'">worker</span>
      <span class="min-w-0 flex-1 truncate font-mono text-meta text-muted">
        <template v-if="item.toolSummary">{{ toolPreview(item) }} · </template>
        <template v-else-if="view.tasks.length">{{ countByKind(view.tasks.map((x) => oneLine(x.mode))) || t(view.tasks.length + ' tasks', view.tasks.length + ' 个任务') }} · </template><span :class="failed && 'font-medium text-danger'">{{ statusLabel(overall) }}</span>
      </span>
      <span v-if="item.estimatedTokens" class="hidden shrink-0 whitespace-nowrap font-mono text-caption text-dim tabular-nums sm:inline">≈{{ compactNumber(item.estimatedTokens) }}</span>
      <span class="flex w-4 shrink-0 justify-center" :title="statusLabel(overall)">
        <Spinner v-if="overall === 'running'" class="text-accent" />
        <Icon v-else :name="statusIcon(overall).name" :size="statusIcon(overall).size" :class="TONE[head.tone]" />
      </span>
    </button>

    <ToolDetailLoad v-if="fold.open.value && item.toolSummary" :item="item" :tab="tab" :automatic="fold.automatic.value" />
    <div v-else-if="fold.open.value" class="border-t border-line" data-testid="worker-body">
      <p v-for="(e, i) in view.errors" :key="'e' + i" class="truncate px-3 pt-2 text-meta text-danger" :title="e">{{ t('Control error: ', '控制错误：') }}{{ e }}</p>
      <ul class="divide-y divide-line">
        <li v-for="{ task, line, runtime, style } in taskRows" :key="task.position">
          <button
            class="group flex h-row w-full min-w-0 items-center gap-2 px-2.5 text-left text-ui transition-colors hover:bg-hover focus-visible:bg-hover focus-visible:outline-none"
            :title="t('Open this task’s conversation', '打开该任务的会话')"
            data-testid="worker-task"
            :data-task="task.index"
            :data-status="task.status"
            @click="open(task)"
          >
            <span class="flex w-4 shrink-0 justify-center" :title="statusLabel(task.status)">
              <Spinner v-if="task.status === 'running'" class="text-accent" />
              <Icon v-else :name="statusIcon(task.status).name" :size="statusIcon(task.status).size" :class="TONE[style.tone]" />
            </span>
            <span class="min-w-0 max-w-[45%] shrink-0 truncate font-medium" :title="task.title || task.objective">{{ task.title || task.objective || task.mode || t('task', '任务') }}</span>
            <span class="min-w-0 flex-1 truncate text-meta text-muted" :class="task.status === 'failed' && 'text-danger'" data-testid="worker-task-line">{{ line }}</span>
            <span v-if="runtime" class="hidden shrink-0 whitespace-nowrap font-mono text-caption text-dim tabular-nums sm:inline">{{ runtime }}</span>
            <Icon name="external" :size="12" class="shrink-0 text-dim opacity-60 group-hover:text-accent group-hover:opacity-100" />
          </button>
        </li>
      </ul>
      <div v-if="results.length" class="space-y-1 border-t border-line px-3 py-1.5 text-meta">
        <p v-for="r in results" :key="r.label" class="line-clamp-2 break-words">
          <span class="font-medium text-accent">{{ r.label }}</span> · {{ r.lines.join(' · ') }}
        </p>
      </div>
      <p v-if="!view.authoritative && view.text" class="line-clamp-3 whitespace-pre-wrap break-words px-3 py-1.5 text-meta">{{ view.text }}</p>
      <p v-if="!view.tasks.length && !results.length && !view.text" class="px-3 py-1.5 text-meta text-dim">{{ t('No task details available', '没有任务详情') }}</p>
    </div>
  </div>
</template>
