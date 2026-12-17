<script setup lang="ts">
import { computed } from 'vue'
import type { ToolCardProps } from '@/ext'
import { t } from '@/lib/i18n'
import { Icon } from '@/ui'
import ToolFrame from '@/ui/ToolFrame.vue'
import ToolDetailLoad from '@/ui/ToolDetailLoad.vue'
import { inspectTool } from '@/stores/ui'
import { summary } from './sections'
import ToolDetailPage from './ToolDetailPage.vue'

/**
 * A one-line card for ask_question, update_plan, the web tools and
 * obs_recall: name, what it asked for and its state. The details page holds
 * everything else. A plan card can be unfolded to list its first steps; like
 * every tool card it starts folded (the user's choice is kept per tab).
 */
const props = defineProps<ToolCardProps>()
const { open, toggle } = usePlanFold(props)
const ICONS: Record<string, string> = {
  ask_question: 'question',
  update_plan: 'check',
  web_search: 'search',
  fetch_content: 'external',
  source_check: 'search',
  get_search_content: 'search',
  obs_recall: 'history',
}
const status = computed(() => (props.item.running ? 'running' : props.item.error ? 'error' : props.item.hasResult ? 'done' : 'none'))
const text = computed(() => summary(props.item))
// From a read-only recording (a Worker task page) the details page opens on
// top, so Back returns to the recording; from a session it replaces the pages.
const view = () => inspectTool(props, summary(props.item), ToolDetailPage)
const steps = computed(() => {
  if (props.item.toolName !== 'update_plan') return []
  const d = props.item.details as { plan?: unknown } | null
  const a = props.item.arguments as { steps?: unknown } | null
  const plan = Array.isArray(d?.plan) ? d.plan : Array.isArray(a?.steps) ? a.steps : []
  return plan.slice(0, 8).map((s) => {
    const o = (s ?? {}) as { goal?: unknown; status?: unknown }
    return { goal: typeof o.goal === 'string' ? o.goal : '', status: typeof o.status === 'string' ? o.status : '' }
  })
})

const foldable = computed(() => steps.value.length > 0 || (props.item.toolSummary && props.item.toolName === 'update_plan'))
</script>

<script lang="ts">
import { cardFold, foldChoices } from '@/ui/folds'

const usePlanFold = cardFold(foldChoices(Infinity), false)
</script>

<template>
  <ToolFrame
    :name="item.toolName" :icon="ICONS[item.toolName ?? ''] ?? 'tool'" :status="status"
    :open="foldable ? open : undefined"
    :title="foldable ? (open ? t('Fold', '折叠') : t('Unfold', '展开')) : t('View details', '查看详情')"
    @toggle="toggle" @view="view"
  >
    <template #summary>
      <span v-if="text" class="min-w-0 flex-1 truncate text-meta text-muted">{{ text }}</span>
      <span v-else class="flex-1" />
    </template>
    <ToolDetailLoad v-if="open && foldable && item.toolSummary" :item="item" :tab="tab" />
    <ul v-else-if="steps.length && open" class="space-y-0.5 px-3 py-2 text-meta" data-testid="plan-steps">
      <li v-for="(s, i) in steps" :key="i" class="flex min-w-0 items-center gap-2">
        <span class="flex w-4 shrink-0 justify-center" :data-step="s.status">
          <Icon v-if="s.status === 'completed'" name="check" :size="12" class="text-success" />
          <span v-else-if="s.status === 'in_progress'" class="size-1.5 rounded-full bg-accent" />
          <span v-else class="size-1.5 rounded-full border border-dim" />
        </span>
        <span class="min-w-0 truncate" :class="s.status === 'completed' && 'text-dim'">{{ s.goal }}</span>
      </li>
    </ul>
  </ToolFrame>
</template>
