<script setup lang="ts">
import { computed } from 'vue'
import { t } from '@/lib/i18n'
import { Icon, Markdown } from '@/ui'
import { activitySteps, statusLabel, statusStyle, type WorkerTask } from './model'
import { reasonText } from './poller'
import { briefResult } from './brief'

/**
 * The fallback when a task's recording cannot be read: the task as the
 * batch saved it (contract fields, activity, result), clearly labelled as
 * a brief, not a reconstructed conversation.
 */
const props = defineProps<{ task: WorkerTask | null; reason: string }>()
const steps = computed(() => (props.task ? activitySteps(props.task, Number.MAX_SAFE_INTEGER) : null))
const result = computed(() => (props.task ? briefResult(props.task) : ''))
const fields = computed(() => {
  const c = props.task
  if (!c) return []
  return [
    { label: t('Status', '状态'), value: c.status ? statusLabel(c.status) : '' },
    { label: t('Mode', '模式'), value: c.mode },
    { label: t('Preset', '档位'), value: c.preset },
    { label: t('Model', '模型'), value: c.model },
    { label: t('Phase', '阶段'), value: c.phase },
  ].filter((f) => f.value)
})
const TONE: Record<string, string> = { success: 'text-success', warning: 'text-warning', danger: 'text-danger', muted: 'text-dim' }
</script>

<template>
  <div class="space-y-4 p-4 text-control select-text" data-testid="worker-brief">
    <div class="rounded-control border border-warning/30 bg-warning-soft px-3 py-2">
      <div class="flex items-center gap-1.5 text-meta font-medium text-warning">
        <Icon name="info" :size="13" /> {{ t('Brief details · full session record unavailable', '简要详情 · 完整会话记录不可用') }}
      </div>
      <p class="mt-1 text-meta text-muted" data-testid="worker-reason">{{ reasonText(reason) }}</p>
    </div>

    <template v-if="task">
      <section v-if="task.title" class="space-y-1">
        <h3 class="text-caption font-semibold tracking-wider text-dim uppercase">{{ t('Task', '任务') }}</h3>
        <p class="break-words">{{ task.title }}</p>
      </section>
      <section v-if="task.objective" class="space-y-1">
        <h3 class="text-caption font-semibold tracking-wider text-dim uppercase">{{ t('Objective', '目标') }}</h3>
        <Markdown compact :text="task.objective" />
      </section>
      <dl v-if="fields.length" class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-meta">
        <template v-for="f in fields" :key="f.label">
          <dt class="text-dim">{{ f.label }}</dt>
          <dd class="min-w-0 break-words font-mono">{{ f.value }}</dd>
        </template>
      </dl>
      <section v-if="steps && steps.steps.length" class="space-y-1">
        <h3 class="text-caption font-semibold tracking-wider text-dim uppercase">{{ t('Activity', '活动') }}</h3>
        <ul class="space-y-0.5 text-meta">
          <li v-for="(s, i) in steps.steps" :key="i" class="flex min-w-0 gap-1.5">
            <template v-if="s.kind === 'thinking'">
              <span class="text-warning">!</span><span class="break-words text-muted">{{ s.text }}</span>
            </template>
            <template v-else>
              <span class="font-mono" :class="TONE[statusStyle(s.status).tone]">{{ statusStyle(s.status).icon }}</span>
              <span class="shrink-0 font-mono">{{ s.text }}</span>
              <span class="min-w-0 break-words text-muted">{{ s.detail }}</span>
            </template>
          </li>
        </ul>
      </section>
      <section v-if="result" class="space-y-1">
        <h3 class="text-caption font-semibold tracking-wider text-dim uppercase">{{ t('Result', '结果') }}</h3>
        <Markdown compact :text="result" />
      </section>
    </template>
    <p v-else class="text-meta text-dim">{{ t('This task is no longer in the batch', '批次中已没有该任务') }}</p>
  </div>
</template>
