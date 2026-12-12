<script setup lang="ts">
import { tokenBadge } from '@/lib/format'
import { computed, provide } from 'vue'
import type { Item } from '@/protocol/types'
import type { Tab } from '@/stores/sessions'
import { toolContent } from '@/stores/sessionHistory'
import { resolveToolCard } from '@/ext'
import { t } from '@/lib/i18n'
import { Icon, Spinner } from '@/ui'
import { groupState, toolCounts } from './blocks'
import { clearExpanded, isExpanded, setExpanded } from './folds'
import { TOOL_FOLD_KEY, useAutoOpen, type ToolFold } from './autofold'

/**
 * Tool calls of one message. A single call is shown as its card; several
 * get a one-line header ("3 calls · 2 read 1 bash ≈1.2k") and start folded.
 * While an edit, write or worker call runs the group opens so it is seen,
 * and folds again a few seconds after it ends (see autofold.ts); a fold
 * choice of the user made while it runs is kept. Read-only recordings never
 * open anything by themselves.
 */
const props = defineProps<{ id: string; items: Item[]; tab: Tab | null; session: string; readonly: boolean }>()
const cards = computed(() => props.items.map(toolContent))
const state = computed(() => groupState(props.items))
const counts = computed(() => toolCounts(props.items))

/** Fold choices are kept per tab (or session), then per block. */
const scope = computed(() => (props.tab?.id || props.session || (props.readonly ? 'readonly' : '')) + '|')
const key = computed(() => scope.value + props.id)

const auto = useAutoOpen(
  () => props.items,
  () => !props.readonly,
  () => clearExpanded(key.value),
)
const open = computed(() => isExpanded(key.value, auto.any()))

const fold: ToolFold = {
  auto: (id: string) => auto.isOpen(id),
  get scope() {
    return scope.value
  },
}
provide(TOOL_FOLD_KEY, fold)
</script>

<template>
  <div class="my-2" data-testid="tool-group" :data-count="items.length">
    <template v-if="items.length === 1">
      <component :is="resolveToolCard(cards[0])?.card" v-if="resolveToolCard(cards[0])" :item="cards[0]" :tab="tab" :session="session" :readonly="readonly" />
      <div v-else class="rounded-card border border-line px-3 py-2 font-mono text-meta text-muted">{{ items[0].toolName }}</div>
    </template>
    <template v-else>
      <!-- The same header line as a tool card (see tools/ToolShell.vue): the
           whole line folds; a failure stays visible while folded. -->
      <button
        class="flex h-row w-full min-w-0 items-center gap-2 overflow-hidden rounded-card border bg-hover/40 px-2.5 text-left text-ui transition-colors hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-focus"
        :class="state.failed ? 'border-danger/50' : 'border-line'"
        :aria-expanded="open"
        data-testid="tool-group-toggle"
        :data-failed="state.failed ? 'true' : undefined"
        @click="setExpanded(key, !open)"
      >
        <Icon :name="open ? 'chevron-down' : 'chevron-right'" :size="12" class="shrink-0 text-dim" />
        <Icon name="tool" :size="14" class="shrink-0" :class="state.failed ? 'text-danger' : 'text-muted'" />
        <span class="shrink-0 whitespace-nowrap font-medium">{{ t(items.length + ' calls', items.length + ' 次调用') }}</span>
        <span class="min-w-0 flex-1 truncate font-mono text-meta text-muted" data-testid="tool-group-counts">
          <template v-for="([name, n], i) in counts" :key="name"><template v-if="i"> · </template>{{ n }} {{ name }}</template>
        </span>
        <span v-if="tokenBadge(state.tokens)" class="hidden shrink-0 whitespace-nowrap font-mono text-caption text-dim tabular-nums sm:inline">{{ tokenBadge(state.tokens) }}</span>
        <span v-if="state.failed" class="shrink-0 whitespace-nowrap text-caption font-medium text-danger">{{ t(state.failed + ' failed', state.failed + ' 个失败') }}</span>
        <span class="flex w-4 shrink-0 justify-center">
          <Spinner v-if="state.running" class="text-accent" />
          <Icon v-else-if="state.failed" name="alert" :size="14" class="text-danger" />
          <Icon v-else-if="state.interrupted" name="stop" :size="12" class="text-dim" />
          <Icon v-else name="check" :size="14" class="text-success" />
        </span>
      </button>
      <div v-if="open" class="mt-1.5 ml-2 space-y-1.5 border-l border-line pl-3" data-testid="tool-group-body">
        <template v-for="it in cards" :key="it.id">
          <component :is="resolveToolCard(it)?.card" v-if="resolveToolCard(it)" :item="it" :tab="tab" :session="session" :readonly="readonly" />
          <div v-else class="rounded-card border border-line px-3 py-2 font-mono text-meta text-muted">{{ it.toolName }}</div>
        </template>
      </div>
    </template>
  </div>
</template>
