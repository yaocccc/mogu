<script setup lang="ts">
import { computed, inject, reactive } from 'vue'
import type { ToolCardProps } from '@/ext'
import { openToolPage } from './open'
import { t } from '@/lib/i18n'
import { Icon, Spinner } from '@/ui'
import { summary } from './sections'

/**
 * A one-line card for ask_question, update_plan, the web tools and
 * obs_recall: name, what it asked for and its state. The details page holds
 * everything else. A plan card can be unfolded to list its first steps; like
 * every tool card it starts folded (the user's choice is kept per tab).
 */
const props = defineProps<ToolCardProps>()
const ctx = inject<{ auto(id: string): boolean; scope: string }>('mogu:tool-fold', { auto: () => false, scope: '' })
const foldKey = computed(() => (ctx.scope || (props.tab?.id || props.session || (props.readonly ? 'readonly' : '')) + '|') + props.item.id)
const open = computed(() => folds[foldKey.value] ?? false)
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

function view() {
  openToolPage(props)
}
</script>

<script lang="ts">
/** Unfolded plan cards, by "<tab or session>|<item id>". */
const folds = reactive<Record<string, boolean>>({})
</script>

<template>
  <div
    class="overflow-hidden rounded-xl border bg-surface"
    :class="status === 'error' ? 'border-danger/40' : 'border-line'"
    :data-tool="item.toolName"
    :data-status="status"
    data-testid="tool-card"
  >
    <div class="flex items-center gap-2 px-3 py-1.5 text-[13px]">
      <button
        v-if="steps.length"
        class="-ml-1 flex shrink-0 items-center rounded p-0.5 text-dim hover:bg-hover hover:text-fg"
        :aria-expanded="open"
        :aria-label="open ? t('Fold', '折叠') : t('Unfold', '展开')"
        data-testid="tool-toggle"
        @click="folds[foldKey] = !open"
      >
        <Icon :name="open ? 'chevron-down' : 'chevron-right'" :size="13" />
      </button>
      <Icon :name="ICONS[item.toolName ?? ''] ?? 'tool'" :size="14" class="shrink-0" :class="status === 'error' ? 'text-danger' : 'text-dim'" />
      <span class="shrink-0 font-mono font-medium">{{ item.toolName }}</span>
      <span v-if="text" class="min-w-0 truncate text-muted">{{ text }}</span>
      <span class="ml-auto flex shrink-0 items-center gap-1.5">
        <span v-if="status === 'error'" class="text-[11px] font-medium text-danger" data-testid="tool-failed">{{ t('Failed', '失败') }}</span>
        <Spinner v-if="status === 'running'" class="text-warning" />
        <Icon v-else-if="status === 'error'" name="alert" :size="13" class="text-danger" :title="t('Failed', '失败')" />
        <Icon v-else-if="status === 'done'" name="check" :size="13" class="text-success" />
        <button
          class="flex items-center gap-1 rounded-md px-1.5 py-0.5 text-xs text-dim hover:bg-hover hover:text-fg"
          :title="t('View details', '查看详情')"
          data-testid="tool-view"
          @click="view"
        >
          {{ t('View', '查看') }} <Icon name="external" :size="12" />
        </button>
      </span>
    </div>
    <ul v-if="steps.length && open" class="space-y-0.5 border-t border-line px-3 py-2 text-xs" data-testid="tool-body">
      <li v-for="(s, i) in steps" :key="i" class="flex min-w-0 gap-2">
        <span :class="s.status === 'completed' ? 'text-success' : s.status === 'in_progress' ? 'text-warning' : 'text-dim'">{{
          s.status === 'completed' ? '✓' : s.status === 'in_progress' ? '●' : '○'
        }}</span>
        <span class="min-w-0 truncate" :class="s.status === 'completed' && 'text-dim'">{{ s.goal }}</span>
      </li>
    </ul>
  </div>
</template>
