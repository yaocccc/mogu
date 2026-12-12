<script setup lang="ts">
import { computed, inject, reactive } from 'vue'
import type { ToolCardProps } from '@/ext'
import { openToolPage } from './open'
import { t } from '@/lib/i18n'
import { Icon, Spinner } from '@/ui'
import ToolDetailLoad from '@/ui/ToolDetailLoad.vue'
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

const foldable = computed(() => steps.value.length > 0 || (props.item.toolSummary && props.item.toolName === 'update_plan'))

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
    class="overflow-hidden rounded-card border bg-surface"
    :class="status === 'error' ? 'border-danger/50' : 'border-line'"
    :data-tool="item.toolName"
    :data-status="status"
    :data-open="foldable ? (open ? 'true' : 'false') : undefined"
    data-testid="tool-card"
  >
    <!-- The shared tool header line (see tools/ToolShell.vue). A plan folds
         from anywhere on the line; the other cards open their details. -->
    <div class="relative flex h-row items-center gap-2 bg-hover/40 px-2.5 text-ui transition-colors hover:bg-hover" data-testid="tool-head">
      <button
        class="flex min-w-0 flex-1 items-center gap-2 text-left after:absolute after:inset-0 focus-visible:outline-none focus-visible:after:ring-2 focus-visible:after:ring-inset focus-visible:after:ring-focus"
        :aria-expanded="foldable ? open : undefined"
        :title="foldable ? (open ? t('Fold', '折叠') : t('Unfold', '展开')) : t('View details', '查看详情')"
        :data-testid="foldable ? 'tool-toggle' : undefined"
        @click="foldable ? (folds[foldKey] = !open) : view()"
      >
        <Icon v-if="foldable" :name="open ? 'chevron-down' : 'chevron-right'" :size="12" class="shrink-0 text-dim" />
        <span v-else class="w-3 shrink-0" />
        <Icon :name="ICONS[item.toolName ?? ''] ?? 'tool'" :size="14" class="shrink-0" :class="status === 'error' ? 'text-danger' : 'text-muted'" />
        <span class="shrink-0 whitespace-nowrap font-mono font-medium" :class="status === 'error' && 'text-danger'">{{ item.toolName }}</span>
        <span v-if="text" class="min-w-0 flex-1 truncate text-meta text-muted">{{ text }}</span>
        <span v-else class="flex-1" />
      </button>
      <span v-if="status === 'error'" class="shrink-0 whitespace-nowrap text-caption font-medium text-danger" data-testid="tool-failed">{{ t('Failed', '失败') }}</span>
      <span class="flex w-4 shrink-0 justify-center">
        <Spinner v-if="status === 'running'" class="text-accent" />
        <Icon v-else-if="status === 'error'" name="alert" :size="14" class="text-danger" :title="t('Failed', '失败')" />
        <Icon v-else-if="status === 'done'" name="check" :size="14" class="text-success" />
        <Icon v-else name="stop" :size="12" class="text-dim" />
      </span>
      <button
        class="relative z-10 -mr-1 flex shrink-0 items-center gap-0.5 rounded-control px-1.5 py-0.5 text-meta text-dim hover:bg-hover hover:text-fg"
        :title="t('View details', '查看详情')"
        data-testid="tool-view"
        @click.stop="view"
      >
        <span class="hidden whitespace-nowrap sm:inline">{{ t('View', '查看') }}</span>
        <Icon name="external" :size="12" />
      </button>
    </div>
    <ToolDetailLoad v-if="open && foldable && item.toolSummary" :item="item" :tab="tab" />
    <ul v-else-if="steps.length && open" class="space-y-0.5 border-t border-line px-3 py-2 text-meta" data-testid="tool-body">
      <li v-for="(s, i) in steps" :key="i" class="flex min-w-0 items-center gap-2">
        <span class="flex w-4 shrink-0 justify-center" :data-step="s.status">
          <Icon v-if="s.status === 'completed'" name="check" :size="12" class="text-success" />
          <span v-else-if="s.status === 'in_progress'" class="size-1.5 rounded-full bg-accent" />
          <span v-else class="size-1.5 rounded-full border border-dim" />
        </span>
        <span class="min-w-0 truncate" :class="s.status === 'completed' && 'text-dim'">{{ s.goal }}</span>
      </li>
    </ul>
  </div>
</template>
