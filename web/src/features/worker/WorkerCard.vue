<script setup lang="ts">
import { computed } from 'vue'
import ToolFrame from '@/ui/ToolFrame.vue'
import type { ToolCardProps } from '@/ext'
import { t } from '@/lib/i18n'
import { compactNumber, countByKind, oneLine, toolPreview } from '@/lib/format'
import ToolDetailLoad from '@/ui/ToolDetailLoad.vue'
import { Icon, Spinner } from '@/ui'
import { activitySteps, TONE, batchResult, overallStatus, runtimeLine, statusLabel, statusStyle, taskOutcome, workerView, type WorkerTask } from './model'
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
const meta = computed(() => props.item.estimatedTokens ? '≈' + compactNumber(props.item.estimatedTokens) : '')
const summary = computed(() => {
  const { tasks, batchId } = view.value
  const modes = countByKind(tasks.map((task) => oneLine(task.mode)))
  const batch = batchId && 'batch ' + oneLine(batchId).slice(0, 8)
  const count = tasks.length ? modes || t(tasks.length + ' tasks', tasks.length + ' 个任务') : ''
  const label = props.item.toolSummary ? toolPreview(props.item) : [batch, count].filter(Boolean).join(' · ')
  // The shared frame already labels failed calls.
  return [label, overall.value !== 'failed' && statusLabel(overall.value)].filter(Boolean).join(' · ')
})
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

/** Status icons (as on every tool header): the glyph of statusStyle by tone. */
function statusIcon(status: string): { name: string; size: number } {
  const tone = statusStyle(status).tone
  if (tone === 'success') return { name: 'check', size: 14 }
  if (tone === 'danger' || tone === 'warning') return { name: 'alert', size: 14 }
  if (status === 'queued') return { name: 'clock', size: 12 }
  return { name: 'stop', size: 12 }
}
const frameStatus = computed(() => overall.value === 'failed' ? 'error' : overall.value === 'running' ? 'running' : head.value.tone === 'success' ? 'done' : 'none')

function open(task: WorkerTask) {
  openTask({ item: props.item, task, session: props.session, nested: props.readonly })
}
</script>

<template>
  <!-- The shared tool frame (as codemode); tasks are its indented sub-list. -->
  <ToolFrame
    name="worker" icon="cpu" :status="frameStatus" :status-title="statusLabel(overall)"
    :open="fold.open.value" :meta="meta" no-view toggle-testid="worker-toggle" body-testid="worker-body"
    data-tool="worker" data-testid="worker-card" :data-status="overall"
    @toggle="fold.toggle()"
  >
    <template #summary>
      <span class="min-w-0 flex-1 truncate font-mono text-meta text-muted">{{ summary }}</span>
    </template>
    <template #status>
      <Spinner v-if="overall === 'running'" />
      <Icon v-else :name="statusIcon(overall).name" :size="statusIcon(overall).size" :class="TONE[head.tone]" />
    </template>

    <ToolDetailLoad v-if="fold.open.value && item.toolSummary" :item="item" :tab="tab" :automatic="fold.automatic.value" />
    <template v-else-if="fold.open.value">
      <p v-for="(e, i) in view.errors" :key="'e' + i" class="truncate px-3 pt-2 text-meta text-danger" :title="e">{{ t('Control error: ', '控制错误：') }}{{ e }}</p>
      <ul v-if="taskRows.length" class="space-y-0.5 px-3 py-2 font-mono text-meta" data-testid="worker-tasks">
        <li v-for="{ task, line, runtime, style } in taskRows" :key="task.position">
          <button
            class="group flex w-full min-w-0 items-center gap-2 rounded-control max-md:py-0.5 text-left transition-colors hover:bg-hover focus-visible:bg-hover focus-visible:outline-none"
            :title="t('Open this task’s conversation', '打开该任务的会话')"
            data-testid="worker-task"
            :data-task="task.index"
            :data-status="task.status"
            @click="open(task)"
          >
            <span class="flex w-4 shrink-0 justify-center" :title="statusLabel(task.status)">
              <Spinner v-if="task.status === 'running'" />
              <Icon v-else :name="statusIcon(task.status).name" :size="Math.min(12, statusIcon(task.status).size)" :class="TONE[style.tone]" />
            </span>
            <span class="min-w-0 max-w-[45%] shrink-0 truncate font-sans font-medium text-fg" :title="task.title || task.objective">{{ task.title || task.objective || task.mode || t('task', '任务') }}</span>
            <span class="min-w-0 flex-1 truncate font-sans text-muted" :class="task.status === 'failed' && 'text-danger'" data-testid="worker-task-line">{{ line }}</span>
            <span v-if="runtime" class="hidden shrink-0 whitespace-nowrap text-caption text-dim tabular-nums sm:inline">{{ runtime }}</span>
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
    </template>
  </ToolFrame>
</template>
