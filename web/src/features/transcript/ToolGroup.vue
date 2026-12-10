<script setup lang="ts">
import { tokenBadge } from '@/lib/format'
import { computed, provide } from 'vue'
import type { Item } from '@/protocol/types'
import type { Tab } from '@/stores/sessions'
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
      <component :is="resolveToolCard(items[0])?.card" v-if="resolveToolCard(items[0])" :item="items[0]" :tab="tab" :session="session" :readonly="readonly" />
      <div v-else class="rounded-lg border border-line px-3 py-2 font-mono text-xs text-muted">{{ items[0].toolName }}</div>
    </template>
    <template v-else>
      <button
        class="flex w-full min-w-0 items-center gap-2 rounded-lg px-1.5 py-1 text-left text-xs hover:bg-hover"
        :aria-expanded="open"
        data-testid="tool-group-toggle"
        :data-failed="state.failed ? 'true' : undefined"
        @click="setExpanded(key, !open)"
      >
        <Icon :name="open ? 'chevron-down' : 'chevron-right'" :size="13" class="shrink-0 text-dim" />
        <Icon name="tool" :size="13" class="shrink-0" :class="state.failed ? 'text-danger' : 'text-muted'" />
        <span class="shrink-0 whitespace-nowrap font-medium">{{ t(items.length + ' calls', items.length + ' 次调用') }}</span>
        <span class="min-w-0 flex-1 truncate font-mono text-dim" data-testid="tool-group-counts">
          <template v-for="([name, n], i) in counts" :key="name"><template v-if="i"> · </template>{{ n }} {{ name }}</template>
        </span>
        <span v-if="state.failed" class="shrink-0 whitespace-nowrap font-medium text-danger">{{ t(state.failed + ' failed', state.failed + ' 个失败') }}</span>
        <span v-if="tokenBadge(state.tokens)" class="hidden shrink-0 font-mono text-[11px] text-dim sm:inline">{{ tokenBadge(state.tokens) }}</span>
        <Spinner v-if="state.running" class="shrink-0 text-accent" />
        <Icon v-else-if="state.failed" name="alert" :size="13" class="shrink-0 text-danger" />
        <Icon v-else-if="state.interrupted" name="stop" :size="12" class="shrink-0 text-dim" />
        <Icon v-else name="check" :size="13" class="shrink-0 text-success" />
      </button>
      <div v-if="open" class="mt-1.5 space-y-1.5 border-l border-line pl-3" data-testid="tool-group-body">
        <template v-for="it in items" :key="it.id">
          <component :is="resolveToolCard(it)?.card" v-if="resolveToolCard(it)" :item="it" :tab="tab" :session="session" :readonly="readonly" />
          <div v-else class="rounded-lg border border-line px-3 py-2 font-mono text-xs text-muted">{{ it.toolName }}</div>
        </template>
      </div>
    </template>
  </div>
</template>
